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
		data["_id"] = id
		// 防止历史/异常数据泄露哈希
		delete(data, "tokenHash")
		out = append(out, data)
	}
	return out, rows.Err()
}

func validateTokenExpiry(raw string) (string, error) {
	expires := strings.TrimSpace(raw)
	if expires == "" || expires == "永不" || expires == "-" {
		return "永不", nil
	}
	if _, err := time.Parse("2006-01-02", expires); err != nil {
		return "", fmt.Errorf("到期时间格式应为 YYYY-MM-DD 或 永不")
	}
	return expires, nil
}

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
			err = conn.QueryRowContext(ctx, "SELECT id, data FROM `system_token_secrets` WHERE id = ?", idRaw).Scan(&id, &raw)
		} else {
			err = conn.QueryRowContext(ctx, "SELECT id, data FROM `system_token_secrets` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.token')) = ? LIMIT 1", tokenPreview).Scan(&id, &raw)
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
		if scope == "*" || strings.Contains(strings.ToLower(scope), "admin") {
			roles = []string{"platform-admin"}
		} else {
			for _, part := range strings.FieldsFunc(scope, func(r rune) bool { return r == ',' || r == ' ' || r == ';' }) {
				if part = strings.TrimSpace(part); part != "" {
					roles = append(roles, part)
				}
			}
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
