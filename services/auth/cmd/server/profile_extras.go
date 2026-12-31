package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

func ensureProfileExtrasTables(ctx context.Context, conn *sql.DB) error {
	for _, table := range []string{"security_user_preferences", "security_user_attributes"} {
		ddl := "CREATE TABLE IF NOT EXISTS `" + table + "` (" +
			"id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT," +
			"name VARCHAR(191) NOT NULL DEFAULT ''," +
			"data JSON NOT NULL," +
			"created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP," +
			"updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP," +
			"PRIMARY KEY (id)," +
			"UNIQUE KEY uniq_name (name)" +
			") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci"
		if _, err := conn.ExecContext(ctx, ddl); err != nil {
			return err
		}
	}
	return nil
}

func loadProfileExtras(ctx context.Context, conn *sql.DB, table, username string) (map[string]any, error) {
	var raw []byte
	err := conn.QueryRowContext(ctx, "SELECT data FROM `"+table+"` WHERE name = ? LIMIT 1", username).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	data := map[string]any{}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	return data, nil
}

func saveProfileExtras(ctx context.Context, conn *sql.DB, table, username string, data map[string]any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, "INSERT INTO `"+table+"` (name, data) VALUES (?, ?) ON DUPLICATE KEY UPDATE data = VALUES(data)", username, raw)
	return err
}

func userPreferences(ctx context.Context, conn *sql.DB, username string) (map[string]any, error) {
	data, err := loadProfileExtras(ctx, conn, "security_user_preferences", username)
	if err != nil {
		return nil, err
	}
	if prefs, ok := data["preferences"].(map[string]any); ok {
		return prefs, nil
	}
	return map[string]any{}, nil
}

func userAttributes(ctx context.Context, conn *sql.DB, username string) (map[string]any, error) {
	data, err := loadProfileExtras(ctx, conn, "security_user_attributes", username)
	if err != nil {
		return nil, err
	}
	if data == nil {
		data = map[string]any{}
	}
	if _, ok := data["extra"]; !ok {
		data["extra"] = map[string]any{}
	}
	if _, ok := data["groupPrincipals"]; !ok {
		data["groupPrincipals"] = []any{}
	}
	return data, nil
}

func upsertUserAttributes(ctx context.Context, conn *sql.DB, username string, groups []string, extra map[string]any) error {
	data, err := userAttributes(ctx, conn, username)
	if err != nil {
		return err
	}
	if groups != nil {
		items := make([]any, 0, len(groups))
		for _, g := range groups {
			if s := strings.TrimSpace(g); s != "" {
				items = append(items, s)
			}
		}
		data["groupPrincipals"] = items
	}
	if extra != nil {
		data["extra"] = extra
	}
	data["lastRefresh"] = time.Now().Format("2006-01-02 15:04:05")
	return saveProfileExtras(ctx, conn, "security_user_attributes", username, data)
}

func preferencesHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		username := strings.TrimSpace(string(c.GetHeader(middleware.HeaderAuthUser)))
		if username == "" {
			response.Fail(c, http.StatusUnauthorized, "缺少当前用户信息")
			return
		}
		if string(c.Request.Method()) == http.MethodGet {
			prefs, err := userPreferences(ctx, conn, username)
			if err != nil {
				response.Fail(c, http.StatusInternalServerError, "读取用户偏好失败")
				return
			}
			response.OK(c, prefs)
			return
		}
		body, err := decodeJSONBody(c)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		prefs, err := userPreferences(ctx, conn, username)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取用户偏好失败")
			return
		}
		for key, value := range body {
			if strings.TrimSpace(key) == "" {
				continue
			}
			if value == nil {
				delete(prefs, key)
			} else {
				prefs[key] = value
			}
		}
		if err := saveProfileExtras(ctx, conn, "security_user_preferences", username, map[string]any{"preferences": prefs}); err != nil {
			response.Fail(c, http.StatusInternalServerError, "保存用户偏好失败")
			return
		}
		response.OK(c, prefs)
	}
}

func refreshAuthProviderAccessHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		username := strings.TrimSpace(string(c.GetHeader(middleware.HeaderAuthUser)))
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
		provider := strings.TrimSpace(crud.TextField(data, "authProvider"))
		if provider == "" || provider == "local" {
			_ = upsertUserAttributes(ctx, conn, username, nil, nil)
			attrs, _ := userAttributes(ctx, conn, username)
			response.OK(c, map[string]any{"provider": "local", "groups": []string{}, "attributes": attrs})
			return
		}
		groups, err := refreshProviderGroups(ctx, conn, provider, username)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		if err := upsertUserAttributes(ctx, conn, username, groups, nil); err != nil {
			logger.Printf("[security] 保存用户属性失败: %v", err)
		}
		attrs, _ := userAttributes(ctx, conn, username)
		response.OK(c, map[string]any{"provider": provider, "groups": groups, "attributes": attrs})
	}
}

func revokeUserTokensInSystem(ctx context.Context, username string) error {
	target := strings.TrimRight(config.Get("SVC_SYSTEM", "http://127.0.0.1:9011"), "/") + "/internal/tokens/revoke-user"
	payload, _ := json.Marshal(map[string]string{"username": username})
	reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("system revoke-user HTTP %d", resp.StatusCode)
	}
	return nil
}

