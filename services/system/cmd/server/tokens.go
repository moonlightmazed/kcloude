package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

func ensureTokenTable(ctx context.Context, conn *sql.DB) error {
	ddl := "CREATE TABLE IF NOT EXISTS `system_token_secrets` (" +
		"id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT," +
		"name VARCHAR(128) NOT NULL DEFAULT ''," +
		"data JSON NOT NULL," +
		"created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP," +
		"updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP," +
		"PRIMARY KEY (id)," +
		"UNIQUE KEY uniq_token_hash (name)" +
		") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci"
	_, err := conn.ExecContext(ctx, ddl)
	return err
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func tokenOwnerFromRequest(c *app.RequestContext) (string, []string, []string) {
	username := strings.TrimSpace(string(c.GetHeader(middleware.HeaderAuthUser)))
	roles := middleware.SplitList(string(c.GetHeader(middleware.HeaderAuthRoles)))
	groups := middleware.SplitList(string(c.GetHeader(middleware.HeaderAuthGroups)))
	return username, roles, groups
}

func tokenRoleList(v any) []string {
	switch t := v.(type) {
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if s := valueString(item); s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		return middleware.SplitList(t)
	default:
		return nil
	}
}

func isAdminHeader(roles []string) bool {
	for _, role := range roles {
		role = strings.ToLower(strings.TrimSpace(role))
		if role == "admin" || role == "platform-admin" || role == "restricted-admin" {
			return true
		}
	}
	return false
}

func listTokenEntries(ctx context.Context, conn *sql.DB) ([]map[string]any, error) {
	rows, err := conn.QueryContext(ctx, "SELECT id, data FROM `system_token_secrets` ORDER BY id DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id uint64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			continue
		}
		data := map[string]any{}
		if err := json.Unmarshal(raw, &data); err != nil {
			continue
		}
		if kind := valueString(data["kind"]); kind != "" && kind != "api" {
			continue
		}
		data["_id"] = id
		delete(data, "tokenHash")
		out = append(out, data)
	}
	return out, rows.Err()
}

func filterTokensForActor(tokens []map[string]any, actor string, admin, all bool) []map[string]any {
	if admin && all {
		return tokens
	}
	out := make([]map[string]any, 0, len(tokens))
	for _, token := range tokens {
		owner := valueString(token["owner"])
		if owner == "" {
			owner = valueString(token["createdBy"])
		}
		if admin || owner == actor {
			out = append(out, token)
		}
	}
	return out
}

// validateTokenExpiry 解析 Token 有效期：绝对日期（YYYY-MM-DD）、相对天数（7 天 / 30d）或“永不”。
func validateTokenExpiry(raw string) (string, error) {
	expires := strings.TrimSpace(raw)
	if expires == "" || expires == "永不" || expires == "-" {
		return "永不", nil
	}
	if t, err := time.Parse("2006-01-02", expires); err == nil {
		if t.Before(time.Now()) {
			return "", fmt.Errorf("到期时间不能早于今天")
		}
		return expires, nil
	}
	if m := tokenExpiryDaysPattern.FindStringSubmatch(strings.ToLower(expires)); m != nil {
		days, err := strconv.Atoi(m[1])
		if err != nil || days <= 0 {
			return "", fmt.Errorf("有效期天数必须大于 0")
		}
		return time.Now().AddDate(0, 0, days).Format("2006-01-02"), nil
	}
	return "", fmt.Errorf("有效期格式应为 YYYY-MM-DD、N 天（如 30 天）或 永不")
}

var tokenExpiryDaysPattern = regexp.MustCompile(`^(\d+)\s*(天|日|d)$`)

func tokenListHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		actor, roles, _ := tokenOwnerFromRequest(c)
		if actor == "" {
			response.Fail(c, http.StatusUnauthorized, "缺少当前用户信息")
			return
		}
		admin := isAdminHeader(roles)
		all := strings.EqualFold(strings.TrimSpace(string(c.Query("all"))), "true") || strings.TrimSpace(string(c.Query("all"))) == "1"
		tokens, err := listTokenEntries(ctx, conn)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取 API Token 失败")
			return
		}
		tokens = filterTokensForActor(tokens, actor, admin, all)
		response.OK(c, map[string]any{"tokens": tokens})
	}
}

