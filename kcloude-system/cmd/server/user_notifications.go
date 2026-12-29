package main

import (
	"context"
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

func ensureUserNotificationTable(ctx context.Context, conn *sql.DB) error {
	ddl := "CREATE TABLE IF NOT EXISTS `system_notifications` (" +
		"id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT," +
		"name VARCHAR(128) NOT NULL DEFAULT ''," +
		"data JSON NOT NULL," +
		"created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP," +
		"updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP," +
		"PRIMARY KEY (id)," +
		"UNIQUE KEY uniq_notification_name (name)" +
		") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci"
	_, err := conn.ExecContext(ctx, ddl)
	return err
}

func normalizeSeverity(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "critical", "error", "严重", "紧急":
		return "critical"
	case "info", "信息":
		return "info"
	default:
		return "warning"
	}
}

func notificationComponent(title, explicit string) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return s
	}
	switch {
	case strings.Contains(title, "证书"):
		return "certificates"
	case strings.Contains(title, "备份"):
		return "backup"
	case strings.Contains(title, "扫描") || strings.Contains(title, "CIS"):
		return "cis"
	case strings.Contains(title, "升级"):
		return "upgrade"
	case strings.Contains(title, "Agent") || strings.Contains(title, "agent"):
		return "agent"
	default:
		return "system"
	}
}

func notificationEventKey(eventID, component, cluster, message string) string {
	raw := strings.TrimSpace(eventID)
	if raw == "" {
		sum := sha1.Sum([]byte(component + "|" + cluster + "|" + message))
		raw = hex.EncodeToString(sum[:8])
	}
	return "ntf-" + raw
}

func createUserNotification(ctx context.Context, conn *sql.DB, title, content, component, severity, eventID, cluster, actor string) (map[string]any, error) {
	title = strings.TrimSpace(title)
	content = strings.TrimSpace(content)
	if title == "" {
		return nil, fmt.Errorf("缺少通知标题")
	}
	component = notificationComponent(title, component)
	severity = normalizeSeverity(severity)
	name := notificationEventKey(eventID, component, cluster, title+"|"+content)
	var existingRaw []byte
	err := conn.QueryRowContext(ctx, "SELECT data FROM `system_notifications` WHERE name = ? LIMIT 1", name).Scan(&existingRaw)
	if err == nil {
		existing := map[string]any{}
		if json.Unmarshal(existingRaw, &existing) == nil {
			if id, _ := existing["id"].(string); id != "" {
				existing["_id"] = 0
			}
			return existing, nil
		}
	}
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	record := map[string]any{
		"id": name, "componentName": component, "severity": severity,
		"type": "notification", "title": title, "message": content,
		"cluster": strings.TrimSpace(cluster), "created": crud.Now(), "unread": true,
		"eventId": strings.TrimSpace(eventID), "actor": strings.TrimSpace(actor),
	}
	raw, _ := json.Marshal(record)
	res, err := conn.ExecContext(ctx, "INSERT INTO `system_notifications` (name, data) VALUES (?, ?)", name, raw)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	record["_id"] = uint64(id)
	return record, nil
}

func notificationVisibleTo(c *app.RequestContext, record map[string]any) bool {
	roles := strings.ToLower(string(c.GetHeader(middleware.HeaderAuthRoles)))
	if strings.Contains(roles, "admin") {
		return true
	}
	clusters := strings.TrimSpace(string(c.GetHeader(middleware.HeaderAuthClusters)))
	if clusters == "" || clusters == "全部" || clusters == "*" || strings.EqualFold(clusters, "all") {
		return true
	}
	cluster := valueString(record["cluster"])
	if cluster == "" {
		return true
	}
	allowed, restricted := middleware.ParsedClusterScope(clusters)
	if !restricted {
		return true
	}
	return allowed[cluster]
}