func cleanupUserRelatedData(ctx context.Context, conn *sql.DB, username string) error {
	if username == "" {
		return nil
	}
	for _, table := range []string{"security_user_preferences", "security_user_attributes"} {
		if _, err := conn.ExecContext(ctx, "DELETE FROM `"+table+"` WHERE name = ?", username); err != nil && !strings.Contains(strings.ToLower(err.Error()), "doesn't exist") {
			return err
		}
	}
	for _, table := range []string{"security_global_role_bindings", "security_cluster_role_template_bindings", "security_project_role_template_bindings"} {
		if _, err := conn.ExecContext(ctx, "DELETE FROM `"+table+"` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.userName')) = ?", username); err != nil && !strings.Contains(strings.ToLower(err.Error()), "doesn't exist") {
			return err
		}
	}
	if _, err := conn.ExecContext(ctx, "DELETE FROM `security_group_members` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.userName')) = ?", username); err != nil && !strings.Contains(strings.ToLower(err.Error()), "doesn't exist") {
		return err
	}
	if err := revokeUserTokensInSystem(ctx, username); err != nil {
		logger.Printf("[security] 通知系统服务吊销用户 %s 的 Token 失败: %v", username, err)
	}
	return nil
}

func lastActivityTime(data map[string]any) time.Time {
	for _, key := range []string{"activityLastSeenAt", "lastLogin"} {
		raw := strings.TrimSpace(crud.TextField(data, key))
		if raw == "" {
			continue
		}
		for _, layout := range []string{"2006-01-02 15:04:05", time.RFC3339} {
			if t, err := time.ParseInLocation(layout, raw, time.Local); err == nil {
				return t
			}
		}
	}
	return time.Time{}
}

func inactiveUserRetentionPass(ctx context.Context, conn *sql.DB, dryRun bool) (int, int, error) {
	disableDays := 0
	deleteDays := 0
	if raw, ok := fetchSystemSetting(ctx, "disable-inactive-user-after"); ok {
		_, _ = fmt.Sscanf(strings.TrimSpace(raw), "%d", &disableDays)
	}
	if raw, ok := fetchSystemSetting(ctx, "delete-inactive-user-after"); ok {
		_, _ = fmt.Sscanf(strings.TrimSpace(raw), "%d", &deleteDays)
	}
	if disableDays <= 0 && deleteDays <= 0 {
		return 0, 0, nil
	}
	rows, err := conn.QueryContext(ctx, "SELECT id, data FROM `security_users`")
	if err != nil {
		return 0, 0, err
	}
	type userRec struct {
		id    uint64
		data  map[string]any
		uname string
	}
	var users []userRec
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
		users = append(users, userRec{id: id, data: data, uname: crud.TextField(data, "username")})
	}
	_ = rows.Close()
	disabled, deleted := 0, 0
	now := time.Now()
	for _, user := range users {
		if user.uname == "" || strings.EqualFold(user.uname, "admin") || crud.TextField(user.data, "status") != "Active" {
			continue
		}
		if hasAdminRole(user.data["roles"]) {
			continue
		}
		last := lastActivityTime(user.data)
		if last.IsZero() {
			continue
		}
		if deleteDays > 0 && now.Sub(last) > time.Duration(deleteDays)*24*time.Hour {
			if dryRun {
				logger.Printf("[security] 用户保留 dry-run: 将删除不活跃用户 %s", user.uname)
				deleted++
				continue
			}
			if err := cleanupUserRelatedData(ctx, conn, user.uname); err == nil {
				if _, err := conn.ExecContext(ctx, "DELETE FROM `security_users` WHERE id = ?", user.id); err == nil {
					deleted++
				}
			}
			continue
		}
		if disableDays > 0 && now.Sub(last) > time.Duration(disableDays)*24*time.Hour {
			if dryRun {
				logger.Printf("[security] 用户保留 dry-run: 将禁用不活跃用户 %s", user.uname)
				disabled++
				continue
			}
			user.data["status"] = "Disabled"
			user.data["disabledReason"] = "长期未活跃"
			user.data["tokenVersion"] = bumpTokenVersion(user.data["tokenVersion"])
			raw, _ := json.Marshal(user.data)
			if _, err := conn.ExecContext(ctx, "UPDATE `security_users` SET data = ? WHERE id = ?", raw, user.id); err == nil {
				disabled++
			}
		}
	}
	return disabled, deleted, nil
}

func startInactiveUserRetentionLoop(conn *sql.DB) {
	go func() {
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			dryRun := false
			if raw, ok := fetchSystemSetting(ctx, "user-retention-dry-run"); ok && (raw == "true" || raw == "1") {
				dryRun = true
			}
			if disabled, deleted, err := inactiveUserRetentionPass(ctx, conn, dryRun); err != nil {
				logger.Printf("[security] 不活跃用户清理失败: %v", err)
			} else if disabled > 0 || deleted > 0 {
				logger.Printf("[security] 不活跃用户清理完成: 禁用 %d，删除 %d，dryRun=%v", disabled, deleted, dryRun)
			}
			cancel()
			time.Sleep(time.Hour)
		}
	}()
}
