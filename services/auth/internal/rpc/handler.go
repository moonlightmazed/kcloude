package rpc

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"

	"kcloude/kcloude-api/kitex_gen/common"
	"kcloude/kcloude-api/kitex_gen/security"
	"kcloude/kcloude-auth/internal/rbac"
	"kcloude/kcloude-common/auditlog"
	"kcloude/kcloude-common/auth"
	"kcloude/kcloude-common/cache"
	"kcloude/kcloude-common/errcode"
	kubeutil "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/mq"
	"kcloude/kcloude-common/search"
)

// Handler 实现 Kitex 生成的 SecurityService 接口。
type Handler struct {
	DB       *sql.DB
	Secret   string
	Producer *mq.Producer
	Cache    *cache.Client
	ES       *search.Client
	// SessionTTL 返回登录令牌有效期（由主程序从系统设置读取）。
	SessionTTL func(ctx context.Context) time.Duration
	// MFAEnforced 读取平台是否要求所有用户必须绑定 MFA。
	MFAEnforced func(ctx context.Context) bool

	mfaMu        sync.Mutex
	mfaValue     bool
	mfaCheckedAt time.Time
}

func toUserInfo(username, name, email string, roles []string, clusters string, mfa bool, status string) *common.UserInfo {
	return &common.UserInfo{
		Username: username,
		Name:     name,
		Email:    email,
		Roles:    roles,
		Clusters: clusters,
		Mfa:      mfa,
		Status:   status,
	}
}

