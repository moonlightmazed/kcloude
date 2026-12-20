package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/kitex/pkg/rpcinfo"
	kitexserver "github.com/cloudwego/kitex/server"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"

	"kcloude/kcloude-api/kitex_gen/security/securityservice"
	"kcloude/kcloude-auth/internal/rpc"
	"kcloude/kcloude-common/cache"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	kubeutil "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/mq"
	"kcloude/kcloude-common/response"
	"kcloude/kcloude-common/search"
)

var auditES *search.Client

const legacyDefaultAdminHash = "$2a$10$XRFU8AuPAkuV4W50YpIA/eg00rX.GvEBsg5qEGRRyJm7CZwrXUT62"

func ensureBootstrapAdmin(ctx context.Context, conn *sql.DB) error {
	var count int
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM `security_users`").Scan(&count); err != nil {
		return err
	}
	password := strings.TrimSpace(os.Getenv("ADMIN_PASSWORD"))
	if count > 0 {
		if config.IsProd() {
			var raw []byte
			err := conn.QueryRowContext(ctx,
				"SELECT data FROM `security_users` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.username')) = 'admin' ORDER BY id LIMIT 1",
			).Scan(&raw)
			if err == nil && strings.Contains(string(raw), legacyDefaultAdminHash) {
				return fmt.Errorf("检测到公开的默认管理员密码哈希，生产环境禁止启动；请先重置管理员密码")
			}
		}
		if password != "" {
			var raw []byte
			if err := conn.QueryRowContext(ctx,
				"SELECT data FROM `security_users` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.username')) = 'admin' ORDER BY id LIMIT 1",
			).Scan(&raw); err == nil {
				// 只在管理员仍是公开默认口令时使用 ADMIN_PASSWORD 迁移，避免重启时反复覆盖人工修改后的密码。
				if !strings.Contains(string(raw), legacyDefaultAdminHash) {
					return nil
				}
				hash, hashErr := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
				if hashErr == nil {
					data := map[string]any{}
					if json.Unmarshal(raw, &data) == nil {
						data["passwordHash"] = string(hash)
						data["tokenVersion"] = bumpTokenVersion(data["tokenVersion"])
						updated, _ := json.Marshal(data)
						_, _ = conn.ExecContext(ctx, "UPDATE `security_users` SET data = ? WHERE name = ?", updated, "admin")
					}
				}
			}
		}
		return nil
	}
	generated := false
	if password == "" {
		generated = true
		buf := make([]byte, 18)
		if _, err := rand.Read(buf); err != nil {
			return err
		}
		password = "Kc-" + fmt.Sprintf("%x", buf)
	}
	if err := validatePasswordAgainstPolicy(password, passwordPolicyRule{name: "启动初始化", minLength: 8, needAlpha: true, needDigit: true}); err != nil {
		return fmt.Errorf("ADMIN_PASSWORD 不符合初始密码要求: %w", err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	data := map[string]any{
		"username": "admin", "name": "平台管理员", "email": "admin@example.com",
		"roles": []string{"platform-admin"}, "status": "Active", "clusters": "全部",
		"mfa": false, "passwordHash": string(hash), "tokenVersion": 0,
	}
	raw, _ := json.Marshal(data)
	if _, err = conn.ExecContext(ctx, "INSERT INTO `security_users` (name, data) VALUES (?, ?)", "admin", raw); err != nil {
		return err
	}
	if generated {
		logger.Printf("[security] 已初始化管理员账号 admin，一次性随机初始密码: %s（请登录后立即修改）", password)
	} else {
		logger.Printf("[security] 已使用 ADMIN_PASSWORD 初始化管理员账号 admin")
	}
	return nil
}

// 安全模块：用户、角色、租户、审计日志、安全检查（HTTP 端口 9006），
// 同时通过 Kitex RPC（端口 8881）提供 Login / VerifyToken / WriteAudit。

func bumpTokenVersion(v any) int {
	switch t := v.(type) {
	case float64:
		return int(t) + 1
	case int:
		return t + 1
	case int64:
		return int(t) + 1
	}
	return 1
}

func validatePasswordField(ctx context.Context, raw any, required bool) error {
	pwd, ok := raw.(string)
	if !ok || pwd == "" {
		if required {
			return fmt.Errorf("密码不能为空")
		}
		return nil
	}
	rule := currentPasswordPolicy(ctx)
	return validatePasswordAgainstPolicy(pwd, rule)
}

func checkUsernameUnique(ctx context.Context, conn *sql.DB, username string, excludeID uint64) error {
	username = strings.TrimSpace(username)
	if username == "" {
		return fmt.Errorf("用户名不能为空")
	}
	var count int
	if err := conn.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM `security_users` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.username')) = ? AND id <> ?",
		username, excludeID,
	).Scan(&count); err != nil {
		return fmt.Errorf("校验用户名唯一性失败")
	}
	if count > 0 {
		return fmt.Errorf("用户名 %s 已存在", username)
	}
	return nil
}

