package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"

	"kcloude/kcloude-common/cache"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/netguard"
	"kcloude/kcloude-common/response"
)

// 系统模块：平台设置项。默认端口 9011。
var resources = []*crud.Resource{
	{
		Name:      "settings",
		Table:     "system_settings",
		NameField: "key",
		Search:    []string{"key", "value", "category"},
		Filter:    []string{"category"},
		Sort:      []string{"key", "category"},
		BeforeCreate: func(ctx context.Context, body map[string]any) error {
			key := valueString(body["key"])
			if key == "" {
				return fmt.Errorf("设置键不能为空")
			}
			if _, has := body["value"]; !has {
				return fmt.Errorf("缺少设置值")
			}
			if err := validateSettingValue(key, body["value"]); err != nil {
				return err
			}
			if valueString(body["category"]) == "" {
				if spec, ok := findSettingSpec(key); ok {
					body["category"] = spec.Category
				}
			}
			return nil
		},
		ValidateCreate: func(ctx context.Context, conn *sql.DB, body map[string]any) error {
			return validateSettingValue(valueString(body["key"]), body["value"])
		},
		ValidateUpdate: func(ctx context.Context, conn *sql.DB, id uint64, current, body map[string]any) error {
			key := valueString(current["key"])
			if key == "" {
				key = valueString(body["key"])
			}
			if v, has := body["value"]; has {
				return validateSettingValue(key, v)
			}
			return nil
		},
	},
}

func defaultChannels() []map[string]any {
	return []map[string]any{}
}

func defaultTokens() []map[string]any {
	return []map[string]any{}
}

