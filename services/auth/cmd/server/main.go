package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/kitex/pkg/rpcinfo"
	kitexserver "github.com/cloudwego/kitex/server"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"

	"kcloude/kcloude-api/kitex_gen/security/securityservice"
	"kcloude/kcloude-auth/internal/rbac"
	"kcloude/kcloude-auth/internal/rpc"
	"kcloude/kcloude-common/cache"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	kubeutil "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/mq"
	"kcloude/kcloude-common/response"
	"kcloude/kcloude-common/search"
)

var auditES *search.Client
var auditKafkaProducer *mq.Producer

const legacyDefaultAdminHash = "$2a$10$XRFU8AuPAkuV4W50YpIA/eg00rX.GvEBsg5qEGRRyJm7CZwrXUT62"

func ensureBootstrapAdmin(ctx context.Context, conn *sql.DB) error {
	var count int
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM `security_users`").Scan(&count); err != nil {
		return err
	}
	if count == 0 && noDefaultAdminEnabled(ctx) {
		logger.Printf("[security] 已配置 no-default-admin，跳过创建内置管理员账号")
		return nil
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

func ensureGuestAccount(ctx context.Context, conn *sql.DB) error {
	var raw []byte
	err := conn.QueryRowContext(ctx,
		"SELECT data FROM `security_users` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.username')) = 'guest' ORDER BY id LIMIT 1",
	).Scan(&raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if errors.Is(err, sql.ErrNoRows) {
		hash, hashErr := bcrypt.GenerateFromPassword([]byte("admin12345"), bcrypt.DefaultCost)
		if hashErr != nil {
			return hashErr
		}
		data := map[string]any{
			"username": "guest", "name": "游客账号", "email": "guest@example.com",
			"roles": []string{"guest"}, "status": "Active", "clusters": "全部",
			"mfa": false, "passwordHash": string(hash), "tokenVersion": 0,
		}
		encoded, _ := json.Marshal(data)
		if _, err := conn.ExecContext(ctx, "INSERT INTO `security_users` (name, data) VALUES (?, ?)", "guest", encoded); err != nil {
			return err
		}
		logger.Printf("[security] 已初始化游客体验账号 guest")
	}
	return rbac.EnsureGlobalBinding(ctx, conn, "guest", "guest", "")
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
	if minRaw, ok := fetchSystemSetting(ctx, "password-min-length"); ok {
		var minLen int
		if _, err := fmt.Sscanf(strings.TrimSpace(minRaw), "%d", &minLen); err == nil && minLen > rule.minLength {
			rule.minLength = minLen
		}
	}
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
		Hidden:    []string{"passwordHash", "mfaSecretEnc", "mfaSecretPending", "providerAccessTokenEnc"},
		ValidateCreate: func(ctx context.Context, conn *sql.DB, body map[string]any) error {
			if err := validatePasswordField(ctx, body["password"], true); err != nil {
				return err
			}
			username, _ := body["username"].(string)
			if err := checkUsernameUnique(ctx, conn, username, 0); err != nil {
				return err
			}
			// 记录写入前就按“写入后”的角色分布刷新各角色的绑定用户数。
			syncRoleUserCounts(ctx, conn, roleNames(body["roles"]), 0)
			return nil
		},
		ValidateUpdate: func(ctx context.Context, conn *sql.DB, id uint64, current, body map[string]any) error {
			if v, has := body["roles"]; has {
				if strings.EqualFold(strings.TrimSpace(fmt.Sprint(current["username"])), "admin") {
					// 内置管理员的角色修改会被后面的校验拒绝，不能按新角色统计。
					return fmt.Errorf("内置管理员角色不允许修改")
				}
				syncRoleUserCounts(ctx, conn, roleNames(v), id)
			}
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
				a.Current["mustChangePassword"] = true
				return a.Save(ctx)
			},
			"resetMfa": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
				// 用户丢失动态码设备时由管理员重置：清空密钥、关闭开关并吊销旧会话，用户下次登录后重新绑定。
				a.Current["mfa"] = false
				delete(a.Current, "mfaSecretEnc")
				delete(a.Current, "mfaSecretPending")
				delete(a.Current, "mfaEnabledAt")
				a.Current["tokenVersion"] = bumpTokenVersion(a.Current["tokenVersion"])
				return a.Save(ctx)
			},
		},
		BeforeWrite: func(body map[string]any) {
			// 客户端永远不能直接写入密码哈希与 MFA 密钥。
			delete(body, "passwordHash")
			delete(body, "mfaSecretEnc")
			delete(body, "mfaSecretPending")
			delete(body, "providerAccessTokenEnc")
			if v, has := body["roles"]; has {
				// 登录与网关鉴权按字符串数组读取角色；统一成数组，避免逗号分隔的字符串被当成“没有角色”。
				body["roles"] = roleNames(v)
			}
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
				// 仅当开关真的发生变化才校验：编辑表单会原样回传 mfa 字段，未变化时不能误报。
				enabled, _ := v.(bool)
				currentEnabled := false
				if secretEnc := strings.TrimSpace(fmt.Sprint(current["mfaSecretEnc"])); secretEnc != "" && secretEnc != "<nil>" {
					currentEnabled, _ = current["mfa"].(bool)
				}
				if enabled != currentEnabled {
					if !enabled {
						return fmt.Errorf("关闭 MFA 请由用户本人通过个人中心验证动态码后执行")
					}
					return fmt.Errorf("不能直接把 MFA 开关设为开启，请通过个人中心完成绑定")
				}
				delete(body, "mfa")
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
		BeforeDelete: func(ctx context.Context, current map[string]any) error {
			username := strings.TrimSpace(fmt.Sprint(current["username"]))
			if strings.EqualFold(username, "admin") {
				return fmt.Errorf("不能删除内置管理员账号")
			}
			if actor := middleware.ActorFromContext(ctx); actor != "" && strings.EqualFold(actor, username) {
				return fmt.Errorf("不能删除当前登录的账号")
			}
			return nil
		},
		BeforeDeleteDB: func(ctx context.Context, conn *sql.DB, id uint64, current map[string]any) error {
			if err := ensureAdminRemains(ctx, conn, id, current); err != nil {
				return err
			}
			if err := cleanupUserRelatedData(ctx, conn, strings.TrimSpace(fmt.Sprint(current["username"]))); err != nil {
				return err
			}
			syncRoleUserCounts(ctx, conn, nil, id)
			return nil
		},
		AfterCreate: func(ctx context.Context, conn *sql.DB, id uint64, body map[string]any) error {
			username := strings.TrimSpace(fmt.Sprint(body["username"]))
			if username == "" || username == "<nil>" {
				return nil
			}
			for _, role := range rbac.DefaultGlobalRoles() {
				if role.NewUserDefault {
					if err := rbac.EnsureGlobalBinding(ctx, conn, role.Name, username, ""); err != nil {
						return err
					}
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
		// 用户的角色绑定与网关的权限约定都引用角色名，所以角色名创建后不可修改；
		// 内置标记与绑定用户数由平台维护，不接受手工写入。
		BeforeCreate: func(ctx context.Context, body map[string]any) error {
			role := strings.TrimSpace(fmt.Sprint(body["role"]))
			if role == "" || role == "<nil>" {
				return fmt.Errorf("角色名称不能为空")
			}
			if strings.ContainsAny(role, ",，;；") {
				return fmt.Errorf("角色名称不能包含逗号或分号")
			}
			body["role"] = role
			body["builtin"] = false
			body["users"] = 0
			return nil
		},
		BeforeUpdate: func(ctx context.Context, id uint64, current, body map[string]any) error {
			if v, has := body["role"]; has {
				if strings.TrimSpace(fmt.Sprint(v)) != strings.TrimSpace(fmt.Sprint(current["role"])) {
					return fmt.Errorf("角色名称创建后不可修改：用户绑定与权限约定都引用角色名，请改为新建角色")
				}
			}
			delete(body, "builtin")
			delete(body, "users")
			return nil
		},
		BeforeDeleteDB: func(ctx context.Context, conn *sql.DB, id uint64, current map[string]any) error {
			role := strings.TrimSpace(fmt.Sprint(current["role"]))
			if builtin, _ := crud.Bool(current, "builtin"); builtin {
				return fmt.Errorf("内置角色「%s」不能删除", role)
			}
			used, err := countUsersWithRole(ctx, conn, role)
			if err != nil {
				return err
			}
			if used > 0 {
				return fmt.Errorf("仍有 %d 个用户绑定了角色「%s」，请先在用户管理中调整这些用户的角色", used, role)
			}
			return nil
		},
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
		// 审计日志默认按时间倒序；只允许追加，过期数据由留存策略自动清理。
		DefaultSort:  "time",
		DefaultOrder: "descend",
		BeforeUpdate: func(ctx context.Context, id uint64, current, body map[string]any) error {
			return fmt.Errorf("审计日志只允许追加，不允许修改")
		},
		BeforeDelete: func(ctx context.Context, current map[string]any) error {
			return fmt.Errorf("审计日志不允许手动删除，超过留存期的数据会自动清理")
		},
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
}

// ensureAdminRemains 保证删除用户后平台至少还有一个启用的管理员账号。
func ensureAdminRemains(ctx context.Context, conn *sql.DB, id uint64, current map[string]any) error {
	if !hasAdminRole(current["roles"]) {
		return nil
	}
	rows, err := conn.QueryContext(ctx, "SELECT id, data FROM `security_users` WHERE id <> ?", id)
	if err != nil {
		return fmt.Errorf("校验管理员数量失败")
	}
	defer rows.Close()
	for rows.Next() {
		var otherID uint64
		var raw []byte
		if err := rows.Scan(&otherID, &raw); err != nil {
			return fmt.Errorf("校验管理员数量失败")
		}
		data := map[string]any{}
		if json.Unmarshal(raw, &data) != nil || fmt.Sprint(data["status"]) != "Active" {
			continue
		}
		if hasAdminRole(data["roles"]) {
			return nil
		}
	}
	return fmt.Errorf("至少需要保留一个启用的管理员账号")
}

func hasAdminRole(v any) bool {
	switch roles := v.(type) {
	case []string:
		for _, role := range roles {
			if strings.EqualFold(strings.TrimSpace(role), "platform-admin") || strings.EqualFold(strings.TrimSpace(role), "admin") {
				return true
			}
		}
	case []any:
		for _, role := range roles {
			if s, ok := role.(string); ok && (strings.EqualFold(strings.TrimSpace(s), "platform-admin") || strings.EqualFold(strings.TrimSpace(s), "admin")) {
				return true
			}
		}
	}
	return false
}

// roleNames 返回一条用户记录里绑定的全部角色名：兼容数组与逗号分隔字符串（分隔符与网关一致）。
func roleNames(v any) []string {
	out := make([]string, 0, 4)
	switch roles := v.(type) {
	case []string:
		out = append(out, roles...)
	case []any:
		for _, role := range roles {
			if s, ok := role.(string); ok {
				out = append(out, s)
			}
		}
	case string:
		out = append(out, middleware.SplitList(roles)...)
	}
	cleaned := out[:0]
	for _, role := range out {
		if role = strings.TrimSpace(role); role != "" {
			cleaned = append(cleaned, role)
		}
	}
	return cleaned
}

// roleUserCounts 扫描全部用户记录，统计每个角色（不区分大小写）当前绑定的用户数。
func roleUserCounts(ctx context.Context, conn *sql.DB, excludeID uint64) (map[string]int, error) {
	rows, err := conn.QueryContext(ctx, "SELECT id, data FROM `security_users`")
	if err != nil {
		return nil, fmt.Errorf("统计角色绑定用户数失败")
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var id uint64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, fmt.Errorf("统计角色绑定用户数失败")
		}
		if id == excludeID {
			continue
		}
		data := map[string]any{}
		if json.Unmarshal(raw, &data) != nil {
			continue
		}
		for _, role := range roleNames(data["roles"]) {
			counts[strings.ToLower(role)]++
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("统计角色绑定用户数失败")
	}
	return counts, nil
}

// countUsersWithRole 返回绑定了指定角色的用户数。
func countUsersWithRole(ctx context.Context, conn *sql.DB, role string) (int, error) {
	counts, err := roleUserCounts(ctx, conn, 0)
	if err != nil {
		return 0, err
	}
	return counts[strings.ToLower(strings.TrimSpace(role))], nil
}

// syncRoleUserCounts 把每个角色实际绑定的用户数写回角色记录的 users 字段（界面上不再显示手填的数字）。
// 用户记录的增删改发生在钩子里、早于数据库写入，因此用 excludeID 排除正在变更的那条记录，
// 用 pendingRoles 表示它即将生效的角色，这样统计结果就等于写入完成后的状态。
func syncRoleUserCounts(ctx context.Context, conn *sql.DB, pendingRoles []string, excludeID uint64) {
	counts, err := roleUserCounts(ctx, conn, excludeID)
	if err != nil {
		logger.Printf("[auth] %v", err)
		return
	}
	for _, role := range pendingRoles {
		if role = strings.TrimSpace(role); role != "" {
			counts[strings.ToLower(role)]++
		}
	}
	rows, err := conn.QueryContext(ctx, "SELECT id, data FROM `security_roles`")
	if err != nil {
		logger.Printf("[auth] 读取角色列表失败: %v", err)
		return
	}
	type roleRec struct {
		id    uint64
		data  map[string]any
		count int
	}
	updates := make([]roleRec, 0)
	for rows.Next() {
		var id uint64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			continue
		}
		data := map[string]any{}
		if json.Unmarshal(raw, &data) != nil {
			continue
		}
		name := strings.TrimSpace(fmt.Sprint(data["role"]))
		current, _ := data["users"].(float64)
		if want := counts[strings.ToLower(name)]; int(current) != want {
			updates = append(updates, roleRec{id: id, data: data, count: want})
		}
	}
	_ = rows.Close()
	for _, u := range updates {
		u.data["users"] = u.count
		raw, err := json.Marshal(u.data)
		if err != nil {
			continue
		}
		if _, err := conn.ExecContext(ctx, "UPDATE `security_roles` SET data = ? WHERE id = ?", raw, u.id); err != nil {
			logger.Printf("[auth] 更新角色「%s」的绑定用户数失败: %v", u.data["role"], err)
		}
	}
	if len(updates) > 0 {
		cache.New(config.Get("REDIS_ADDR", ""), config.Get("REDIS_PASSWORD", ""), 0).
			Bump(ctx, "kcloudde:crud:security_roles:ver")
	}
}

// auditRetentionDays 解析系统设置中的审计日志留存期；返回 0 表示永久保留。
func auditRetentionDays(ctx context.Context) int {
	raw, ok := fetchSystemSetting(ctx, "auditRetention")
	if !ok {
		return 0
	}
	m := retentionDaysPattern.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		return 0
	}
	days, _ := strconv.Atoi(m[1])
	return days
}

var retentionDaysPattern = regexp.MustCompile(`^(\d+)`)

// startAuditRetentionLoop 每隔一段时间清理超过留存期的审计日志（MySQL 部分；ES 索引需通过 ILM/定时任务清理）。
func startAuditRetentionLoop(conn *sql.DB) {
	go func() {
		for {
			days := auditRetentionDays(context.Background())
			if days > 0 {
				cutoff := time.Now().AddDate(0, 0, -days).Format("2006-01-02 15:04:05")
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
				res, err := conn.ExecContext(ctx,
					"DELETE FROM `security_audit_logs` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.time')) < ?", cutoff)
				if err != nil {
					logger.Printf("[security] 清理过期审计日志失败: %v", err)
				} else if n, _ := res.RowsAffected(); n > 0 {
					logger.Printf("[security] 已清理 %d 条 %d 天前的审计日志", n, days)
					cache.New(config.Get("REDIS_ADDR", ""), config.Get("REDIS_PASSWORD", ""), 0).Bump(ctx, "kcloudde:crud:security_audit_logs:ver")
				}
				cancel()
			}
			time.Sleep(time.Hour)
		}
	}()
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
		if k == "passwordHash" || k == "mfaSecretEnc" || k == "mfaSecretPending" || k == "providerAccessTokenEnc" {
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
	authDB = conn
	auditKafkaProducer = mq.New(config.GetList("KAFKA_BROKERS"), config.Get("KAFKA_AUDIT_TOPIC", "kcloudde.audit"))
	startRBACHTTP(h, conn)
	h.POST("/internal/rbac/fleet-workspace-sync", func(ctx context.Context, c *app.RequestContext) {
		cluster := fleetManagementCluster(ctx, conn)
		if cluster == "" {
			response.OK(c, map[string]any{"synced": false, "reason": "Fleet 管理集群尚未配置"})
			return
		}
		if err := reconcileFleetWorkspaceBindings(ctx, conn, cluster); err != nil {
			logger.Printf("[auth] 立即同步 Fleet Workspace RBAC 失败: %v", err)
			response.Fail(c, http.StatusInternalServerError, "同步 Fleet Workspace RBAC 失败")
			return
		}
		response.OK(c, map[string]any{"synced": true, "managementCluster": cluster})
	})
	if err := ensureBootstrapAdmin(context.Background(), conn); err != nil {
		return err
	}
	if err := rbac.Install(context.Background(), conn); err != nil {
		return fmt.Errorf("初始化 RBAC 内置角色与兼容绑定失败: %w", err)
	}
	if err := ensureGuestAccount(context.Background(), conn); err != nil {
		return fmt.Errorf("初始化游客体验账号失败: %w", err)
	}
	if err := ensureBindingCleanupTaskSchema(context.Background(), conn); err != nil {
		return fmt.Errorf("初始化 RBAC 清理任务表失败: %w", err)
	}
	if err := ensureDefaultAuthConfigs(context.Background(), conn); err != nil {
		return fmt.Errorf("初始化认证 Provider 配置失败: %w", err)
	}
	if err := ensureProfileExtrasTables(context.Background(), conn); err != nil {
		return fmt.Errorf("初始化用户偏好与属性表失败: %w", err)
	}
	startAuthProviderHTTP(h, conn)
	startSAMLProviderHTTP(h, conn)
	startAuthProviderRefreshLoop(conn)
	startDownstreamReconcile(conn)
	startFleetWorkspaceRBACSync(conn)
	// 启动时按真实的用户记录校正一次各角色的绑定用户数（种子数据里的数字只是初始值）。
	syncRoleUserCounts(context.Background(), conn, nil, 0)
	cacheClient := cache.New(config.Get("REDIS_ADDR", ""), config.Get("REDIS_PASSWORD", ""), 0)
	invalidateUsers := func(ctx context.Context) {
		cacheClient.Bump(ctx, "kcloudde:crud:security_users:ver")
	}
	startAuditRetentionLoop(conn)
	startInactiveUserRetentionLoop(conn)
	h.POST("/internal/audit", auditHTTPHandler(conn))
	h.GET("/api/security/profile/preferences", preferencesHandler(conn))
	h.PUT("/api/security/profile/preferences", preferencesHandler(conn))
	h.POST("/api/security/profile/refreshAuthProviderAccess", refreshAuthProviderAccessHandler(conn))
	registerProjectInternalRoutes(h, conn)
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
		profile := publicProfile(data)
		if attrs, attrErr := userAttributes(ctx, conn, username); attrErr == nil {
			for key, value := range attrs {
				profile[key] = value
			}
		}
		identity, identityErr := rbac.EffectiveIdentity(ctx, conn, username, roleNames(data["roles"]), crud.TextField(data, "clusters"))
		if identityErr == nil {
			profile["roles"] = identity.Roles
			profile["clusters"] = identity.Clusters
		}
		response.OK(c, profile)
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
			delete(data, "mustChangePassword")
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
	h.GET("/api/security/auth-settings", func(ctx context.Context, c *app.RequestContext) {
		response.OK(c, map[string]any{
			"mfaRequired":       currentSystemSetting(ctx, "mfa"),
			"passwordPolicy":    currentPasswordPolicy(ctx).name,
			"passwordMinLength": currentSystemSetting(ctx, "password-min-length"),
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
			if err := enforceProviderLogoutPolicy(ctx, conn, data); err != nil {
				response.Fail(c, http.StatusBadRequest, err.Error())
				return
			}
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
	producer := auditKafkaProducer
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