func tokenCreateHandler(conn *sql.DB, invalidate func(context.Context)) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		body, err := decodeBody(c)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		actor, roles, groups := tokenOwnerFromRequest(c)
		if actor == "" {
			response.Fail(c, http.StatusUnauthorized, "缺少当前用户信息")
			return
		}
		description := valueString(body["description"])
		if description == "" {
			description = valueString(body["name"])
		}
		if description == "" {
			description = fmt.Sprintf("API Token %d", time.Now().Unix())
		}
		maxTTLMinutes := 129600
		if _, data, err := settingData(ctx, conn, "auth-token-max-ttl-minutes"); err == nil && data != nil {
			if n, ok := settingInt(data["value"]); ok && n > 0 {
				maxTTLMinutes = n
			}
		}
		ttlMinutes := 0
		if raw, has := body["ttlMinutes"]; has && raw != nil {
			n, ok := settingInt(raw)
			if !ok || n <= 0 {
				response.Fail(c, http.StatusBadRequest, "ttlMinutes 必须是正整数")
				return
			}
			if n > maxTTLMinutes {
				response.Fail(c, http.StatusBadRequest, fmt.Sprintf("TTL 不能超过 %d 分钟", maxTTLMinutes))
				return
			}
			ttlMinutes = n
		} else if rawExpires := valueString(body["expires"]); rawExpires != "" {
			expires, err := validateTokenExpiry(rawExpires)
			if err != nil {
				response.Fail(c, http.StatusBadRequest, err.Error())
				return
			}
			if expires != "永不" && expires != "-" {
				if t, err := time.Parse("2006-01-02", expires); err == nil {
					ttlMinutes = int(time.Until(t.Add(24 * time.Hour)).Minutes())
					if ttlMinutes > maxTTLMinutes {
						ttlMinutes = maxTTLMinutes
					}
				}
			}
		}
		clusterID := valueString(body["clusterId"])
		clusterName := ""
		if clusterID != "" {
			if name, err := resolveClusterName(ctx, conn, clusterID); err == nil {
				clusterName = name
			}
		}
		clusters := "全部"
		if clusterName != "" {
			clusters = clusterName
		} else if clusterID != "" {
			clusters = clusterID
		} else if raw := valueString(body["clusters"]); raw != "" && raw != "全部" && raw != "*" {
			// 兼容旧表单：仍只作为集群范围，不再作为权限范围。
			clusters = raw
		}
		rawBytes := make([]byte, 24)
		if _, err := rand.Read(rawBytes); err != nil {
			response.Fail(c, http.StatusInternalServerError, "生成 API Token 失败")
			return
		}
		rawToken := "km_" + hex.EncodeToString(rawBytes)
		hash := hashToken(rawToken)
		preview := "km_****_" + rawToken[len(rawToken)-8:]
		now := time.Now().UTC()
		entry := map[string]any{
			"name": description, "description": description, "kind": "api", "token": preview,
			"owner": actor, "roles": roles, "groups": groups, "clusters": clusters,
			"clusterId": clusterID, "clusterName": clusterName,
			"createdAt": now.Format(time.RFC3339), "status": "Active",
			"isDerived": false, "ttlMinutes": ttlMinutes,
		}
		if ttlMinutes > 0 {
			entry["ttl"] = fmt.Sprintf("%dm", ttlMinutes)
			entry["expiresAt"] = now.Add(time.Duration(ttlMinutes) * time.Minute).Format(time.RFC3339)
			entry["expires"] = now.Add(time.Duration(ttlMinutes) * time.Minute).Format("2006-01-02")
		} else {
			entry["ttl"] = "永不"
			entry["expires"] = "永不"
		}
		raw, _ := json.Marshal(entry)
		res, err := conn.ExecContext(ctx, "INSERT INTO `system_token_secrets` (name, data) VALUES (?, ?)", hash, raw)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "保存 API Token 失败")
			return
		}
		id, _ := res.LastInsertId()
		entry["_id"] = uint64(id)
		invalidate(ctx)
		updated, _ := listTokenEntries(ctx, conn)
		response.OK(c, map[string]any{
			"id": uint64(id), "token": rawToken, "rawToken": rawToken, "entry": entry,
			"tokens": filterTokensForActor(updated, actor, isAdminHeader(roles), false),
		})
	}
}

