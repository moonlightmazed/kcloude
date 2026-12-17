package rpc

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"golang.org/x/crypto/bcrypt"

	"kcloude/kcloude-api/kitex_gen/common"
	"kcloude/kcloude-api/kitex_gen/security"
	"kcloude/kcloude-common/auth"
	"kcloude/kcloude-common/errcode"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/mq"
)

// Handler 实现 Kitex 生成的 SecurityService 接口。
type Handler struct {
	DB       *sql.DB
	Secret   string
	Producer *mq.Producer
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

	roles := toStrings(user["roles"])
	info := toUserInfo(
		asString(user["username"]), asString(user["name"]), asString(user["email"]),
		roles, asString(user["clusters"]), asBool(user["mfa"]), asString(user["status"]),
	)
	token, err := auth.Sign(h.Secret, auth.Claims{
		Username: info.Username,
		Name:     info.Name,
		Email:    info.Email,
		Roles:    roles,
		Clusters: info.Clusters,
		MFA:      info.Mfa,
		Status:   info.Status,
	}, 8*time.Hour)
	if err != nil {
		return &security.LoginResponse{Code: errcode.InternalError, Message: "签发令牌失败"}, nil
	}
	return &security.LoginResponse{Code: errcode.OK, Message: "ok", Token: token, User: info}, nil
}

// VerifyToken 校验令牌并返回用户信息。
func (h *Handler) VerifyToken(ctx context.Context, req *security.VerifyRequest) (*security.VerifyResponse, error) {
	if req == nil || req.Token == "" {
		return &security.VerifyResponse{Code: errcode.Unauthorized, Message: "缺少令牌"}, nil
	}
	claims, err := auth.Parse(h.Secret, req.Token)
	if err != nil {
		return &security.VerifyResponse{Code: errcode.Unauthorized, Message: "令牌无效或已过期"}, nil
	}
	return &security.VerifyResponse{
		Code:    0,
		Message: "ok",
		User:    toUserInfo(claims.Username, claims.Name, claims.Email, claims.Roles, claims.Clusters, claims.MFA, claims.Status),
	}, nil
}

// WriteAudit 写入审计日志，并在配置了 Kafka 时异步发布审计事件。
func (h *Handler) WriteAudit(ctx context.Context, event *security.AuditEvent) (*security.CommonResponse, error) {
	if event == nil {
		return &security.CommonResponse{Code: errcode.BadRequest, Message: "审计事件为空"}, nil
	}
	now := time.Now()
	entry := map[string]any{
		"time":     now.Format("2006-01-02 15:04:05"),
		"user":     event.Actor,
		"ip":       event.Ip,
		"action":   event.Action,
		"resource": event.Resource,
		"cluster":  event.Cluster,
		"result":   event.Result_,
		"detail":   event.Detail,
	}
	raw, _ := json.Marshal(entry)
	name := fmt.Sprintf("audit-%d", now.UnixNano())
	if _, err := h.DB.ExecContext(ctx,
		"INSERT INTO `security_audit_logs` (name, data) VALUES (?, ?)", name, raw,
	); err != nil {
		logger.Printf("[security] write audit: %v", err)
		return &security.CommonResponse{Code: errcode.InternalError, Message: "写入审计日志失败"}, nil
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
	return &security.CommonResponse{Code: errcode.OK, Message: "ok"}, nil
}
