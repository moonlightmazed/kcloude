package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

var errEventNamespaceOutOfScope = errors.New("请求的 namespace 不在当前 Project 范围内")

type eventAssociationStore interface {
	ListRecentAlerts(ctx context.Context, cluster, start, end string) ([]map[string]any, error)
	ListRecentLogs(ctx context.Context, cluster, start, end string) ([]map[string]any, error)
}

func registerEventsCenterRoutes(h *server.Hertz) {
	h.GET("/api/observability/events", eventsCenterHandler)
}

func eventsCenterHandler(ctx context.Context, c *app.RequestContext) {
	cluster := strings.TrimSpace(string(c.Query("cluster")))
	if cluster == "" {
		response.Fail(c, http.StatusBadRequest, "缺少 cluster 参数")
		return
	}
	page, _ := strconv.Atoi(string(c.Query("page")))
	if page < 1 {
		page = 1
	}
	pageSize, _ := strconv.Atoi(string(c.Query("pageSize")))
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 200 {
		pageSize = 200
	}
	namespace := strings.TrimSpace(string(c.Query("namespace")))
	allowed, restricted := middleware.NamespaceScopeFromRequest(c)
	if _, _, err := eventNamespacePlan(namespace, allowed, restricted); err != nil {
		response.Fail(c, http.StatusForbidden, err.Error())
		return
	}
	filters := map[string]string{
		"namespace":    namespace,
		"resourceKind": strings.TrimSpace(string(c.Query("kind"))),
		"resourceName": strings.TrimSpace(string(c.Query("name"))),
		"keyword":      strings.TrimSpace(string(c.Query("keyword"))),
		"type":         strings.TrimSpace(string(c.Query("type"))),
		"start":        strings.TrimSpace(string(c.Query("start"))),
		"end":          strings.TrimSpace(string(c.Query("end"))),
	}
	requestCtx := observabilityRequestContext(ctx, c)
	clients, err := kubeclient.ClientsForClusterFromContext(requestCtx, cluster)
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	rows, total, err := listKubernetesEvents(
		requestCtx, obsDB, clients, cluster, filters, allowed, restricted, page, pageSize,
	)
	if err != nil {
		if errors.Is(err, errEventNamespaceOutOfScope) {
			response.Fail(c, http.StatusForbidden, err.Error())
			return
		}
		failObservabilityRequest(c, err)
		return
	}
	response.List(c, rows, total, page, pageSize)
}

func eventRowFromKube(event corev1.Event, cluster string) map[string]any {
	first, last := kubeEventTimes(event)
	source := strings.TrimSpace(event.Source.Component)
	if source == "" {
		source = strings.TrimSpace(event.ReportingController)
	}
	if source == "" {
		source = strings.TrimSpace(event.Source.Host)
	}
	id := event.Name
	if event.Namespace != "" {
		id = event.Namespace + "/" + event.Name
	}
	count := event.Count
	if count <= 0 {
		count = 1
	}
	object := map[string]any{
		"apiVersion":      event.InvolvedObject.APIVersion,
		"kind":            event.InvolvedObject.Kind,
		"name":            event.InvolvedObject.Name,
		"namespace":       event.InvolvedObject.Namespace,
		"uid":             string(event.InvolvedObject.UID),
		"resourceVersion": event.InvolvedObject.ResourceVersion,
		"fieldPath":       event.InvolvedObject.FieldPath,
	}
	return map[string]any{
		"id":            id,
		"type":          event.Type,
		"reason":        event.Reason,
		"message":       event.Message,
		"cluster":       cluster,
		"namespace":     event.Namespace,
		"resourceKind":  event.InvolvedObject.Kind,
		"resourceName":  event.InvolvedObject.Name,
		"resourceUid":   string(event.InvolvedObject.UID),
		"object":        object,
		"count":         count,
		"firstTime":     formatKubeEventTime(first),
		"lastTime":      formatKubeEventTime(last),
		"source":        source,
		"relatedAlerts": []map[string]any{},
		"relatedLogs": map[string]any{
			"count":   0,
			"samples": []map[string]any{},
		},
	}
}

func kubeEventTimes(event corev1.Event) (time.Time, time.Time) {
	first := event.FirstTimestamp.Time
	if first.IsZero() {
		first = event.EventTime.Time
	}
	last := event.LastTimestamp.Time
	if last.IsZero() {
		last = event.EventTime.Time
	}
	if last.IsZero() {
		last = event.CreationTimestamp.Time
	}
	if first.IsZero() {
		first = last
	}
	return first, last
}

func formatKubeEventTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.Local().Format("2006-01-02 15:04:05")
}

func eventNamespacePlan(requested string, allowed map[string]bool, restricted bool) ([]string, bool, error) {
	requested = strings.TrimSpace(requested)
	if !restricted {
		if requested == "" {
			return nil, true, nil
		}
		return []string{requested}, false, nil
	}
	if requested != "" {
		if !allowed[requested] {
			return nil, false, errEventNamespaceOutOfScope
		}
		return []string{requested}, false, nil
	}
	namespaces := make([]string, 0, len(allowed))
	for namespace := range allowed {
		namespaces = append(namespaces, namespace)
	}
	sort.Strings(namespaces)
	return namespaces, false, nil
}