var resources = []*crud.Resource{
	{
		Name:      "users",
		Table:     "security_users",
		NameField: "username",
		Search:    []string{"username", "name", "email", "clusters"},
		Filter:    []string{"status"},
		Sort:      []string{"username", "lastLogin", "status"},
		Hidden:    []string{"passwordHash", "mfaSecretEnc", "mfaSecretPending"},
		ValidateCreate: func(ctx context.Context, conn *sql.DB, body map[string]any) error {
			if err := validatePasswordField(ctx, body["password"], true); err != nil {
				return err
			}
			username, _ := body["username"].(string)
			return checkUsernameUnique(ctx, conn, username, 0)
		},
		ValidateUpdate: func(ctx context.Context, conn *sql.DB, id uint64, current, body map[string]any) error {
			if rawPwd, has := body["password"]; has {
				if err := validatePasswordField(ctx, rawPwd, false); err != nil {
					return err
				}
				if pwd, _ := rawPwd.(string); pwd != "" {
					body["tokenVersion"] = bumpTokenVersion(current["tokenVersion"])
				}
			}
			if v, has := body["username"]; has {
				username, _ := v.(string)
				return checkUsernameUnique(ctx, conn, username, id)
			}
			if v, has := body["clusters"]; has {
				clusters := strings.TrimSpace(fmt.Sprint(v))
				if clusters == "" {
					return fmt.Errorf("可访问集群不能为空")
				}
			}
			return nil
		},
		Actions: map[string]crud.ActionFunc{
			"disable": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				if strings.EqualFold(strings.TrimSpace(fmt.Sprint(a.Current["username"])), "admin") {
					return nil, fmt.Errorf("不能禁用内置管理员账号")
				}
				a.Current["status"] = "Disabled"
				a.Current["tokenVersion"] = bumpTokenVersion(a.Current["tokenVersion"])
				return a.Save(ctx)
			},
			"enable": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				a.Current["status"] = "Active"
				return a.Save(ctx)
			},
			"resetPassword": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				if err := validatePasswordField(ctx, a.Body["password"], true); err != nil {
					return nil, err
				}
				pwd, _ := a.Body["password"].(string)
				hash, err := bcrypt.GenerateFromPassword([]byte(pwd), bcrypt.DefaultCost)
				if err != nil {
					return nil, err
				}
				a.Current["passwordHash"] = string(hash)
				a.Current["tokenVersion"] = bumpTokenVersion(a.Current["tokenVersion"])
				return a.Save(ctx)
			},
		},
		BeforeWrite: func(body map[string]any) {
			// 客户端永远不能直接写入密码哈希与 MFA 密钥。
			delete(body, "passwordHash")
			delete(body, "mfaSecretEnc")
			delete(body, "mfaSecretPending")
			pwd, ok := body["password"].(string)
			if !ok || pwd == "" {
				delete(body, "password")
				return
			}
			hash, err := bcrypt.GenerateFromPassword([]byte(pwd), bcrypt.DefaultCost)
			if err == nil {
				body["passwordHash"] = string(hash)
			}
			delete(body, "password")
		},
		BeforeUpdate: func(ctx context.Context, id uint64, current, body map[string]any) error {
			if v, has := body["mfa"]; has {
				if enabled, _ := v.(bool); !enabled {
					return fmt.Errorf("关闭 MFA 请由用户本人通过个人中心验证动态码后执行")
				} else {
					secretEnc := strings.TrimSpace(fmt.Sprint(current["mfaSecretEnc"]))
					if secretEnc == "" || secretEnc == "<nil>" {
						return fmt.Errorf("不能直接把 MFA 开关设为开启，请通过个人中心完成绑定")
					}
				}
			}
			if strings.EqualFold(strings.TrimSpace(fmt.Sprint(current["username"])), "admin") {
				if _, has := body["roles"]; has {
					return fmt.Errorf("内置管理员角色不允许修改")
				}
				if _, has := body["status"]; has && !strings.EqualFold(strings.TrimSpace(fmt.Sprint(body["status"])), "Active") {
					return fmt.Errorf("内置管理员账号不允许禁用")
				}
			}
			if _, has := body["password"]; !has {
				if _, hasHash := body["passwordHash"]; hasHash {
					return fmt.Errorf("不允许直接修改密码哈希")
				}
			}
			return nil
		},
	},
	{
		Name:      "roles",
		Table:     "security_roles",
		NameField: "role",
		Search:    []string{"role", "desc", "permissions"},
		Filter:    []string{"builtin"},
		Sort:      []string{"role", "users"},
		Numeric:   []string{"users"},
	},
	{
		Name:      "tenants",
		Table:     "security_tenants",
		NameField: "name",
		Search:    []string{"name", "code", "owner"},
		Filter:    []string{"status"},
		Sort:      []string{"name", "code"},
	},
	{
		Name:      "audit-logs",
		Table:     "security_audit_logs",
		NameField: "id",
		Search:    []string{"user", "action", "resource", "cluster", "detail", "result"},
		Filter:    []string{"user", "cluster", "result", "action"},
		Sort:      []string{"time", "id", "user"},
		Numeric:   []string{"id"},
		ExternalList: func(ctx context.Context, q crud.ListQuery) (crud.ListResult, bool, error) {
			if auditES == nil {
				return crud.ListResult{}, false, nil
			}
			rows, total, err := auditES.SearchAuditLogs(ctx, q.Keyword, q.Filters, (q.Page-1)*q.PageSize, q.PageSize, q.SortField, q.SortOrder)
			if err != nil {
				logger.Printf("[security] 审计日志 ES 检索失败，回退 MySQL: %v", err)
				return crud.ListResult{}, false, err
			}
			return crud.ListResult{Rows: rows, Total: total}, true, nil
		},
	},
	{
		Name:      "checks",
		Table:     "security_checks",
		NameField: "item",
		Search:    []string{"category", "item", "target", "severity", "status", "finding"},
		Filter:    []string{"category", "severity", "status"},
		Sort:      []string{"category", "item", "severity"},
	},
}