func tokenUpdateHandler(conn *sql.DB, invalidate func(context.Context)) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		idRaw := strings.TrimSpace(string(c.Param("id")))
		id, err := strconv.ParseUint(idRaw, 10, 64)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, "无效的 Token ID")
			return
		}
		actor, roles, _ := tokenOwnerFromRequest(c)
		if actor == "" {
			response.Fail(c, http.StatusUnauthorized, "缺少当前用户信息")
			return
		}
		var raw []byte
		err = conn.QueryRowContext(ctx, "SELECT data FROM `system_token_secrets` WHERE id = ? AND (JSON_EXTRACT(data, '$.kind') IS NULL OR JSON_UNQUOTE(JSON_EXTRACT(data, '$.kind')) = 'api')", id).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			response.Fail(c, http.StatusNotFound, "API Token 不存在")
			return
		}
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取 API Token 失败")
			return
		}
		data := map[string]any{}
		if err := json.Unmarshal(raw, &data); err != nil {
			response.Fail(c, http.StatusInternalServerError, "API Token 数据异常")
			return
		}
		if owner := valueString(data["owner"]); owner != actor && !isAdminHeader(roles) {
			response.Fail(c, http.StatusForbidden, "只能管理自己的 API Token")
			return
		}
		body, err := decodeBody(c)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		if desc := valueString(body["description"]); desc != "" {
			data["description"] = desc
			data["name"] = desc
		}
		if enabled, ok := body["enabled"].(bool); ok {
			if enabled {
				data["status"] = "Active"
				delete(data, "revokedAt")
			} else {
				data["status"] = "Disabled"
				data["revokedAt"] = crud.Now()
			}
		}
		updated, _ := json.Marshal(data)
		if _, err := conn.ExecContext(ctx, "UPDATE `system_token_secrets` SET data = ? WHERE id = ?", updated, id); err != nil {
			response.Fail(c, http.StatusInternalServerError, "更新 API Token 失败")
			return
		}
		invalidate(ctx)
		data["_id"] = id
		response.OK(c, data)
	}
}

func tokenDeleteHandler(conn *sql.DB, invalidate func(context.Context)) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		idRaw := strings.TrimSpace(string(c.Param("id")))
		id, err := strconv.ParseUint(idRaw, 10, 64)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, "无效的 Token ID")
			return
		}
		actor, roles, _ := tokenOwnerFromRequest(c)
		if actor == "" {
			response.Fail(c, http.StatusUnauthorized, "缺少当前用户信息")
			return
		}
		var raw []byte
		err = conn.QueryRowContext(ctx, "SELECT data FROM `system_token_secrets` WHERE id = ? AND (JSON_EXTRACT(data, '$.kind') IS NULL OR JSON_UNQUOTE(JSON_EXTRACT(data, '$.kind')) = 'api')", id).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			response.Fail(c, http.StatusNotFound, "API Token 不存在")
			return
		}
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取 API Token 失败")
			return
		}
		data := map[string]any{}
		if err := json.Unmarshal(raw, &data); err != nil {
			response.Fail(c, http.StatusInternalServerError, "API Token 数据异常")
			return
		}
		if owner := valueString(data["owner"]); owner != actor && !isAdminHeader(roles) {
			response.Fail(c, http.StatusForbidden, "只能删除自己的 API Token")
			return
		}
		data["status"] = "Disabled"
		data["revokedAt"] = crud.Now()
		updated, _ := json.Marshal(data)
		if _, err := conn.ExecContext(ctx, "UPDATE `system_token_secrets` SET data = ? WHERE id = ?", updated, id); err != nil {
			response.Fail(c, http.StatusInternalServerError, "吊销 API Token 失败")
			return
		}
		invalidate(ctx)
		data["_id"] = id
		response.OK(c, data)
	}
}

