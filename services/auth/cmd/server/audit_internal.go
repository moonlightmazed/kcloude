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

	"kcloude/kcloude-auth/internal/rpc"
	"kcloude/kcloude-common/auditlog"
	"kcloude/kcloude-common/cache"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/logger"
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
		if rpc.AuditLevel(ctx) == 0 {
			response.OK(c, map[string]any{"skipped": true})
			return
		}
		now := time.Now()
		name := fmt.Sprintf("audit-%d", now.UnixNano())
		entry["id"] = name
		entry["time"] = now.Format("2006-01-02 15:04:05")
		if _, ok := entry["timestamp"]; !ok {
			entry["timestamp"] = now.Format(time.RFC3339Nano)
		}
		if actor := strings.TrimSpace(fmt.Sprint(entry["actor"])); actor != "" && actor != "<nil>" {
			entry["user"] = actor
			if _, ok := entry["requestUser"]; !ok {
				entry["requestUser"] = actor
			}
		}
		if _, ok := entry["sourceIP"]; !ok {
			if ip := strings.TrimSpace(fmt.Sprint(entry["ip"])); ip != "" && ip != "<nil>" {
				entry["sourceIP"] = ip
			}
		}
		entry = auditlog.SanitizeEntry(entry)
		raw, _ = json.Marshal(entry)
		if _, err := conn.ExecContext(ctx, "INSERT INTO `security_audit_logs` (name, data) VALUES (?, ?)", name, raw); err != nil {
			response.Fail(c, http.StatusInternalServerError, "写入审计日志失败")
			return
		}
		cache.New(config.Get("REDIS_ADDR", ""), config.Get("REDIS_PASSWORD", ""), 0).Bump(ctx, "kcloudde:crud:security_audit_logs:ver")
		if auditES != nil {
			es := auditES
			doc := entry
			go func() {
				indexCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				if err := es.IndexDoc(indexCtx, name, doc); err != nil {
					logger.Printf("[security] 审计日志写入 ES 失败: %v", err)
				}
			}()
		}
		rpc.WriteAuditFile(entry)
		rpc.ForwardAuditEntry(entry)
		if auditKafkaProducer != nil {
			actor := strings.TrimSpace(fmt.Sprint(entry["actor"]))
			if actor == "<nil>" {
				actor = ""
			}
			auditKafkaProducer.Publish(actor, map[string]any{
				"type":      "audit",
				"actor":     actor,
				"action":    entry["action"],
				"resource":  entry["resource"],
				"detail":    entry["detail"],
				"ip":        entry["ip"],
				"cluster":   entry["cluster"],
				"result":    entry["result"],
				"timestamp": now.UnixMilli(),
			})
		}
		response.OK(c, map[string]any{"id": name})
	}
}