func main() {
	if err := config.EnsureProductionSecrets(); err != nil {
		logger.Fatal(err)
	}
	auditES = search.New(config.Get("ES_URL", ""), config.Get("ES_AUDIT_INDEX", "kcloudde-audit"))
	if err := crud.Serve("security", "127.0.0.1:9006", resources, startRPC); err != nil {
		logger.Fatal(err)
	}
}

// backfillAuditES 启动时把 MySQL 中已有审计日志幂等写入 ES，保证历史日志可检索。
func backfillAuditES(conn *sql.DB, es *search.Client) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rows, err := conn.QueryContext(ctx, "SELECT name, data FROM `security_audit_logs` ORDER BY id ASC")
	if err != nil {
		logger.Printf("[security] 审计日志 ES 回填查询失败: %v", err)
		return
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var name string
		var raw []byte
		if err := rows.Scan(&name, &raw); err != nil {
			continue
		}
		data := map[string]any{}
		if err := json.Unmarshal(raw, &data); err != nil {
			continue
		}
		if _, ok := data["id"]; !ok || fmt.Sprint(data["id"]) == "" {
			data["id"] = name
		}
		docCtx, docCancel := context.WithTimeout(ctx, 2*time.Second)
		err := es.IndexDoc(docCtx, name, data)
		docCancel()
		if err != nil {
			logger.Printf("[security] 审计日志 ES 回填失败 %s: %v", name, err)
			continue
		}
		count++
	}
	logger.Printf("[security] 审计日志 ES 回填完成，共 %d 条", count)
}