func listUserNotifications(ctx context.Context, conn *sql.DB, c *app.RequestContext, unreadOnly bool) ([]map[string]any, int, error) {
	rows, err := conn.QueryContext(ctx, "SELECT id, data FROM `system_notifications` ORDER BY id DESC LIMIT 500")
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := make([]map[string]any, 0)
	unread := 0
	for rows.Next() {
		var id uint64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			continue
		}
		record := map[string]any{}
		if json.Unmarshal(raw, &record) != nil {
			continue
		}
		if !notificationVisibleTo(c, record) {
			continue
		}
		record["_id"] = id
		isUnread, _ := record["unread"].(bool)
		if isUnread {
			unread++
		}
		if unreadOnly && !isUnread {
			continue
		}
		items = append(items, record)
	}
	sort.SliceStable(items, func(i, j int) bool {
		return valueString(items[i]["created"]) > valueString(items[j]["created"])
	})
	return items, unread, rows.Err()
}

func notificationListHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		unreadOnly := strings.EqualFold(strings.TrimSpace(string(c.Query("unread"))), "true") || strings.TrimSpace(string(c.Query("unread"))) == "1"
		items, unread, err := listUserNotifications(ctx, conn, c, unreadOnly)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取用户通知失败")
			return
		}
		response.OK(c, map[string]any{"items": items, "total": len(items), "unread": unread})
	}
}

func notificationMarkReadHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		id := strings.TrimSpace(string(c.Param("id")))
		if id == "" {
			response.Fail(c, http.StatusBadRequest, "缺少通知 ID")
			return
		}
		var raw []byte
		var numeric uint64
		err := conn.QueryRowContext(ctx, "SELECT id, data FROM `system_notifications` WHERE name = ? OR id = ? LIMIT 1", id, numeric).Scan(&numeric, &raw)
		if err != nil && err == sql.ErrNoRows {
			if parsed, parseErr := strconv.ParseUint(id, 10, 64); parseErr == nil {
				err = conn.QueryRowContext(ctx, "SELECT id, data FROM `system_notifications` WHERE id = ? LIMIT 1", parsed).Scan(&numeric, &raw)
			}
		}
		if err == sql.ErrNoRows {
			response.Fail(c, http.StatusNotFound, "通知不存在")
			return
		}
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取通知失败")
			return
		}
		record := map[string]any{}
		if err := json.Unmarshal(raw, &record); err != nil {
			response.Fail(c, http.StatusInternalServerError, "通知数据异常")
			return
		}
		record["unread"] = false
		record["readAt"] = crud.Now()
		updated, _ := json.Marshal(record)
		if _, err := conn.ExecContext(ctx, "UPDATE `system_notifications` SET data = ? WHERE id = ?", updated, numeric); err != nil {
			response.Fail(c, http.StatusInternalServerError, "标记通知失败")
			return
		}
		record["_id"] = numeric
		response.OK(c, record)
	}
}

func notificationMarkAllReadHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		rows, err := conn.QueryContext(ctx, "SELECT id, data FROM `system_notifications`")
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取通知失败")
			return
		}
		type row struct {
			id   uint64
			data map[string]any
		}
		pending := make([]row, 0)
		for rows.Next() {
			var id uint64
			var raw []byte
			if err := rows.Scan(&id, &raw); err != nil {
				continue
			}
			record := map[string]any{}
			if json.Unmarshal(raw, &record) != nil || !notificationVisibleTo(c, record) {
				continue
			}
			if unread, _ := record["unread"].(bool); unread {
				record["unread"] = false
				record["readAt"] = crud.Now()
				pending = append(pending, row{id: id, data: record})
			}
		}
		_ = rows.Close()
		for _, item := range pending {
			raw, _ := json.Marshal(item.data)
			if _, err := conn.ExecContext(ctx, "UPDATE `system_notifications` SET data = ? WHERE id = ?", raw, item.id); err != nil {
				logger.Printf("[system] 标记全部通知已读失败: %v", err)
			}
		}
		response.OK(c, map[string]any{"updated": len(pending)})
	}
}