func tokenRevokeHandler(conn *sql.DB, invalidate func(context.Context)) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		body, err := decodeBody(c)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		actor, roles, _ := tokenOwnerFromRequest(c)
		tokenPreview := valueString(body["token"])
		idRaw := valueString(body["id"])
		if tokenPreview == "" && idRaw == "" {
			response.Fail(c, http.StatusBadRequest, "缺少 token 或 id")
			return
		}
		var id uint64
		var raw []byte
		if idRaw != "" {
			err = conn.QueryRowContext(ctx, "SELECT id, data FROM `system_token_secrets` WHERE id = ? AND (JSON_EXTRACT(data, '$.kind') IS NULL OR JSON_UNQUOTE(JSON_EXTRACT(data, '$.kind')) = 'api')", idRaw).Scan(&id, &raw)
		} else {
			err = conn.QueryRowContext(ctx, "SELECT id, data FROM `system_token_secrets` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.token')) = ? AND (JSON_EXTRACT(data, '$.kind') IS NULL OR JSON_UNQUOTE(JSON_EXTRACT(data, '$.kind')) = 'api') LIMIT 1", tokenPreview).Scan(&id, &raw)
		}
		if errors.Is(err, sql.ErrNoRows) {
			response.Fail(c, http.StatusNotFound, "API Token 不存在")
			return
		}
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取 API Token 失败")
			return
		}
		data := map[string]any{}
		if err := json.Unmarshal(raw, &data); err != nil {
			response.Fail(c, http.StatusInternalServerError, "API Token 数据异常")
			return
		}
		if owner := valueString(data["owner"]); owner != actor && !isAdminHeader(roles) {
			response.Fail(c, http.StatusForbidden, "只能吊销自己的 API Token")
			return
		}
		data["status"] = "Disabled"
		data["revokedAt"] = crud.Now()
		updatedRaw, _ := json.Marshal(data)
		if _, err := conn.ExecContext(ctx, "UPDATE `system_token_secrets` SET data = ? WHERE id = ?", updatedRaw, id); err != nil {
			response.Fail(c, http.StatusInternalServerError, "吊销 API Token 失败")
			return
		}
		invalidate(ctx)
		tokens, _ := listTokenEntries(ctx, conn)
		entry := map[string]any{}
		for k, v := range data {
			entry[k] = v
		}
		entry["_id"] = id
		response.OK(c, map[string]any{"token": entry, "tokens": filterTokensForActor(tokens, actor, isAdminHeader(roles), false)})
	}
}

func resolveClusterName(ctx context.Context, conn *sql.DB, clusterRef string) (string, error) {
	rows, err := conn.QueryContext(ctx, "SELECT data FROM `cluster_clusters`")
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			continue
		}
		data := map[string]any{}
		if json.Unmarshal(raw, &data) != nil {
			continue
		}
		if valueString(data["clusterId"]) == clusterRef || valueString(data["id"]) == clusterRef {
			if name := valueString(data["name"]); name != "" {
				return name, nil
			}
		}
	}
	return "", sql.ErrNoRows
}