// scanChecks 重新扫描全部安全检查项：更新 scannedAt 并返回统计结果。
func scanChecks(ctx context.Context, conn *sql.DB) (map[string]any, error) {
	rows, err := conn.QueryContext(ctx, "SELECT id, data FROM security_checks")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type item struct {
		id   uint64
		data map[string]any
	}
	items := make([]item, 0)
	for rows.Next() {
		var id uint64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		data := map[string]any{}
		if err := json.Unmarshal(raw, &data); err != nil {
			continue
		}
		items = append(items, item{id: id, data: data})
	}
	now := time.Now().Format("2006-01-02 15:04:05")
	pass, warn, fail := 0, 0, 0
	for _, it := range items {
		it.data["scannedAt"] = now
		switch it.data["status"] {
		case "Pass":
			pass++
		case "Warn":
			warn++
		case "Fail":
			fail++
		}
		raw, _ := json.Marshal(it.data)
		if _, err := conn.ExecContext(ctx, "UPDATE security_checks SET data = ? WHERE id = ?", raw, it.id); err != nil {
			return nil, err
		}
	}
	return map[string]any{
		"total":     len(items),
		"pass":      pass,
		"warn":      warn,
		"fail":      fail,
		"scannedAt": now,
	}, nil
}

func lookupUserProfile(ctx context.Context, conn *sql.DB, username string) (uint64, map[string]any, error) {
	var id uint64
	var raw []byte
	err := conn.QueryRowContext(ctx,
		"SELECT id, data FROM `security_users` WHERE name = ? OR JSON_UNQUOTE(JSON_EXTRACT(data, '$.username')) = ? ORDER BY id LIMIT 1",
		username, username,
	).Scan(&id, &raw)
	if err == sql.ErrNoRows {
		return 0, nil, nil
	}
	if err != nil {
		return 0, nil, err
	}
	data := map[string]any{}
	if err := json.Unmarshal(raw, &data); err != nil {
		return 0, nil, err
	}
	return id, data, nil
}

func publicProfile(data map[string]any) map[string]any {
	out := make(map[string]any, len(data))
	for k, v := range data {
		if k == "passwordHash" || k == "mfaSecretEnc" || k == "mfaSecretPending" {
			continue
		}
		out[k] = v
	}
	hasSecret := strings.TrimSpace(fmt.Sprint(data["mfaSecretEnc"])) != "" &&
		strings.TrimSpace(fmt.Sprint(data["mfaSecretEnc"])) != "<nil>"
	mfa, _ := data["mfa"].(bool)
	out["mfa"] = mfa && hasSecret
	delete(out, "tokenVersion")
	return out
}

func decodeJSONBody(c *app.RequestContext) (map[string]any, error) {
	raw, err := c.Body()
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return map[string]any{}, nil
	}
	body := map[string]any{}
	if err := json.Unmarshal(raw, &body); err != nil || body == nil {
		return nil, fmt.Errorf("请求体必须是 JSON 对象")
	}
	return body, nil
}

