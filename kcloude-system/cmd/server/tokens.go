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
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/crud"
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
		// 防止历史/异常数据泄露哈希
		delete(data, "tokenHash")
		out = append(out, data)
	}
	return out, rows.Err()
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
		tokens, err := listTokenEntries(ctx, conn)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取 API Token 失败")
			return
		}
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
		tokens, err := listTokenEntries(ctx, conn)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取 API Token 失败")
			return
		}
		name := valueString(body["name"])
		if name == "" {
			name = fmt.Sprintf("API Token %d", len(tokens)+1)
		}
		scope := valueString(body["scope"])
		if scope == "" {
			scope = "developer"
		}
		expires, err := validateTokenExpiry(valueString(body["expires"]))
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		rawBytes := make([]byte, 24)
		if _, err := rand.Read(rawBytes); err != nil {
			response.Fail(c, http.StatusInternalServerError, "生成 API Token 失败")
			return
		}
		rawToken := "km_" + hex.EncodeToString(rawBytes)
		hash := hashToken(rawToken)
		preview := "km_****_" + rawToken[len(rawToken)-8:]
		clusters := valueString(body["clusters"])
		if clusters == "" {
			clusters = "全部"
		}
		entry := map[string]any{
			"name":      name,
			"kind":      "api",
			"token":     preview,
			"scope":     scope,
			"clusters":  clusters,
			"createdAt": crud.Now(),
			"expires":   expires,
			"status":    "Active",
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
		response.OK(c, map[string]any{"token": entry, "rawToken": rawToken, "tokens": updated})
	}
}

func tokenRevokeHandler(conn *sql.DB, invalidate func(context.Context)) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		body, err := decodeBody(c)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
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
		response.OK(c, map[string]any{"token": entry, "tokens": tokens})
	}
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
		var raw []byte
		err = conn.QueryRowContext(ctx, "SELECT data FROM `system_token_secrets` WHERE name = ? LIMIT 1", hashToken(rawToken)).Scan(&raw)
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
		if expires := valueString(data["expires"]); expires != "" && expires != "永不" && expires != "-" {
			if t, err := time.Parse("2006-01-02", expires); err == nil && time.Now().After(t.Add(24*time.Hour)) {
				response.Fail(c, http.StatusUnauthorized, "令牌已过期")
				return
			}
		}
		scope := valueString(data["scope"])
		roles := []string{}
		// scope 按完整词匹配：包含逗号/空格分隔的多个角色，"admin"/"*" 表示管理员。
		// 不能用 strings.Contains(scope, "admin")，否则 "non-admin" 之类的范围也会被当成管理员。
		for _, part := range strings.FieldsFunc(scope, func(r rune) bool { return r == ',' || r == '，' || r == ' ' || r == ';' }) {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if part == "*" || strings.EqualFold(part, "admin") || strings.EqualFold(part, "platform-admin") {
				roles = []string{"platform-admin"}
				break
			}
			roles = append(roles, part)
		}
		if len(roles) == 0 {
			response.Fail(c, http.StatusUnauthorized, "令牌未配置有效权限范围")
			return
		}
		clusters := valueString(data["clusters"])
		if clusters == "" {
			clusters = "全部"
		}
		name := valueString(data["name"])
		response.OK(c, map[string]any{
			"username": "api-token:" + name,
			"name":     name,
			"email":    "",
			"roles":    roles,
			"clusters": clusters,
			"mfa":      false,
			"status":   "Active",
		})
	}
}