func fetchEffectiveIdentity(ctx context.Context, username string) ([]string, string, bool, error) {
	target := strings.TrimRight(config.Get("SVC_SECURITY", "http://127.0.0.1:9006"), "/") + "/internal/rbac/effective?username=" + url.QueryEscape(username)
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target, nil)
	if err != nil {
		return nil, "", false, err
	}
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		return nil, "", false, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 300 {
		return nil, "", false, fmt.Errorf("auth effective HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Code int `json:"code"`
		Data struct {
			Roles    []string `json:"Roles"`
			Clusters string   `json:"Clusters"`
			Admin    bool     `json:"Admin"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.Code != 0 {
		return nil, "", false, fmt.Errorf("解析有效权限失败")
	}
	return parsed.Data.Roles, parsed.Data.Clusters, parsed.Data.Admin, nil
}

func touchTokenLastUsed(ctx context.Context, conn *sql.DB, id uint64, data map[string]any) {
	last := valueString(data["lastUsedAt"])
	if last != "" {
		if t, err := time.Parse(time.RFC3339, last); err == nil && time.Since(t) < time.Minute {
			return
		}
	}
	now := time.Now().UTC().Format(time.RFC3339)
	data["lastUsedAt"] = now
	data["activityLastSeenAt"] = now
	raw, _ := json.Marshal(data)
	_, _ = conn.ExecContext(ctx, "UPDATE `system_token_secrets` SET data = ? WHERE id = ?", raw, id)
}

func verifyTokenInternalHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		body, err := decodeBody(c)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, "请求体格式错误")
			return
		}
		rawToken := valueString(body["token"])
		if !strings.HasPrefix(rawToken, "km_") || len(rawToken) < 16 {
			response.Fail(c, http.StatusUnauthorized, "令牌无效")
			return
		}
		var id uint64
		var raw []byte
		err = conn.QueryRowContext(ctx, "SELECT id, data FROM `system_token_secrets` WHERE name = ? LIMIT 1", hashToken(rawToken)).Scan(&id, &raw)
		if errors.Is(err, sql.ErrNoRows) {
			response.Fail(c, http.StatusUnauthorized, "令牌无效")
			return
		}
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取 API Token 失败")
			return
		}
		data := map[string]any{}
		if err := json.Unmarshal(raw, &data); err != nil {
			response.Fail(c, http.StatusInternalServerError, "API Token 数据异常")
			return
		}
		if kind := valueString(data["kind"]); kind != "" && kind != "api" {
			response.Fail(c, http.StatusUnauthorized, "kubeconfig Token 不能用于平台 API 认证")
			return
		}
		if valueString(data["status"]) != "Active" {
			response.Fail(c, http.StatusUnauthorized, "令牌已吊销")
			return
		}
		if expiresAt := valueString(data["expiresAt"]); expiresAt != "" {
			if t, err := time.Parse(time.RFC3339, expiresAt); err == nil && time.Now().After(t) {
				response.Fail(c, http.StatusUnauthorized, "令牌已过期")
				return
			}
		} else if expires := valueString(data["expires"]); expires != "" && expires != "永不" && expires != "-" {
			if t, err := time.Parse("2006-01-02", expires); err == nil && time.Now().After(t.Add(24*time.Hour)) {
				response.Fail(c, http.StatusUnauthorized, "令牌已过期")
				return
			}
		}
		owner := valueString(data["owner"])
		if owner == "" {
			response.Fail(c, http.StatusUnauthorized, "旧版角色列表 Token 已失效，请重新创建")
			return
		}
		var userRaw []byte
		err = conn.QueryRowContext(ctx, "SELECT data FROM `security_users` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.username')) = ? ORDER BY id LIMIT 1", owner).Scan(&userRaw)
		if errors.Is(err, sql.ErrNoRows) {
			response.Fail(c, http.StatusUnauthorized, "Token 所属用户不存在")
			return
		}
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取 Token 所属用户失败")
			return
		}
		user := map[string]any{}
		if err := json.Unmarshal(userRaw, &user); err != nil {
			response.Fail(c, http.StatusInternalServerError, "用户数据异常")
			return
		}
		if valueString(user["status"]) != "Active" {
			response.Fail(c, http.StatusForbidden, "Token 所属用户已被禁用")
			return
		}
		roles := tokenRoleList(data["roles"])
		clusters := valueString(data["clusters"])
		if clusters == "" {
			clusters = "全部"
		}
		if effectiveRoles, effectiveClusters, _, err := fetchEffectiveIdentity(ctx, owner); err == nil {
			if len(effectiveRoles) > 0 {
				roles = effectiveRoles
			}
			if effectiveClusters != "" {
				clusters = effectiveClusters
			}
		}
		if clusterID := valueString(data["clusterId"]); clusterID != "" {
			clusterName := valueString(data["clusterName"])
			if clusterName == "" {
				if name, err := resolveClusterName(ctx, conn, clusterID); err == nil {
					clusterName = name
				}
			}
			if clusterName == "" {
				clusterName = clusterID
			}
			allowed, restricted := middleware.ParsedClusterScope(clusters)
			if restricted && !allowed[clusterName] {
				response.Fail(c, http.StatusForbidden, "Token 所属用户无权访问集群 "+clusterName)
				return
			}
			clusters = clusterName
		}
		touchTokenLastUsed(ctx, conn, id, data)
		name := valueString(data["description"])
		if name == "" {
			name = valueString(data["name"])
		}
		response.OK(c, map[string]any{
			"username": owner,
			"name":     name,
			"email":    valueString(user["email"]),
			"roles":    roles,
			"clusters": clusters,
			"mfa":      false,
			"status":   "Active",
		})
	}
}

func invalidateLegacyAPITokens(ctx context.Context, conn *sql.DB) error {
	rows, err := conn.QueryContext(ctx, "SELECT id, data FROM `system_token_secrets` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.kind')) = 'api' OR JSON_EXTRACT(data, '$.kind') IS NULL")
	if err != nil {
		return err
	}
	type rec struct {
		id   uint64
		data map[string]any
	}
	var updates []rec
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
		if valueString(data["owner"]) == "" && valueString(data["status"]) == "Active" {
			data["status"] = "Disabled"
			data["revokedAt"] = crud.Now()
			data["revokedReason"] = "旧版角色列表 Token 已失效"
			updates = append(updates, rec{id: id, data: data})
		}
	}
	_ = rows.Close()
	for _, item := range updates {
		raw, _ := json.Marshal(item.data)
		if _, err := conn.ExecContext(ctx, "UPDATE `system_token_secrets` SET data = ? WHERE id = ?", raw, item.id); err != nil {
			return err
		}
	}
	return rows.Err()
}

func revokeUserTokensHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		body, err := decodeBody(c)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		username := valueString(body["username"])
		if username == "" {
			response.Fail(c, http.StatusBadRequest, "缺少 username")
			return
		}
		rows, err := conn.QueryContext(ctx, "SELECT id, data FROM `system_token_secrets` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.kind')) = 'api'")
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取 API Token 失败")
			return
		}
		type rec struct {
			id   uint64
			data map[string]any
		}
		var updates []rec
		for rows.Next() {
			var id uint64
			var raw []byte
			if err := rows.Scan(&id, &raw); err != nil {
				continue
			}
			data := map[string]any{}
			if json.Unmarshal(raw, &data) != nil || valueString(data["owner"]) != username {
				continue
			}
			if valueString(data["status"]) == "Active" {
				data["status"] = "Disabled"
				data["revokedAt"] = crud.Now()
				data["revokedReason"] = "用户已删除"
				updates = append(updates, rec{id: id, data: data})
			}
		}
		_ = rows.Close()
		for _, item := range updates {
			raw, _ := json.Marshal(item.data)
			_, _ = conn.ExecContext(ctx, "UPDATE `system_token_secrets` SET data = ? WHERE id = ?", raw, item.id)
		}
		response.OK(c, map[string]any{"revoked": len(updates)})
	}
}

func startTokenPurgeLoop(conn *sql.DB) {
	go func() {
		for {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			rows, err := conn.QueryContext(ctx, "SELECT id, data FROM `system_token_secrets` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.kind')) = 'api' OR JSON_EXTRACT(data, '$.kind') IS NULL")
			if err == nil {
				type rec struct {
					id   uint64
					data map[string]any
				}
				var removals []rec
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
					if valueString(data["status"]) != "Active" {
						revoked := valueString(data["revokedAt"])
						if t, err := time.Parse("2006-01-02 15:04:05", revoked); err == nil && time.Since(t) > 30*24*time.Hour {
							removals = append(removals, rec{id: id, data: data})
						}
					}
					if expiresAt := valueString(data["expiresAt"]); expiresAt != "" {
						if t, err := time.Parse(time.RFC3339, expiresAt); err == nil && time.Since(t) > 30*24*time.Hour {
							removals = append(removals, rec{id: id, data: data})
						}
					}
				}
				_ = rows.Close()
				for _, item := range removals {
					_, _ = conn.ExecContext(ctx, "DELETE FROM `system_token_secrets` WHERE id = ?", item.id)
				}
			}
			cancel()
			time.Sleep(time.Hour)
		}
	}()
}