func toStrings(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		if ss, ok := v.([]string); ok {
			return ss
		}
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func asString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func asBool(v any) bool {
	b, _ := v.(bool)
	return b
}

func asInt(v any) int {
	switch t := v.(type) {
	case float64:
		return int(t)
	case int:
		return t
	case int64:
		return int(t)
	}
	return 0
}

// Login 校验用户名密码并签发 JWT。
func (h *Handler) Login(ctx context.Context, req *security.LoginRequest) (*security.LoginResponse, error) {
	if req == nil || req.Username == "" || req.Password == "" {
		return &security.LoginResponse{Code: errcode.BadRequest, Message: "用户名和密码不能为空"}, nil
	}
	var raw []byte
	err := h.DB.QueryRowContext(ctx,
		"SELECT data FROM `security_users` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.username')) = ? LIMIT 1",
		req.Username,
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return &security.LoginResponse{Code: errcode.Unauthorized, Message: "用户名或密码错误"}, nil
	}
	if err != nil {
		logger.Printf("[security] login query: %v", err)
		return &security.LoginResponse{Code: errcode.InternalError, Message: "登录服务暂不可用"}, nil
	}
	user := map[string]any{}
	if err := json.Unmarshal(raw, &user); err != nil {
		return &security.LoginResponse{Code: errcode.InternalError, Message: "用户数据异常"}, nil
	}
	if asString(user["status"]) != "Active" {
		return &security.LoginResponse{Code: errcode.Forbidden, Message: "账号已被禁用"}, nil
	}
	hash := asString(user["passwordHash"])
	if hash == "" || bcrypt.CompareHashAndPassword([]byte(hash), []byte(req.Password)) != nil {
		return &security.LoginResponse{Code: errcode.Unauthorized, Message: "用户名或密码错误"}, nil
	}
	mfaEnabled := asBool(user["mfa"]) && asString(user["mfaSecretEnc"]) != ""
	if mfaEnabled {
		secret, err := kubeutil.DecryptSecret(asString(user["mfaSecretEnc"]))
		if err != nil {
			logger.Printf("[security] 解密 MFA 密钥失败: %v", err)
			return &security.LoginResponse{Code: errcode.InternalError, Message: "MFA 配置异常，请联系管理员"}, nil
		}
		otpCode := strings.TrimSpace(req.Otp)
		if otpCode == "" {
			return &security.LoginResponse{Code: errcode.Unauthorized, Message: "请输入动态验证码"}, nil
		}
		if !totp.Validate(otpCode, secret) {
			return &security.LoginResponse{Code: errcode.Unauthorized, Message: "动态验证码错误或已过期"}, nil
		}
	}

	roles := toStrings(user["roles"])
	identity, identityErr := rbac.EffectiveIdentity(ctx, h.DB, asString(user["username"]), roles, asString(user["clusters"]))
	if identityErr != nil {
		logger.Printf("[security] 计算用户 RBAC 角色失败: %v", identityErr)
	} else {
		roles = identity.Roles
	}
	effectiveClusters := asString(user["clusters"])
	if identityErr == nil {
		effectiveClusters = identity.Clusters
	}
	// 平台强制 MFA 而用户尚未绑定时不能在登录前直接拒绝（用户将永远无法进入个人中心完成绑定）。
	// 这里签发“待绑定”状态的令牌，网关据此只放行个人中心接口，完成绑定后状态自动恢复。
	info := toUserInfo(
		asString(user["username"]), asString(user["name"]), asString(user["email"]),
		roles, effectiveClusters, mfaEnabled, h.effectiveStatus(ctx, user, mfaEnabled),
	)
	ttl := 8 * time.Hour
	if h.SessionTTL != nil {
		if d := h.SessionTTL(ctx); d > 0 {
			ttl = d
		}
	}
	token, err := auth.Sign(h.Secret, auth.Claims{
		Username:     info.Username,
		Name:         info.Name,
		Email:        info.Email,
		Roles:        roles,
		Clusters:     info.Clusters,
		MFA:          info.Mfa,
		Status:       info.Status,
		TokenVersion: asInt(user["tokenVersion"]),
	}, ttl)
	if err != nil {
		return &security.LoginResponse{Code: errcode.InternalError, Message: "签发令牌失败"}, nil
	}
	if _, err := h.DB.ExecContext(ctx,
		"UPDATE `security_users` SET data = JSON_SET(data, '$.lastLogin', ?) WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.username')) = ?",
		time.Now().Format("2006-01-02 15:04:05"), req.Username,
	); err != nil {
		logger.Printf("[security] update lastLogin: %v", err)
	}
	return &security.LoginResponse{Code: errcode.OK, Message: "ok", Token: token, User: info}, nil
}

// VerifyToken 校验令牌，并结合数据库当前状态/令牌版本返回最新用户信息。
func (h *Handler) VerifyToken(ctx context.Context, req *security.VerifyRequest) (*security.VerifyResponse, error) {
	if req == nil || req.Token == "" {
		return &security.VerifyResponse{Code: errcode.Unauthorized, Message: "缺少令牌"}, nil
	}
	claims, err := auth.Parse(h.Secret, req.Token)
	if err != nil {
		return &security.VerifyResponse{Code: errcode.Unauthorized, Message: "令牌无效或已过期"}, nil
	}
	if claims.Username == "" {
		return &security.VerifyResponse{Code: errcode.Unauthorized, Message: "令牌无效"}, nil
	}
	var raw []byte
	err = h.DB.QueryRowContext(ctx,
		"SELECT data FROM `security_users` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.username')) = ? ORDER BY id LIMIT 1",
		claims.Username,
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return &security.VerifyResponse{Code: errcode.Unauthorized, Message: "用户不存在或已被删除"}, nil
	}
	if err != nil {
		logger.Printf("[security] verify query: %v", err)
		return &security.VerifyResponse{Code: errcode.InternalError, Message: "鉴权服务暂不可用"}, nil
	}
	user := map[string]any{}
	if err := json.Unmarshal(raw, &user); err != nil {
		return &security.VerifyResponse{Code: errcode.InternalError, Message: "用户数据异常"}, nil
	}
	if asString(user["status"]) != "Active" {
		return &security.VerifyResponse{Code: errcode.Forbidden, Message: "账号已被禁用"}, nil
	}
	if asInt(user["tokenVersion"]) != claims.TokenVersion {
		return &security.VerifyResponse{Code: errcode.Unauthorized, Message: "登录状态已失效，请重新登录"}, nil
	}
	roles := toStrings(user["roles"])
	identity, identityErr := rbac.EffectiveIdentity(ctx, h.DB, asString(user["username"]), roles, asString(user["clusters"]))
	if identityErr != nil {
		logger.Printf("[security] 计算用户 RBAC 角色失败: %v", identityErr)
	} else {
		roles = identity.Roles
	}
	effectiveClusters := asString(user["clusters"])
	if identityErr == nil {
		effectiveClusters = identity.Clusters
	}
	mfaEnabled := asBool(user["mfa"]) && asString(user["mfaSecretEnc"]) != ""
	return &security.VerifyResponse{
		Code:    0,
		Message: "ok",
		User: toUserInfo(
			asString(user["username"]), asString(user["name"]), asString(user["email"]),
			roles, effectiveClusters, mfaEnabled, h.effectiveStatus(ctx, user, mfaEnabled),
		),
	}, nil
}

// effectiveStatus 返回对网关生效的用户状态：平台强制 MFA 且用户尚未绑定时返回 StatusMFARequired。
func (h *Handler) effectiveStatus(ctx context.Context, user map[string]any, mfaEnabled bool) string {
	status := asString(user["status"])
	if status != "Active" {
		return status
	}
	if strings.EqualFold(strings.TrimSpace(asString(user["username"])), "guest") {
		return status
	}
	if !mfaEnabled && h.mfaEnforcedCached(ctx) {
		return auth.StatusMFARequired
	}
	if asBool(user["mustChangePassword"]) {
		return auth.StatusMustChangePassword
	}
	return status
}

// mfaEnforcedCached 读取平台 MFA 强制开关并缓存 30 秒；VerifyToken 每个请求都会调用，避免每次都请求 system 服务。
func (h *Handler) mfaEnforcedCached(ctx context.Context) bool {
	if h.MFAEnforced == nil {
		return false
	}
	h.mfaMu.Lock()
	fresh := time.Since(h.mfaCheckedAt) < 30*time.Second
	cached := h.mfaValue
	h.mfaMu.Unlock()
	if fresh {
		return cached
	}
	enforced := h.MFAEnforced(ctx)
	h.mfaMu.Lock()
	h.mfaValue, h.mfaCheckedAt = enforced, time.Now()
	h.mfaMu.Unlock()
	return enforced
}

// WriteAudit 写入审计日志，并在配置了 Kafka 时异步发布审计事件。
func (h *Handler) WriteAudit(ctx context.Context, event *security.AuditEvent) (*security.CommonResponse, error) {
	if event == nil {
		return &security.CommonResponse{Code: errcode.BadRequest, Message: "审计事件为空"}, nil
	}
	if AuditLevel(ctx) == 0 {
		return &security.CommonResponse{Code: errcode.OK, Message: "ok"}, nil
	}
	now := time.Now()
	name := fmt.Sprintf("audit-%d", now.UnixNano())
	entry := auditlog.SanitizeEntry(map[string]any{
		"id":          name,
		"time":        now.Format("2006-01-02 15:04:05"),
		"timestamp":   now.Format(time.RFC3339Nano),
		"user":        event.Actor,
		"requestUser": event.Actor,
		"ip":          event.Ip,
		"sourceIP":    event.Ip,
		"action":      event.Action,
		"resource":    event.Resource,
		"requestURI":  event.Resource,
		"cluster":     event.Cluster,
		"result":      event.Result_,
		"detail":      event.Detail,
	})
	raw, _ := json.Marshal(entry)
	if _, err := h.DB.ExecContext(ctx,
		"INSERT INTO `security_audit_logs` (name, data) VALUES (?, ?)", name, raw,
	); err != nil {
		logger.Printf("[security] write audit: %v", err)
		return &security.CommonResponse{Code: errcode.InternalError, Message: "写入审计日志失败"}, nil
	}
	if h.Cache != nil {
		h.Cache.Bump(ctx, "kcloudde:crud:security_audit_logs:ver")
	}
	if h.ES != nil {
		es := h.ES
		doc := entry
		go func() {
			idxCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if err := es.IndexDoc(idxCtx, name, doc); err != nil {
				logger.Printf("[security] 审计日志写入 ES 失败: %v", err)
			}
		}()
	}
	h.Producer.Publish(event.Actor, map[string]any{
		"type":      "audit",
		"actor":     event.Actor,
		"action":    event.Action,
		"resource":  event.Resource,
		"detail":    event.Detail,
		"ip":        event.Ip,
		"cluster":   event.Cluster,
		"result":    event.Result_,
		"timestamp": now.UnixMilli(),
	})
	WriteAuditFile(entry)
	forwardAuditEntry(entry)
	return &security.CommonResponse{Code: errcode.OK, Message: "ok"}, nil
}