func startRPC(h *server.Hertz, _ *crud.Registry, conn *sql.DB) error {
	if err := ensureBootstrapAdmin(context.Background(), conn); err != nil {
		return err
	}
	cacheClient := cache.New(config.Get("REDIS_ADDR", ""), config.Get("REDIS_PASSWORD", ""), 0)
	invalidateUsers := func(ctx context.Context) {
		cacheClient.Bump(ctx, "kcloudde:crud:security_users:ver")
	}
	h.GET("/api/security/profile", func(ctx context.Context, c *app.RequestContext) {
		username := strings.TrimSpace(string(c.GetHeader("X-Auth-User")))
		if username == "" {
			response.Fail(c, http.StatusUnauthorized, "缺少当前用户信息")
			return
		}
		id, data, err := lookupUserProfile(ctx, conn, username)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "查询用户资料失败")
			logger.Printf("[security] profile query: %v", err)
			return
		}
		if id == 0 {
			response.Fail(c, http.StatusNotFound, "用户不存在")
			return
		}
		response.OK(c, publicProfile(data))
	})
	h.PUT("/api/security/profile", func(ctx context.Context, c *app.RequestContext) {
		username := strings.TrimSpace(string(c.GetHeader("X-Auth-User")))
		if username == "" {
			response.Fail(c, http.StatusUnauthorized, "缺少当前用户信息")
			return
		}
		body, err := decodeJSONBody(c)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		id, data, err := lookupUserProfile(ctx, conn, username)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "查询用户资料失败")
			logger.Printf("[security] profile query: %v", err)
			return
		}
		if id == 0 {
			response.Fail(c, http.StatusNotFound, "用户不存在")
			return
		}
		if v, ok := body["name"]; ok {
			name := strings.TrimSpace(fmt.Sprint(v))
			if name == "" {
				response.Fail(c, http.StatusBadRequest, "显示名称不能为空")
				return
			}
			data["name"] = name
		}
		if v, ok := body["email"]; ok {
			email := strings.TrimSpace(fmt.Sprint(v))
			if email != "" && !strings.Contains(email, "@") {
				response.Fail(c, http.StatusBadRequest, "邮箱格式无效")
				return
			}
			data["email"] = email
		}
		if v, ok := body["password"].(string); ok && v != "" {
			if oldPassword, _ := body["oldPassword"].(string); oldPassword == "" || bcrypt.CompareHashAndPassword([]byte(fmt.Sprint(data["passwordHash"])), []byte(oldPassword)) != nil {
				response.Fail(c, http.StatusBadRequest, "修改密码需要提供正确的当前密码")
				return
			}
			secretEnc := strings.TrimSpace(fmt.Sprint(data["mfaSecretEnc"]))
			if secretEnc != "" && secretEnc != "<nil>" {
				mfaCode, _ := body["mfaCode"].(string)
				secret, err := kubeutil.DecryptSecret(secretEnc)
				if err != nil || !totp.Validate(strings.TrimSpace(mfaCode), secret) {
					response.Fail(c, http.StatusBadRequest, "已启用 MFA，修改密码需要提供正确的动态验证码")
					return
				}
			}
			if err := validatePasswordField(ctx, v, true); err != nil {
				response.Fail(c, http.StatusBadRequest, err.Error())
				return
			}
			hash, err := bcrypt.GenerateFromPassword([]byte(v), bcrypt.DefaultCost)
			if err != nil {
				response.Fail(c, http.StatusInternalServerError, "密码加密失败")
				return
			}
			data["passwordHash"] = string(hash)
			data["tokenVersion"] = bumpTokenVersion(data["tokenVersion"])
			delete(data, "mfaSecretPending")
		}
		raw, err := json.Marshal(data)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "资料序列化失败")
			return
		}
		if _, err := conn.ExecContext(ctx, "UPDATE `security_users` SET data = ? WHERE id = ?", raw, id); err != nil {
			response.Fail(c, http.StatusInternalServerError, "更新用户资料失败")
			logger.Printf("[security] profile update: %v", err)
			return
		}
		invalidateUsers(ctx)
		response.OK(c, publicProfile(data))
	})
	h.POST("/api/security/profile/mfa/setup", func(ctx context.Context, c *app.RequestContext) {
		username := strings.TrimSpace(string(c.GetHeader("X-Auth-User")))
		if username == "" {
			response.Fail(c, http.StatusUnauthorized, "缺少当前用户信息")
			return
		}
		id, data, err := lookupUserProfile(ctx, conn, username)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "查询用户资料失败")
			return
		}
		if id == 0 {
			response.Fail(c, http.StatusNotFound, "用户不存在")
			return
		}
		if hash, ok := data["passwordHash"].(string); !ok || strings.TrimSpace(hash) == "" {
			response.Fail(c, http.StatusBadRequest, "账号尚未设置密码，不能配置 MFA")
			return
		}
		key, err := totp.Generate(totp.GenerateOpts{Issuer: "KubeMan", AccountName: username})
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "生成 MFA 密钥失败")
			return
		}
		enc, err := kubeutil.EncryptSecret(key.Secret())
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "保存 MFA 密钥失败")
			return
		}
		data["mfaSecretPending"] = enc
		raw, err := json.Marshal(data)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "资料序列化失败")
			return
		}
		if _, err := conn.ExecContext(ctx, "UPDATE `security_users` SET data = ? WHERE id = ?", raw, id); err != nil {
			response.Fail(c, http.StatusInternalServerError, "保存 MFA 配置失败")
			return
		}
		invalidateUsers(ctx)
		response.OK(c, map[string]any{"secret": key.Secret(), "otpauthUrl": key.URL()})
	})
	h.POST("/api/security/profile/mfa/enable", func(ctx context.Context, c *app.RequestContext) {
		username := strings.TrimSpace(string(c.GetHeader("X-Auth-User")))
		if username == "" {
			response.Fail(c, http.StatusUnauthorized, "缺少当前用户信息")
			return
		}
		body, err := decodeJSONBody(c)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		code := strings.TrimSpace(fmt.Sprint(body["code"]))
		id, data, err := lookupUserProfile(ctx, conn, username)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "查询用户资料失败")
			return
		}
		if id == 0 {
			response.Fail(c, http.StatusNotFound, "用户不存在")
			return
		}
		pending := strings.TrimSpace(fmt.Sprint(data["mfaSecretPending"]))
		if pending == "" || pending == "<nil>" {
			response.Fail(c, http.StatusBadRequest, "请先初始化 MFA 绑定")
			return
		}
		secret, err := kubeutil.DecryptSecret(pending)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "MFA 待绑定密钥异常")
			return
		}
		if code == "" || !totp.Validate(code, secret) {
			response.Fail(c, http.StatusBadRequest, "动态验证码错误或已过期")
			return
		}
		enc, err := kubeutil.EncryptSecret(secret)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "加密 MFA 密钥失败")
			return
		}
		data["mfa"] = true
		data["mfaSecretEnc"] = enc
		data["mfaEnabledAt"] = time.Now().Format("2006-01-02 15:04:05")
		delete(data, "mfaSecretPending")
		raw, _ := json.Marshal(data)
		if _, err := conn.ExecContext(ctx, "UPDATE `security_users` SET data = ? WHERE id = ?", raw, id); err != nil {
			response.Fail(c, http.StatusInternalServerError, "启用 MFA 失败")
			return
		}
		invalidateUsers(ctx)
		response.OK(c, publicProfile(data))
	})
	h.POST("/api/security/profile/mfa/disable", func(ctx context.Context, c *app.RequestContext) {
		username := strings.TrimSpace(string(c.GetHeader("X-Auth-User")))
		if username == "" {
			response.Fail(c, http.StatusUnauthorized, "缺少当前用户信息")
			return
		}
		body, err := decodeJSONBody(c)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		code := strings.TrimSpace(fmt.Sprint(body["code"]))
		id, data, err := lookupUserProfile(ctx, conn, username)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "查询用户资料失败")
			return
		}
		if id == 0 {
			response.Fail(c, http.StatusNotFound, "用户不存在")
			return
		}
		if enc := strings.TrimSpace(fmt.Sprint(data["mfaSecretEnc"])); enc != "" && enc != "<nil>" {
			secret, err := kubeutil.DecryptSecret(enc)
			if err != nil {
				response.Fail(c, http.StatusInternalServerError, "MFA 密钥异常")
				return
			}
			if code == "" || !totp.Validate(code, secret) {
				response.Fail(c, http.StatusBadRequest, "动态验证码错误或已过期")
				return
			}
		}
		data["mfa"] = false
		delete(data, "mfaSecretEnc")
		delete(data, "mfaSecretPending")
		raw, _ := json.Marshal(data)
		if _, err := conn.ExecContext(ctx, "UPDATE `security_users` SET data = ? WHERE id = ?", raw, id); err != nil {
			response.Fail(c, http.StatusInternalServerError, "关闭 MFA 失败")
			return
		}
		invalidateUsers(ctx)
		response.OK(c, publicProfile(data))
	})
	h.POST("/api/security/scan", func(ctx context.Context, c *app.RequestContext) {
		res, err := runSecurityScan(ctx, conn)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, "安全扫描失败: "+err.Error())
			logger.Printf("[security] scan: %v", err)
			return
		}
		cacheClient.Bump(ctx, "kcloudde:crud:security_checks:ver")
		response.OK(c, res)
	})
	h.GET("/api/security/auth-settings", func(ctx context.Context, c *app.RequestContext) {
		response.OK(c, map[string]any{
			"oidc":           currentSystemSetting(ctx, "oidc"),
			"oidcIssuer":     currentSystemSetting(ctx, "oidcIssuer"),
			"ldap":           currentSystemSetting(ctx, "ldap"),
			"saml":           currentSystemSetting(ctx, "saml"),
			"mfaRequired":    currentSystemSetting(ctx, "mfa"),
			"passwordPolicy": currentPasswordPolicy(ctx).name,
		})
	})
	h.POST("/api/security/profile/logout", func(ctx context.Context, c *app.RequestContext) {
		username := strings.TrimSpace(string(c.GetHeader("X-Auth-User")))
		if username == "" {
			response.OK(c, map[string]any{"ok": true})
			return
		}
		_, data, err := lookupUserProfile(ctx, conn, username)
		if err == nil && data != nil {
			data["tokenVersion"] = bumpTokenVersion(data["tokenVersion"])
			raw, _ := json.Marshal(data)
			_, _ = conn.ExecContext(ctx, "UPDATE `security_users` SET data = ? WHERE name = ?", raw, username)
			invalidateUsers(ctx)
		}
		response.OK(c, map[string]any{"ok": true})
	})
	addr := config.Get("SECURITY_RPC_LISTEN", "127.0.0.1:8881")
	tcpAddr, err := net.ResolveTCPAddr("tcp", addr)
	if err != nil {
		return err
	}
	producer := mq.New(config.GetList("KAFKA_BROKERS"), config.Get("KAFKA_AUDIT_TOPIC", "kcloudde.audit"))
	handler := &rpc.Handler{
		DB:         conn,
		Secret:     config.JWTSecret(),
		Producer:   producer,
		Cache:      cacheClient,
		ES:         auditES,
		SessionTTL: sessionTTL,
		MFAEnforced: func(ctx context.Context) bool {
			raw, ok := fetchSystemSetting(ctx, "mfa")
			return ok && (raw == "true" || raw == "1")
		},
	}
	if auditES != nil {
		ensureCtx, ensureCancel := context.WithTimeout(context.Background(), 3*time.Second)
		if err := auditES.EnsureAuditIndex(ensureCtx); err != nil {
			logger.Printf("[security] 初始化审计 ES 索引失败，将回退 MySQL: %v", err)
		}
		ensureCancel()
		go backfillAuditES(conn, auditES)
	}
	svr := securityservice.NewServer(
		handler,
		kitexserver.WithServiceAddr(tcpAddr),
		kitexserver.WithServerBasicInfo(&rpcinfo.EndpointBasicInfo{ServiceName: "SecurityService"}),
	)
	go func() {
		logger.Printf("[security] Kitex RPC 启动: %s", addr)
		if err := svr.Run(); err != nil {
			logger.Printf("[security] Kitex RPC 退出: %v", err)
		}
	}()
	return nil
}