func valueString(v any) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func settingData(ctx context.Context, conn *sql.DB, key string) (uint64, map[string]any, error) {
	var id uint64
	var raw []byte
	err := conn.QueryRowContext(ctx, "SELECT id, data FROM `system_settings` WHERE name = ? ORDER BY id LIMIT 1", key).Scan(&id, &raw)
	if errors.Is(err, sql.ErrNoRows) {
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

func writeSetting(ctx context.Context, conn *sql.DB, key, category string, value any) error {
	id, data, err := settingData(ctx, conn, key)
	if err != nil {
		return err
	}
	if data == nil {
		data = map[string]any{"key": key, "category": category}
	}
	data["key"] = key
	data["value"] = value
	if _, ok := data["category"]; !ok || valueString(data["category"]) == "" {
		data["category"] = category
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if id == 0 {
		_, err = conn.ExecContext(ctx, "INSERT INTO `system_settings` (name, data) VALUES (?, ?)", key, raw)
		return err
	}
	_, err = conn.ExecContext(ctx, "UPDATE `system_settings` SET name = ?, data = ? WHERE id = ?", key, raw, id)
	return err
}

func readListSetting(ctx context.Context, conn *sql.DB, key string) ([]map[string]any, error) {
	_, data, err := settingData(ctx, conn, key)
	if err != nil {
		return nil, err
	}
	if data == nil {
		return []map[string]any{}, nil
	}
	items, ok := data["value"].([]any)
	if !ok {
		return []map[string]any{}, nil
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out, nil
}

func ensureDefaultSettings(ctx context.Context, conn *sql.DB) error {
	return ensureRegisteredSettings(ctx, conn)
}

func decodeBody(c *app.RequestContext) (map[string]any, error) {
	raw, err := c.Body()
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return map[string]any{}, nil
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil || body == nil {
		return nil, fmt.Errorf("请求体必须是 JSON 对象")
	}
	return body, nil
}

func stringList(v any) []string {
	items, ok := v.([]any)
	if !ok {
		if direct, ok := v.([]string); ok {
			return direct
		}
		return []string{}
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if s := valueString(item); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func licenseInfo(ctx context.Context, conn *sql.DB) (map[string]any, error) {
	edition, expires, nodes, users := "未配置", "-", "-", "-"
	features := []string{}
	_, data, err := settingData(ctx, conn, "license")
	if err != nil {
		return nil, err
	}
	if data != nil {
		if v, ok := data["value"].(map[string]any); ok {
			if s := valueString(v["edition"]); s != "" {
				edition = s
			}
			if s := valueString(v["expires"]); s != "" {
				expires = s
			}
			if s := valueString(v["nodes"]); s != "" {
				nodes = s
			}
			if s := valueString(v["users"]); s != "" {
				users = s
			}
			features = stringList(v["features"])
		}
	} else if envEdition := config.Get("LICENSE_EDITION", ""); envEdition != "" {
		edition = envEdition
		expires = config.Get("LICENSE_EXPIRES", "-")
		nodes = config.Get("LICENSE_NODES", "-")
		users = config.Get("LICENSE_USERS", "-")
		if raw := config.Get("LICENSE_FEATURES", ""); raw != "" {
			for _, item := range strings.Split(raw, ",") {
				if s := strings.TrimSpace(item); s != "" {
					features = append(features, s)
				}
			}
		}
	}
	status := "有效"
	var daysLeft any
	if edition == "未配置" {
		status = "未配置"
	}
	if expires != "" && expires != "-" {
		if t, err := time.Parse("2006-01-02", expires); err == nil {
			days := int(time.Until(t).Hours() / 24)
			daysLeft = days
			if days < 0 {
				status = "已过期"
			}
		}
	}
	return map[string]any{
		"edition":  edition,
		"expires":  expires,
		"daysLeft": daysLeft,
		"status":   status,
		"nodes":    nodes,
		"users":    users,
		"features": features,
	}, nil
}

func parseFeatureList(v any) []string {
	out := make([]string, 0)
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	switch t := v.(type) {
	case string:
		for _, part := range strings.FieldsFunc(t, func(r rune) bool {
			return r == ',' || r == '，' || r == '\n' || r == '\r' || r == ';' || r == '；'
		}) {
			add(part)
		}
	case []any:
		for _, item := range t {
			add(valueString(item))
		}
	case []string:
		for _, item := range t {
			add(item)
		}
	}
	return out
}

func webhookURLValue(ctx context.Context, conn *sql.DB) (string, error) {
	_, data, err := settingData(ctx, conn, "webhookUrl")
	if err != nil {
		return "", err
	}
	if data == nil {
		return "", nil
	}
	return valueString(data["value"]), nil
}

func start(h *server.Hertz, _ *crud.Registry, conn *sql.DB) error {
	if err := ensureDefaultSettings(context.Background(), conn); err != nil {
		return fmt.Errorf("初始化系统设置: %w", err)
	}
	if err := ensureTokenTable(context.Background(), conn); err != nil {
		return fmt.Errorf("初始化 API Token 表: %w", err)
	}
	if err := ensureFeatureTable(context.Background(), conn); err != nil {
		return fmt.Errorf("初始化 Feature Flag 表: %w", err)
	}
	if err := ensureUserNotificationTable(context.Background(), conn); err != nil {
		return fmt.Errorf("初始化用户通知表: %w", err)
	}
	if err := invalidateLegacyAPITokens(context.Background(), conn); err != nil {
		return fmt.Errorf("失效旧版 API Token: %w", err)
	}
	startTokenPurgeLoop(conn)
	cacheClient := cache.New(config.Get("REDIS_ADDR", ""), config.Get("REDIS_PASSWORD", ""), 0)
	invalidateSettings := func(ctx context.Context) {
		cacheClient.Bump(ctx, "kcloudde:crud:system_settings:ver")
	}

	h.GET("/api/system/license", func(ctx context.Context, c *app.RequestContext) {
		info, err := licenseInfo(ctx, conn)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取许可证信息失败")
			logger.Printf("[system] license: %v", err)
			return
		}
		response.OK(c, info)
	})

	h.POST("/api/system/license", func(ctx context.Context, c *app.RequestContext) {
		body, err := decodeBody(c)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		edition := valueString(body["edition"])
		if edition == "" {
			response.Fail(c, http.StatusBadRequest, "授权类型不能为空")
			return
		}
		expires := valueString(body["expires"])
		if expires == "" {
			expires = "-"
		}
		if expires != "-" {
			if _, err := time.Parse("2006-01-02", expires); err != nil {
				response.Fail(c, http.StatusBadRequest, "到期时间格式应为 YYYY-MM-DD")
				return
			}
		}
		nodes := valueString(body["nodes"])
		if nodes == "" {
			nodes = "-"
		}
		users := valueString(body["users"])
		if users == "" {
			users = "-"
		}
		license := map[string]any{
			"edition":  edition,
			"expires":  expires,
			"nodes":    nodes,
			"users":    users,
			"features": parseFeatureList(body["features"]),
		}
		if err := writeSetting(ctx, conn, "license", "license", license); err != nil {
			response.Fail(c, http.StatusInternalServerError, "保存许可证失败")
			logger.Printf("[system] license save: %v", err)
			return
		}
		invalidateSettings(ctx)
		info, err := licenseInfo(ctx, conn)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取许可证信息失败")
			return
		}
		response.OK(c, info)
	})

	h.DELETE("/api/system/license", func(ctx context.Context, c *app.RequestContext) {
		if _, err := conn.ExecContext(ctx, "DELETE FROM `system_settings` WHERE name = ?", "license"); err != nil {
			response.Fail(c, http.StatusInternalServerError, "移除许可证失败")
			logger.Printf("[system] license delete: %v", err)
			return
		}
		invalidateSettings(ctx)
		info, err := licenseInfo(ctx, conn)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取许可证信息失败")
			return
		}
		response.OK(c, info)
	})

	h.GET("/api/system/webhook-config", func(ctx context.Context, c *app.RequestContext) {
		url, err := webhookURLValue(ctx, conn)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取 Webhook 配置失败")
			return
		}
		response.OK(c, map[string]any{"url": url})
	})

	h.POST("/api/system/webhook/test", func(ctx context.Context, c *app.RequestContext) {
		body, err := decodeBody(c)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		target := valueString(body["url"])
		if target == "" {
			target, err = webhookURLValue(ctx, conn)
			if err != nil {
				response.Fail(c, http.StatusInternalServerError, "读取 Webhook 配置失败")
				return
			}
		}
		if target == "" {
			response.Fail(c, http.StatusBadRequest, "请先填写 Webhook 地址")
			return
		}
		if _, err := netguard.ValidateURL(ctx, target); err != nil {
			response.Fail(c, http.StatusBadRequest, "Webhook 地址不被允许: "+err.Error())
			return
		}
		payload, _ := json.Marshal(map[string]any{
			"event":     "webhook.test",
			"message":   "KubeMan Webhook 连接测试",
			"timestamp": crud.Now(),
		})
		client := netguard.SafeHTTPClient(3 * time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(string(payload)))
		if err != nil {
			response.Fail(c, http.StatusBadRequest, "Webhook 地址无效")
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "KubeMan-Webhook/1.0")
		resp, err := client.Do(req)
		if err != nil {
			redacted := redactNotificationTarget("Webhook", target)
			response.Fail(c, http.StatusBadGateway, "Webhook 投递失败（目标 "+redacted+"）")
			logger.Printf("[system] webhook test failed, target=%s", redacted)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 300 {
			response.Fail(c, http.StatusBadGateway, fmt.Sprintf("Webhook 返回状态 %d", resp.StatusCode))
			return
		}
		response.OK(c, map[string]any{"ok": true, "status": resp.StatusCode, "target": redactNotificationTarget("Webhook", target)})
	})

	h.POST("/api/system/notifications/test", func(ctx context.Context, c *app.RequestContext) {
		body, err := decodeBody(c)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		name := valueString(body["name"])
		channelType := valueString(body["type"])
		target := valueString(body["target"])
		if name == "" || channelType == "" || target == "" {
			response.Fail(c, http.StatusBadRequest, "缺少通知渠道名称、类型或目标")
			return
		}
		enabled := true
		if value, ok := body["enabled"].(bool); ok {
			enabled = value
		}
		requestCtx := withNotificationMetadata(
			ctx,
			string(c.GetHeader(middleware.HeaderAuthUser)),
			valueString(body["cluster"]),
			"",
		)
		if status, msg := sendNotificationTest(requestCtx, channelType, name, target); status != 0 {
			if status >= 500 {
				logger.Printf("[system] notify test failed type=%s name=%s: %s", channelType, name, msg)
			}
			if _, recordErr := recordNotificationTestResult(ctx, conn, name, channelType, target, enabled, "失败", msg); recordErr != nil {
				logger.Printf("[system] 保存通知渠道测试失败状态失败: %v", recordErr)
			}
			invalidateSettings(ctx)
			response.Fail(c, status, msg)
			return
		}
		channels, err := recordNotificationTestResult(ctx, conn, name, channelType, target, enabled, "成功", "")
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "保存通知测试结果失败")
			logger.Printf("[system] notify test: %v", err)
			return
		}
		invalidateSettings(ctx)
		response.OK(c, map[string]any{"name": name, "testedAt": crud.Now(), "channels": channels})
	})

	h.GET("/api/system/settings-public", func(ctx context.Context, c *app.RequestContext) {
		keys := []string{"platformName", "ui-brand", "ui-pl", "ui-logo-light", "ui-logo-dark", "ui-banners", "ui-banner-header", "ui-banner-footer", "ui-login-consent", "ui-custom-links", "ui-theme", "ui-offline-preferred"}
		out := map[string]any{}
		for _, key := range keys {
			_, data, err := settingData(ctx, conn, key)
			if err == nil && data != nil {
				out[key] = data["value"]
			}
		}
		response.OK(c, out)
	})
	h.GET("/api/system/settings-registry", func(ctx context.Context, c *app.RequestContext) {
		response.OK(c, map[string]any{"items": settingSpecList(), "total": len(settingSpecList())})
	})
	h.GET("/api/system/features", featuresHandler(conn))
	h.GET("/api/system/features/:name", featureGetHandler(conn))
	h.PUT("/api/system/features/:name", featurePutHandler(conn, invalidateSettings))
	h.GET("/api/system/notifications", notificationListHandler(conn))
	h.POST("/api/system/notifications/:id/markRead", notificationMarkReadHandler(conn))
	h.POST("/api/system/notifications/markAllRead", notificationMarkAllReadHandler(conn))
	h.GET("/api/system/tokens", tokenListHandler(conn))
	h.POST("/api/system/tokens", tokenCreateHandler(conn, invalidateSettings))
	h.PUT("/api/system/tokens/:id", tokenUpdateHandler(conn, invalidateSettings))
	h.DELETE("/api/system/tokens/:id", tokenDeleteHandler(conn, invalidateSettings))
	h.POST("/api/system/tokens/revoke", tokenRevokeHandler(conn, invalidateSettings))
	h.POST("/internal/verify-token", verifyTokenInternalHandler(conn))
	h.GET("/internal/features", featureInternalHandler(conn))
	h.POST("/internal/tokens/revoke-user", revokeUserTokensHandler(conn))
	h.POST("/internal/kubeconfig-tokens/create", createKubeconfigTokenInternalHandler(conn))
	h.POST("/internal/kubeconfig-tokens/revoke", revokeKubeconfigTokenInternalHandler(conn))
	h.POST("/internal/kubeconfig-tokens/revoke-cluster", revokeClusterKubeconfigTokensInternalHandler(conn))
	h.GET("/internal/kubeconfig-tokens", listKubeconfigTokensInternalHandler(conn))
	h.POST("/internal/verify-kubeconfig-token", verifyKubeconfigTokenInternalHandler(conn))
	h.POST("/internal/notify", notifyInternalHandler(conn))
	h.GET("/internal/settings", func(ctx context.Context, c *app.RequestContext) {
		key := strings.TrimSpace(string(c.Query("key")))
		if key == "" {
			response.Fail(c, http.StatusBadRequest, "缺少设置键")
			return
		}
		_, data, err := settingData(ctx, conn, key)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取设置失败")
			return
		}
		if data == nil {
			response.Fail(c, http.StatusNotFound, "设置项不存在")
			return
		}
		response.OK(c, map[string]any{"key": key, "value": data["value"]})
	})
	h.GET("/internal/license", func(ctx context.Context, c *app.RequestContext) {
		info, err := licenseInfo(ctx, conn)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取许可证信息失败")
			return
		}
		response.OK(c, info)
	})
	return nil
}

func main() {
	if err := crud.Serve("system", "127.0.0.1:9011", resources, start); err != nil {
		logger.Fatal(err)
	}
}
