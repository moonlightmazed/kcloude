package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/cache"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/response"
)

func auditHTTPHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		raw, err := c.Body()
		if err != nil {
			response.Fail(c, http.StatusBadRequest, "读取审计事件失败")
			return
		}
		entry := map[string]any{}
		if err := json.Unmarshal(raw, &entry); err != nil {
			response.Fail(c, http.StatusBadRequest, "审计事件格式错误")
			return
		}
		now := time.Now()
		name := fmt.Sprintf("audit-%d", now.UnixNano())
		entry["id"] = name
		entry["time"] = now.Format("2006-01-02 15:04:05")
		if strings.TrimSpace(fmt.Sprint(entry["actor"])) != "" {
			entry["user"] = entry["actor"]
		}
		raw, _ = json.Marshal(entry)
		if _, err := conn.ExecContext(ctx, "INSERT INTO `security_audit_logs` (name, data) VALUES (?, ?)", name, raw); err != nil {
			response.Fail(c, http.StatusInternalServerError, "写入审计日志失败")
			return
		}
		cache.New(config.Get("REDIS_ADDR", ""), config.Get("REDIS_PASSWORD", ""), 0).Bump(ctx, "kcloudde:crud:security_audit_logs:ver")
		response.OK(c, map[string]any{"id": name})
	}
}