func listKubernetesEvents(ctx context.Context, conn *sql.DB, clients *kubeclient.Clients, cluster string, filters map[string]string, allowedNamespaces map[string]bool, restricted bool, page, pageSize int) ([]map[string]any, int64, error) {
	if clients == nil || clients.Kube == nil {
		return nil, 0, fmt.Errorf("Kubernetes 客户端不可用")
	}
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 200 {
		pageSize = 200
	}
	namespaces, allNamespaces, err := eventNamespacePlan(filters["namespace"], allowedNamespaces, restricted)
	if err != nil {
		return nil, 0, err
	}
	events := make([]corev1.Event, 0)
	if allNamespaces {
		list, listErr := clients.Kube.CoreV1().Events(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
		if listErr != nil {
			return nil, 0, listErr
		}
		events = append(events, list.Items...)
	} else {
		for _, namespace := range namespaces {
			list, listErr := clients.Kube.CoreV1().Events(namespace).List(ctx, metav1.ListOptions{})
			if listErr != nil {
				return nil, 0, listErr
			}
			events = append(events, list.Items...)
		}
	}
	rows := make([]map[string]any, 0, len(events))
	for _, event := range events {
		row := eventRowFromKube(event, cluster)
		if eventRowMatchesFilters(row, filters) {
			rows = append(rows, row)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		left := eventRowSortTime(rows[i])
		right := eventRowSortTime(rows[j])
		if left == right {
			return textOr(rows[i]["id"], "") < textOr(rows[j]["id"], "")
		}
		return left > right
	})
	total := int64(len(rows))
	start := (page - 1) * pageSize
	if start >= len(rows) {
		return []map[string]any{}, total, nil
	}
	end := start + pageSize
	if end > len(rows) {
		end = len(rows)
	}
	paged := rows[start:end]
	if conn != nil && len(paged) > 0 {
		if err := attachEventAssociations(ctx, conn, cluster, paged); err != nil {
			logger.Printf("[observability] 关联 Kubernetes Event 告警/日志失败: %v", err)
		}
	}
	return paged, total, nil
}

func eventRowMatchesFilters(row map[string]any, filters map[string]string) bool {
	if kind := strings.TrimSpace(filters["resourceKind"]); kind != "" && !strings.EqualFold(textOr(row["resourceKind"], ""), kind) {
		return false
	}
	if name := strings.TrimSpace(filters["resourceName"]); name != "" && !strings.EqualFold(textOr(row["resourceName"], ""), name) {
		return false
	}
	if eventType := strings.TrimSpace(filters["type"]); eventType != "" && !strings.EqualFold(textOr(row["type"], ""), eventType) {
		return false
	}
	if namespace := strings.TrimSpace(filters["namespace"]); namespace != "" && textOr(row["namespace"], "") != namespace {
		return false
	}
	rowTime := eventRowSortTime(row)
	if start := strings.TrimSpace(filters["start"]); start != "" && rowTime < start {
		return false
	}
	if end := strings.TrimSpace(filters["end"]); end != "" && rowTime > end {
		return false
	}
	if keyword := strings.ToLower(strings.TrimSpace(filters["keyword"])); keyword != "" {
		haystack := strings.ToLower(strings.Join([]string{
			textOr(row["type"], ""), textOr(row["reason"], ""), textOr(row["message"], ""),
			textOr(row["namespace"], ""), textOr(row["resourceKind"], ""), textOr(row["resourceName"], ""),
			textOr(row["source"], ""),
		}, " "))
		if !strings.Contains(haystack, keyword) {
			return false
		}
	}
	return true
}

func eventRowSortTime(row map[string]any) string {
	if last := textOr(row["lastTime"], ""); last != "" {
		return last
	}
	return textOr(row["firstTime"], "")
}

func attachEventAssociations(ctx context.Context, conn *sql.DB, cluster string, rows []map[string]any) error {
	if conn == nil || len(rows) == 0 {
		return nil
	}
	return attachEventAssociationsWithStore(ctx, &sqlEventAssociationStore{conn: conn}, cluster, rows)
}

func attachEventAssociationsWithStore(ctx context.Context, store eventAssociationStore, cluster string, rows []map[string]any) error {
	if len(rows) == 0 {
		return nil
	}
	minTime := time.Time{}
	maxTime := time.Time{}
	for _, row := range rows {
		row["relatedAlerts"] = []map[string]any{}
		row["relatedLogs"] = map[string]any{"count": 0, "samples": []map[string]any{}}
		eventTime, ok := parseAlertEventTime(eventRowSortTime(row))
		if !ok {
			continue
		}
		if minTime.IsZero() || eventTime.Before(minTime) {
			minTime = eventTime
		}
		if maxTime.IsZero() || eventTime.After(maxTime) {
			maxTime = eventTime
		}
	}
	if minTime.IsZero() {
		return nil
	}
	queryStart := minTime.Add(-15 * time.Minute).Format("2006-01-02 15:04:05")
	queryEnd := maxTime.Add(5 * time.Minute).Format("2006-01-02 15:04:05")
	alerts, err := store.ListRecentAlerts(ctx, cluster, queryStart, queryEnd)
	if err != nil {
		return err
	}
	logs, err := store.ListRecentLogs(ctx, cluster, queryStart, queryEnd)
	if err != nil {
		return err
	}
	for _, row := range rows {
		eventTime, ok := parseAlertEventTime(eventRowSortTime(row))
		if !ok {
			continue
		}
		windowStart := eventTime.Add(-15 * time.Minute)
		windowEnd := eventTime.Add(5 * time.Minute)
		namespace := textOr(row["namespace"], "")
		objectName := textOr(row["resourceName"], "")
		objectKind := textOr(row["resourceKind"], "")
		relatedAlerts := make([]map[string]any, 0, 5)
		for _, alert := range alerts {
			if !timeWithinWindow(textOr(alert["time"], ""), windowStart, windowEnd) {
				continue
			}
			if namespace != "" && textOr(alert["namespace"], "") != namespace {
				continue
			}
			if !eventObjectMatchesAlert(objectName, objectKind, alert) {
				continue
			}
			relatedAlerts = append(relatedAlerts, map[string]any{
				"id": alert["id"], "rule": alert["rule"], "status": alert["status"],
				"severity": alert["severity"], "time": alert["time"], "target": alert["target"],
			})
			if len(relatedAlerts) >= 5 {
				break
			}
		}
		row["relatedAlerts"] = relatedAlerts
		relatedLogCount := 0
		samples := make([]map[string]any, 0, 3)
		for _, logEntry := range logs {
			if !timeWithinWindow(textOr(logEntry["time"], ""), windowStart, windowEnd) {
				continue
			}
			if namespace != "" && textOr(logEntry["namespace"], "") != namespace {
				continue
			}
			if !eventObjectMatchesLog(objectName, objectKind, logEntry) {
				continue
			}
			relatedLogCount++
			if len(samples) < 3 {
				samples = append(samples, map[string]any{
					"id": logEntry["id"], "time": logEntry["time"], "pod": logEntry["pod"],
					"level": logEntry["level"], "msg": logEntry["msg"],
				})
			}
		}
		row["relatedLogs"] = map[string]any{"count": relatedLogCount, "samples": samples}
	}
	return nil
}

func timeWithinWindow(raw string, start, end time.Time) bool {
	parsed, ok := parseAlertEventTime(raw)
	if !ok {
		return false
	}
	return !parsed.Before(start) && !parsed.After(end)
}

func eventObjectMatchesAlert(objectName, objectKind string, alert map[string]any) bool {
	if objectName == "" {
		return false
	}
	if strings.EqualFold(objectKind, "Namespace") && textOr(alert["namespace"], "") == objectName {
		return true
	}
	for _, key := range []string{"pod", "target", "instance"} {
		candidate := textOr(alert[key], "")
		if candidate == objectName {
			return true
		}
	}
	rule := textOr(alert["rule"], "")
	return strings.Contains(rule, objectName)
}

func eventObjectMatchesLog(objectName, objectKind string, logEntry map[string]any) bool {
	if objectName == "" {
		return false
	}
	if strings.EqualFold(objectKind, "Pod") {
		return textOr(logEntry["pod"], "") == objectName
	}
	return textOr(logEntry["pod"], "") == objectName || strings.Contains(textOr(logEntry["msg"], ""), objectName)
}

type sqlEventAssociationStore struct {
	conn *sql.DB
}

func (s *sqlEventAssociationStore) ListRecentAlerts(ctx context.Context, cluster, start, end string) ([]map[string]any, error) {
	return queryEventAssociationRows(ctx, s.conn,
		"SELECT data FROM `observability_alert_events` "+
			"WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ? "+
			"AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.time')) >= ? "+
			"AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.time')) <= ? "+
			"ORDER BY JSON_UNQUOTE(JSON_EXTRACT(data, '$.time')) DESC, id DESC LIMIT 500",
		cluster, start, end,
	)
}

func (s *sqlEventAssociationStore) ListRecentLogs(ctx context.Context, cluster, start, end string) ([]map[string]any, error) {
	return queryEventAssociationRows(ctx, s.conn,
		"SELECT data FROM `observability_logs` "+
			"WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ? "+
			"AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.time')) >= ? "+
			"AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.time')) <= ? "+
			"ORDER BY JSON_UNQUOTE(JSON_EXTRACT(data, '$.time')) DESC, id DESC LIMIT 500",
		cluster, start, end,
	)
}

func queryEventAssociationRows(ctx context.Context, conn *sql.DB, query string, args ...any) ([]map[string]any, error) {
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		entry := map[string]any{}
		if err := json.Unmarshal(raw, &entry); err != nil {
			continue
		}
		out = append(out, entry)
	}
	return out, rows.Err()
}
