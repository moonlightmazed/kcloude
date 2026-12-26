package main

import (
	"context"
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"kcloude/kcloude-common/cache"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

const (
	alertmanagerPort              = "9093"
	alertmanagerDefaultPoll       = 30 * time.Second
	alertmanagerSilenceMinimum    = time.Minute
	alertmanagerSilenceMaximum    = 7 * 24 * time.Hour
	alertmanagerDefaultSilenceTTL = time.Hour
)

var (
	alertmanagerIDPattern = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
)

type alertmanagerAlert struct {
	Labels       map[string]string       `json:"labels"`
	Annotations  map[string]string       `json:"annotations"`
	StartsAt     time.Time               `json:"startsAt"`
	EndsAt       time.Time               `json:"endsAt"`
	UpdatedAt    time.Time               `json:"updatedAt"`
	Fingerprint  string                  `json:"fingerprint"`
	Status       alertmanagerAlertStatus `json:"status"`
	Receivers    []alertmanagerReceiver  `json:"receivers"`
	GeneratorURL string                  `json:"generatorURL"`
}

type alertmanagerAlertStatus struct {
	State       string   `json:"state"`
	SilencedBy  []string `json:"silencedBy"`
	InhibitedBy []string `json:"inhibitedBy"`
}

type alertmanagerReceiver struct {
	Name string `json:"name"`
}

type alertEventRecord struct {
	ID   uint64
	Data map[string]any
}

type alertEventStore interface {
	ListByCluster(ctx context.Context, cluster string) ([]alertEventRecord, error)
	Insert(ctx context.Context, name string, data map[string]any) error
	Update(ctx context.Context, id uint64, data map[string]any) error
}

type alertNotification struct {
	Event map[string]any
	Title string
}

func registerAlertmanagerRoutes(h *server.Hertz) {
	h.GET("/api/observability/alertmanager/alerts", alertmanagerAlertsHandler)
	h.GET("/api/observability/alertmanager/silences", alertmanagerListSilencesHandler)
	h.POST("/api/observability/alertmanager/silences", alertmanagerCreateSilenceHandler)
	h.DELETE("/api/observability/alertmanager/silences/:id", alertmanagerDeleteSilenceHandler)
	h.POST("/api/observability/alertmanager/sync", alertmanagerSyncHandler)
}

func alertmanagerRequest(ctx context.Context, clients *kubeclient.Clients, method, path string, body []byte) ([]byte, error) {
	if clients == nil || clients.Kube == nil {
		return nil, fmt.Errorf("Kubernetes 客户端不可用")
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	resourceName := "http:" + monitoringAlertmanagerService + ":" + alertmanagerPort
	request := clients.Kube.CoreV1().RESTClient().Verb(strings.ToUpper(strings.TrimSpace(method))).
		Namespace(monitoringNamespace).
		Resource("services").
		Name(resourceName).
		SubResource("proxy").
		Suffix(strings.TrimPrefix(path, "/"))
	if len(body) > 0 {
		request.SetHeader("Content-Type", "application/json").Body(body)
	}
	raw, err := request.DoRaw(ctx)
	if err != nil {
		if apierrors.IsForbidden(err) || apierrors.IsNotFound(err) || apierrors.IsUnauthorized(err) {
			return nil, err
		}
		return nil, fmt.Errorf("调用 Alertmanager 失败: %w", err)
	}
	return raw, nil
}

func parseAlertmanagerAlerts(raw []byte) ([]alertmanagerAlert, error) {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return []alertmanagerAlert{}, nil
	}
	alerts := []alertmanagerAlert{}
	if err := json.Unmarshal(raw, &alerts); err != nil {
		return nil, fmt.Errorf("解析 Alertmanager 告警失败: %w", err)
	}
	return alerts, nil
}

func alertmanagerAlertToEvent(alert alertmanagerAlert, polledCluster string) map[string]any {
	labels := cloneStringMap(alert.Labels)
	annotations := cloneStringMap(alert.Annotations)
	rule := strings.TrimSpace(labels["alertname"])
	if rule == "" {
		rule = "AlertmanagerAlert"
	}
	namespace := strings.TrimSpace(labels["namespace"])
	pod := strings.TrimSpace(labels["pod"])
	if pod == "" {
		pod = strings.TrimSpace(labels["pod_name"])
	}
	instance := strings.TrimSpace(labels["instance"])
	cluster := strings.TrimSpace(polledCluster)
	if cluster == "" {
		cluster = strings.TrimSpace(labels["cluster"])
	}
	target := pod
	if target == "" {
		target = instance
	}
	if target == "" {
		target = namespace
	}
	if target == "" {
		target = cluster
	}
	if target == "" {
		target = "-"
	}
	silenced := len(alert.Status.SilencedBy) > 0
	inhibited := len(alert.Status.InhibitedBy) > 0
	status := "Firing"
	if silenced {
		status = "Silenced"
	} else if inhibited {
		status = "Inhibited"
	}
	fingerprint := strings.TrimSpace(alert.Fingerprint)
	if fingerprint == "" {
		fingerprint = fallbackAlertFingerprint(labels, alert.StartsAt)
	}
	at := alert.StartsAt
	if at.IsZero() {
		at = time.Now()
	}
	eventTime := at.Format("2006-01-02 15:04:05")
	value := strings.TrimSpace(annotations["value"])
	if value == "" {
		value = strings.TrimSpace(labels["value"])
	}
	if value == "" {
		value = "1"
	}
	receivers := make([]string, 0, len(alert.Receivers))
	for _, receiver := range alert.Receivers {
		if name := strings.TrimSpace(receiver.Name); name != "" {
			receivers = append(receivers, name)
		}
	}
	event := map[string]any{
		"id":                fmt.Sprintf("am-%s-%d", fingerprint, at.Unix()),
		"rule":              rule,
		"target":            target,
		"cluster":           cluster,
		"namespace":         namespace,
		"pod":               pod,
		"instance":          instance,
		"time":              eventTime,
		"severity":          textOr(labels["severity"], "警告"),
		"value":             value,
		"status":            status,
		"source":            "alertmanager",
		"fingerprint":       fingerprint,
		"startsAt":          alert.StartsAt.Format(time.RFC3339Nano),
		"endsAt":            alert.EndsAt.Format(time.RFC3339Nano),
		"updatedAt":         alert.UpdatedAt.Format(time.RFC3339Nano),
		"alertmanagerState": alert.Status.State,
		"silenced":          silenced,
		"silencedBy":        append([]string{}, alert.Status.SilencedBy...),
		"inhibitedBy":       append([]string{}, alert.Status.InhibitedBy...),
		"receivers":         receivers,
		"labels":            labels,
		"annotations":       annotations,
		"firing":            true,
		"ack":               false,
		"generatorURL":      alert.GeneratorURL,
	}
	if channel := strings.TrimSpace(annotations["channel"]); channel != "" {
		event["channel"] = channel
	}
	return event
}

func cloneStringMap(source map[string]string) map[string]string {
	out := make(map[string]string, len(source))
	for key, value := range source {
		out[key] = value
	}
	return out
}

func cloneAnyMap(source map[string]any) map[string]any {
	if source == nil {
		return nil
	}
	out := make(map[string]any, len(source))
	for key, value := range source {
		out[key] = value
	}
	return out
}

func fallbackAlertFingerprint(labels map[string]string, startsAt time.Time) string {
	keys := make([]string, 0, len(labels))
	for key := range labels {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	builder := strings.Builder{}
	builder.WriteString(startsAt.UTC().Format(time.RFC3339Nano))
	for _, key := range keys {
		builder.WriteString("|")
		builder.WriteString(key)
		builder.WriteString("=")
		builder.WriteString(labels[key])
	}
	sum := sha1.Sum([]byte(builder.String()))
	return hex.EncodeToString(sum[:])[:16]
}

func syncAlertmanagerEvents(ctx context.Context, conn *sql.DB, cacheClient *cache.Client, cluster string, alerts []alertmanagerAlert, notify func(event map[string]any, title string) error) (created, updated, resolved int, err error) {
	if conn == nil {
		return 0, 0, 0, fmt.Errorf("数据库不可用")
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, 0, err
	}
	store := &sqlAlertEventStore{q: tx, cache: cacheClient}
	notifications := make([]alertNotification, 0)
	created, updated, resolved, err = syncAlertmanagerEventsWithStore(
		ctx, store, cluster, alerts, time.Now(), alertmanagerResolveGrace(),
		func(event map[string]any, title string) error {
			notifications = append(notifications, alertNotification{Event: cloneAnyMap(event), Title: title})
			return nil
		},
	)
	if err != nil {
		_ = tx.Rollback()
		return 0, 0, 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, 0, err
	}
	if notify != nil {
		for _, item := range notifications {
			if notifyErr := notify(item.Event, item.Title); notifyErr != nil {
				logger.Printf("[observability] Alertmanager 通知发送失败: %v", notifyErr)
			}
		}
	}
	return created, updated, resolved, nil
}

func syncAlertmanagerEventsWithStore(ctx context.Context, store alertEventStore, cluster string, alerts []alertmanagerAlert, now time.Time, grace time.Duration, notify func(event map[string]any, title string) error) (created, updated, resolved int, err error) {
	existingRows, err := store.ListByCluster(ctx, cluster)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("读取 Alertmanager 事件失败: %w", err)
	}
	existingByID := make(map[string]alertEventRecord, len(existingRows))
	for _, row := range existingRows {
		id := textOr(row.Data["id"], "")
		if id != "" {
			existingByID[id] = row
		}
	}
	activeIDs := make(map[string]bool, len(alerts))
	nowText := now.Format("2006-01-02 15:04:05")
	for _, alert := range alerts {
		event := alertmanagerAlertToEvent(alert, cluster)
		id := textOr(event["id"], "")
		activeIDs[id] = true
		event["lastSeenAt"] = now.UTC().Format(time.RFC3339Nano)
		if previous, exists := existingByID[id]; exists {
			for _, key := range []string{"ack", "ackAt", "ackedBy"} {
				if value, ok := previous.Data[key]; ok {
					event[key] = value
				}
			}
			previousStatus := textOr(previous.Data["status"], "")
			previousSilenced := observabilityBool(previous.Data["silenced"])
			previousFiring := observabilityBool(previous.Data["firing"])
			statusChanged := previousStatus != textOr(event["status"], "") ||
				previousSilenced != observabilityBool(event["silenced"]) ||
				previousFiring != observabilityBool(event["firing"])
			if statusChanged {
				updated++
			}
			if err := store.Update(ctx, previous.ID, event); err != nil {
				return created, updated, resolved, fmt.Errorf("更新 Alertmanager 事件失败: %w", err)
			}
			if alertmanagerShouldNotifyFiring(previous.Data, event) && notify != nil {
				if err := notify(event, "告警触发"); err != nil {
					return created, updated, resolved, err
				}
			}
			continue
		}
		if err := store.Insert(ctx, id, event); err != nil {
			return created, updated, resolved, fmt.Errorf("写入 Alertmanager 事件失败: %w", err)
		}
		created++
		if alertmanagerShouldNotifyFiring(nil, event) && notify != nil {
			if err := notify(event, "告警触发"); err != nil {
				return created, updated, resolved, err
			}
		}
	}
	for _, row := range existingRows {
		id := textOr(row.Data["id"], "")
		if activeIDs[id] {
			continue
		}
		if !strings.EqualFold(textOr(row.Data["source"], ""), "alertmanager") {
			continue
		}
		if strings.EqualFold(textOr(row.Data["status"], ""), "Resolved") {
			continue
		}
		lastSeen, ok := parseAlertEventTime(textOr(row.Data["lastSeenAt"], ""))
		if !ok {
			continue
		}
		if now.Sub(lastSeen) <= grace {
			continue
		}
		data := cloneAnyMap(row.Data)
		data["status"] = "Resolved"
		data["firing"] = false
		data["resolvedAt"] = nowText
		if err := store.Update(ctx, row.ID, data); err != nil {
			return created, updated, resolved, fmt.Errorf("恢复 Alertmanager 事件失败: %w", err)
		}
		resolved++
		if notify != nil {
			if err := notify(data, "告警恢复"); err != nil {
				return created, updated, resolved, err
			}
		}
	}
	return created, updated, resolved, nil
}

func alertmanagerShouldNotifyFiring(previous, current map[string]any) bool {
	if observabilityBool(current["silenced"]) || textOr(current["status"], "") != "Firing" {
		return false
	}
	if previous == nil {
		return true
	}
	if textOr(previous["status"], "") == "Resolved" || !observabilityBool(previous["firing"]) {
		return true
	}
	return observabilityBool(previous["silenced"])
}

func observabilityBool(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		parsed, _ := strconv.ParseBool(strings.TrimSpace(typed))
		return parsed
	default:
		return false
	}
}

func parseAlertEventTime(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			return parsed, true
		}
	}
	if parsed, err := time.ParseInLocation("2006-01-02 15:04:05", raw, time.Local); err == nil {
		return parsed, true
	}
	return time.Time{}, false
}

func alertmanagerResolveGrace() time.Duration {
	interval := alertmanagerPollInterval()
	return 2*interval + 30*time.Second
}

func alertmanagerPollInterval() time.Duration {
	raw := strings.TrimSpace(config.Get("ALERTMANAGER_POLL_INTERVAL", alertmanagerDefaultPoll.String()))
	if raw == "0" {
		return 0
	}
	interval, err := time.ParseDuration(raw)
	if err != nil || interval < time.Second {
		return alertmanagerDefaultPoll
	}
	return interval
}

type alertEventQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

type sqlAlertEventStore struct {
	q     alertEventQuerier
	cache *cache.Client
}

func (s *sqlAlertEventStore) ListByCluster(ctx context.Context, cluster string) ([]alertEventRecord, error) {
	rows, err := s.q.QueryContext(ctx,
		"SELECT id, data FROM `observability_alert_events` "+
			"WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ? "+
			"AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.source')) = 'alertmanager' ORDER BY id",
		cluster,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]alertEventRecord, 0)
	for rows.Next() {
		var id uint64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		data := map[string]any{}
		if err := json.Unmarshal(raw, &data); err != nil {
			continue
		}
		out = append(out, alertEventRecord{ID: id, Data: data})
	}
	return out, rows.Err()
}

func (s *sqlAlertEventStore) Insert(ctx context.Context, name string, data map[string]any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if _, err := s.q.ExecContext(ctx, "INSERT INTO `observability_alert_events` (name, data) VALUES (?, ?)", name, raw); err != nil {
		return err
	}
	if s.cache != nil {
		s.cache.Bump(ctx, "kcloudde:crud:observability_alert_events:ver")
	}
	return nil
}

func (s *sqlAlertEventStore) Update(ctx context.Context, id uint64, data map[string]any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	name := textOr(data["id"], textOr(data["name"], ""))
	if _, err := s.q.ExecContext(ctx, "UPDATE `observability_alert_events` SET name = ?, data = ? WHERE id = ?", name, raw, id); err != nil {
		return err
	}
	if s.cache != nil {
		s.cache.Bump(ctx, "kcloudde:crud:observability_alert_events:ver")
	}
	return nil
}

func buildAlertmanagerSilenceRequest(body map[string]any, actor string, now time.Time) (map[string]any, error) {
	allowed := map[string]bool{
		"cluster": true, "alertname": true, "namespace": true,
		"pod": true, "instance": true, "duration": true, "comment": true,
	}
	for key := range body {
		if !allowed[key] {
			return nil, fmt.Errorf("静默请求包含不允许的字段 %s", key)
		}
	}
	alertname := strings.TrimSpace(textOr(body["alertname"], ""))
	if alertname == "" {
		return nil, fmt.Errorf("缺少 alertname")
	}
	if len(alertname) > 255 || strings.ContainsAny(alertname, "\r\n") {
		return nil, fmt.Errorf("alertname 格式无效")
	}
	duration := alertmanagerDefaultSilenceTTL
	if raw := strings.TrimSpace(textOr(body["duration"], "")); raw != "" {
		duration = parseAlertFor(raw)
		if duration <= 0 {
			return nil, fmt.Errorf("静默 duration 无效")
		}
	}
	if duration < alertmanagerSilenceMinimum || duration > alertmanagerSilenceMaximum {
		return nil, fmt.Errorf("静默 duration 必须在 1 分钟到 7 天之间")
	}
	now = now.UTC()
	matchers := []map[string]any{{
		"name": "alertname", "value": alertname, "isRegex": false, "isEqual": true,
	}}
	for _, field := range []string{"cluster", "namespace", "pod", "instance"} {
		value := strings.TrimSpace(textOr(body[field], ""))
		if value == "" || (field == "cluster" && value == "全局") {
			continue
		}
		if field != "cluster" && strings.ContainsAny(value, "\r\n") {
			return nil, fmt.Errorf("%s 格式无效", field)
		}
		matchers = append(matchers, map[string]any{
			"name": field, "value": value, "isRegex": false, "isEqual": true,
		})
	}
	if strings.TrimSpace(actor) == "" {
		actor = "Kcloude"
	}
	comment := strings.TrimSpace(textOr(body["comment"], "由 Kcloude 创建"))
	return map[string]any{
		"matchers":  matchers,
		"startsAt":  now.Format(time.RFC3339),
		"endsAt":    now.Add(duration).Format(time.RFC3339),
		"createdBy": actor,
		"comment":   comment,
	}, nil
}

func createAlertmanagerSilence(ctx context.Context, clients *kubeclient.Clients, payload map[string]any) (string, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	body, err := alertmanagerRequest(ctx, clients, http.MethodPost, "/api/v2/silences", raw)
	if err != nil {
		return "", err
	}
	parsed := struct {
		SilenceID string `json:"silenceID"`
	}{}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("解析 Alertmanager silence 响应失败: %w", err)
	}
	if strings.TrimSpace(parsed.SilenceID) == "" {
		return "", fmt.Errorf("Alertmanager 未返回 silenceID")
	}
	return parsed.SilenceID, nil
}

type alertmanagerSilenceCreator func(ctx context.Context, clients *kubeclient.Clients, payload map[string]any) (string, error)

func silenceEventWithCreator(ctx context.Context, clients *kubeclient.Clients, event map[string]any, duration time.Duration, actor string, now time.Time, creator alertmanagerSilenceCreator) (map[string]any, error) {
	updated := cloneAnyMap(event)
	cluster := strings.TrimSpace(textOr(event["cluster"], ""))
	if cluster == "" || cluster == "全局" {
		until := now.Add(alertmanagerDefaultSilenceTTL)
		updated["status"] = "Resolved"
		updated["silenced"] = true
		updated["silencedBy"] = []string{"local"}
		updated["silencedUntil"] = until.Format("2006-01-02 15:04:05")
		return updated, nil
	}
	body := map[string]any{
		"cluster":   cluster,
		"alertname": textOr(event["rule"], textOr(event["alertname"], "")),
		"duration":  duration.String(),
		"comment":   "Kcloude 告警事件静默",
	}
	for _, key := range []string{"namespace", "pod", "instance"} {
		if value := strings.TrimSpace(textOr(event[key], "")); value != "" {
			body[key] = value
		}
	}
	payload, err := buildAlertmanagerSilenceRequest(body, actor, now)
	if err != nil {
		return nil, err
	}
	silenceID, err := creator(ctx, clients, payload)
	if err != nil {
		return nil, err
	}
	updated["status"] = "Silenced"
	updated["silenced"] = true
	updated["alertmanagerSilenceID"] = silenceID
	updated["silencedBy"] = []string{silenceID}
	updated["silencedUntil"] = textOr(payload["endsAt"], "")
	return updated, nil
}

func silenceAlertEvent(ctx context.Context, conn *sql.DB, cacheClient *cache.Client, clients *kubeclient.Clients, event map[string]any, duration time.Duration, actor string) (map[string]any, error) {
	if duration <= 0 {
		duration = alertmanagerDefaultSilenceTTL
	}
	updated, err := silenceEventWithCreator(ctx, clients, event, duration, actor, time.Now(), createAlertmanagerSilence)
	if err != nil {
		return nil, err
	}
	var rowID uint64
	eventID := textOr(event["id"], "")
	if err := conn.QueryRowContext(ctx, "SELECT id FROM `observability_alert_events` WHERE name = ? LIMIT 1", eventID).Scan(&rowID); err != nil {
		return nil, err
	}
	if err := updateRowData(ctx, conn, "observability_alert_events", rowID, updated); err != nil {
		return nil, err
	}
	if cacheClient != nil {
		cacheClient.Bump(ctx, "kcloudde:crud:observability_alert_events:ver")
	}
	return updated, nil
}

func alertEventSilenceAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	duration := alertmanagerDefaultSilenceTTL
	if raw := strings.TrimSpace(textOr(a.Body["duration"], "")); raw != "" {
		duration = parseAlertFor(raw)
		if duration < alertmanagerSilenceMinimum || duration > alertmanagerSilenceMaximum {
			return nil, fmt.Errorf("沉默时长必须在 1 分钟到 7 天之间")
		}
	}
	cluster := strings.TrimSpace(textOr(a.Current["cluster"], ""))
	var clients *kubeclient.Clients
	var err error
	if cluster != "" && cluster != "全局" {
		clients, err = kubeclient.ClientsForClusterFromContext(ctx, cluster)
		if err != nil {
			return nil, err
		}
	}
	actor := middleware.ActorFromContext(ctx)
	if actor == "" {
		actor = "system"
	}
	updated, err := silenceEventWithCreator(ctx, clients, a.Current, duration, actor, time.Now(), createAlertmanagerSilence)
	if err != nil {
		return nil, err
	}
	for key, value := range updated {
		a.Current[key] = value
	}
	return a.Save(ctx)
}

func alertEventAckAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	a.Current["acked"] = true
	a.Current["ackAt"] = crud.Now()
	actor := middleware.ActorFromContext(ctx)
	if actor == "" {
		actor = "system"
	}
	a.Current["ackedBy"] = actor
	return a.Save(ctx)
}

func alertEventRelatedLogsAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	cluster := strings.TrimSpace(textOr(a.Current["cluster"], ""))
	namespace := strings.TrimSpace(textOr(a.Current["namespace"], ""))
	pod := strings.TrimSpace(textOr(a.Current["pod"], ""))
	rule := textOr(a.Current["rule"], "")
	target := textOr(a.Current["target"], "")
	query := "SELECT data FROM `observability_logs` WHERE 1=1"
	args := make([]any, 0, 4)
	if cluster != "" && cluster != "全局" {
		query += " AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ?"
		args = append(args, cluster)
	}
	if namespace != "" {
		query += " AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.namespace')) = ?"
		args = append(args, namespace)
	}
	if pod != "" {
		query += " AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.pod')) = ?"
		args = append(args, pod)
	}
	eventTime := textOr(a.Current["time"], "")
	windowStart := ""
	if parsed, err := time.ParseInLocation("2006-01-02 15:04:05", eventTime, time.Local); err == nil {
		windowStart = parsed.Add(-10 * time.Minute).Format("2006-01-02 15:04:05")
		query += " AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.time')) >= ?"
		args = append(args, windowStart)
	}
	query += " ORDER BY id DESC LIMIT 500"
	rows, err := a.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("查询日志失败: %w", err)
	}
	defer rows.Close()
	token := target
	if index := strings.LastIndex(token, "/"); index >= 0 {
		token = token[index+1:]
	}
	token = strings.ToLower(strings.TrimSpace(token))
	direct := make([]string, 0)
	fallback := make([]string, 0)
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			continue
		}
		entry := map[string]any{}
		if json.Unmarshal(raw, &entry) != nil {
			continue
		}
		parts := make([]string, 0, 4)
		for _, key := range []string{"time", "level", "pod", "msg"} {
			if value := fmt.Sprint(entry[key]); value != "<nil>" && value != "" {
				parts = append(parts, value)
			}
		}
		line := strings.Join(parts, " ")
		level := strings.ToUpper(fmt.Sprint(entry["level"]))
		if token != "" && strings.Contains(strings.ToLower(line), token) {
			direct = append(direct, line)
		} else if level == "ERROR" || level == "WARN" {
			fallback = append(fallback, line)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("读取日志失败: %w", err)
	}
	lines := direct
	if len(lines) == 0 {
		lines = fallback
	}
	if len(lines) > 50 {
		lines = lines[:50]
	}
	if len(lines) == 0 {
		lines = []string{"未找到与该告警关联的日志记录"}
	}
	return map[string]any{
		"name":        rule,
		"rule":        rule,
		"target":      target,
		"namespace":   namespace,
		"windowStart": windowStart,
		"lines":       lines,
	}, nil
}

func alertmanagerAlertsHandler(ctx context.Context, c *app.RequestContext) {
	cluster := strings.TrimSpace(string(c.Query("cluster")))
	if cluster == "" {
		response.Fail(c, http.StatusBadRequest, "缺少 cluster 参数")
		return
	}
	namespace := strings.TrimSpace(string(c.Query("namespace")))
	allowed, restricted := middleware.NamespaceScopeFromRequest(c)
	if restricted && namespace != "" && !allowed[namespace] {
		response.Fail(c, http.StatusForbidden, "当前账号无权访问命名空间 "+namespace)
		return
	}
	requestCtx := observabilityRequestContext(ctx, c)
	clients, err := kubeclient.ClientsForClusterFromContext(requestCtx, cluster)
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	body, err := alertmanagerRequest(requestCtx, clients, http.MethodGet, "/api/v2/alerts", nil)
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	alerts, err := parseAlertmanagerAlerts(body)
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	rows := make([]map[string]any, 0, len(alerts))
	for _, alert := range alerts {
		event := alertmanagerAlertToEvent(alert, cluster)
		eventNamespace := textOr(event["namespace"], "")
		if namespace != "" && eventNamespace != namespace {
			continue
		}
		if restricted && !allowed[eventNamespace] {
			continue
		}
		rows = append(rows, event)
	}
	response.List(c, rows, int64(len(rows)), 1, len(rows))
}

func alertmanagerListSilencesHandler(ctx context.Context, c *app.RequestContext) {
	cluster := strings.TrimSpace(string(c.Query("cluster")))
	if cluster == "" {
		response.Fail(c, http.StatusBadRequest, "缺少 cluster 参数")
		return
	}
	requestCtx := observabilityRequestContext(ctx, c)
	clients, err := kubeclient.ClientsForClusterFromContext(requestCtx, cluster)
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	body, err := alertmanagerRequest(requestCtx, clients, http.MethodGet, "/api/v2/silences", nil)
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	silences := []map[string]any{}
	if len(strings.TrimSpace(string(body))) > 0 {
		if err := json.Unmarshal(body, &silences); err != nil {
			response.Fail(c, http.StatusBadGateway, "解析 Alertmanager silence 列表失败")
			return
		}
	}
	allowed, restricted := middleware.NamespaceScopeFromRequest(c)
	rows := make([]map[string]any, 0, len(silences))
	for _, silence := range silences {
		if restricted && !silenceWithinNamespaces(silence, allowed) {
			continue
		}
		rows = append(rows, silence)
	}
	response.List(c, rows, int64(len(rows)), 1, len(rows))
}

func silenceWithinNamespaces(silence map[string]any, allowed map[string]bool) bool {
	matchers, _ := silence["matchers"].([]any)
	for _, rawMatcher := range matchers {
		matcher, ok := rawMatcher.(map[string]any)
		if !ok || textOr(matcher["name"], "") != "namespace" {
			continue
		}
		value := textOr(matcher["value"], "")
		if allowed[value] {
			return true
		}
	}
	return false
}

func alertmanagerCreateSilenceHandler(ctx context.Context, c *app.RequestContext) {
	body, err := decodeStackBody(c)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	cluster := strings.TrimSpace(textOr(body["cluster"], ""))
	if cluster == "" {
		response.Fail(c, http.StatusBadRequest, "缺少 cluster")
		return
	}
	allowed, restricted := middleware.NamespaceScopeFromRequest(c)
	namespace := strings.TrimSpace(textOr(body["namespace"], ""))
	if restricted {
		if namespace == "" || !allowed[namespace] {
			response.Fail(c, http.StatusForbidden, "Project 受限用户创建静默必须指定有权访问的 namespace")
			return
		}
	}
	actor := strings.TrimSpace(string(c.GetHeader(middleware.HeaderAuthUser)))
	if actor == "" {
		actor = "Kcloude"
	}
	payload, err := buildAlertmanagerSilenceRequest(body, actor, time.Now())
	if err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	requestCtx := observabilityRequestContext(ctx, c)
	clients, err := kubeclient.ClientsForClusterFromContext(requestCtx, cluster)
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	silenceID, err := createAlertmanagerSilence(requestCtx, clients, payload)
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	response.Created(c, map[string]any{"silenceID": silenceID, "request": payload})
}

func alertmanagerDeleteSilenceHandler(ctx context.Context, c *app.RequestContext) {
	cluster := strings.TrimSpace(string(c.Query("cluster")))
	id := strings.TrimSpace(string(c.Param("id")))
	if cluster == "" || id == "" {
		response.Fail(c, http.StatusBadRequest, "缺少 cluster 或 silence id")
		return
	}
	if !alertmanagerIDPattern.MatchString(id) {
		response.Fail(c, http.StatusBadRequest, "silence id 格式无效")
		return
	}
	requestCtx := observabilityRequestContext(ctx, c)
	clients, err := kubeclient.ClientsForClusterFromContext(requestCtx, cluster)
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	if _, err := alertmanagerRequest(requestCtx, clients, http.MethodDelete, "/api/v2/silences/"+id, nil); err != nil {
		failObservabilityRequest(c, err)
		return
	}
	response.OK(c, map[string]any{"id": id, "deleted": true})
}

func alertmanagerSyncHandler(ctx context.Context, c *app.RequestContext) {
	cluster := strings.TrimSpace(string(c.Query("cluster")))
	if cluster == "" {
		response.Fail(c, http.StatusBadRequest, "缺少 cluster 参数")
		return
	}
	requestCtx := observabilityRequestContext(ctx, c)
	clients, err := kubeclient.ClientsForClusterFromContext(requestCtx, cluster)
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	body, err := alertmanagerRequest(requestCtx, clients, http.MethodGet, "/api/v2/alerts", nil)
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	alerts, err := parseAlertmanagerAlerts(body)
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	created, updated, resolved, err := syncAlertmanagerEvents(requestCtx, obsDB, obsCache, cluster, alerts, notifyAlertmanagerEvent)
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	response.OK(c, map[string]any{
		"cluster":  cluster,
		"created":  created,
		"updated":  updated,
		"resolved": resolved,
		"total":    len(alerts),
	})
}

func notifyAlertmanagerEvent(event map[string]any, title string) error {
	target := strings.TrimRight(config.Get("SVC_SYSTEM", "http://127.0.0.1:9011"), "/")
	payload, _ := json.Marshal(map[string]any{
		"title":     title + ": " + textOr(event["rule"], "Alertmanager"),
		"channel":   textOr(event["channel"], ""),
		"content":   alertNotificationContent(event),
		"eventId":   textOr(event["id"], ""),
		"cluster":   textOr(event["cluster"], ""),
		"namespace": textOr(event["namespace"], ""),
		"status":    textOr(event["status"], ""),
		"actor":     "system",
	})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target+"/internal/notify", strings.NewReader(string(payload)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("系统通知服务返回 HTTP %d", resp.StatusCode)
	}
	return nil
}

func alertNotificationContent(event map[string]any) string {
	return fmt.Sprintf("规则: %s\n集群: %s\n命名空间: %s\n告警对象: %s\n级别: %s\n当前值: %s\n状态: %s\n时间: %s",
		textOr(event["rule"], ""),
		textOr(event["cluster"], ""),
		textOr(event["namespace"], "-"),
		textOr(event["target"], "-"),
		textOr(event["severity"], "警告"),
		textOr(event["value"], "-"),
		textOr(event["status"], "Firing"),
		textOr(event["time"], ""),
	)
}

func startAlertmanagerPolling(ctx context.Context, conn *sql.DB, cacheClient *cache.Client) {
	interval := alertmanagerPollInterval()
	if interval == 0 {
		logger.Printf("[observability] ALERTMANAGER_POLL_INTERVAL=0，Alertmanager 后台轮询已禁用")
		return
	}
	go func() {
		pollAlertmanagerClusters(ctx, conn, cacheClient)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				pollAlertmanagerClusters(ctx, conn, cacheClient)
			}
		}
	}()
	logger.Printf("[observability] Alertmanager 告警轮询已启动，间隔 %s", interval)
}

func pollAlertmanagerClusters(ctx context.Context, conn *sql.DB, cacheClient *cache.Client) {
	clusters, err := listManagedClusterNames(ctx)
	if err != nil {
		logger.Printf("[observability] 列出集群以轮询 Alertmanager 失败: %v", err)
		return
	}
	for _, cluster := range clusters {
		if err := pollAlertmanagerCluster(ctx, conn, cacheClient, cluster); err != nil {
			logger.Printf("[observability] 轮询集群 %s 的 Alertmanager 失败: %v", cluster, err)
		}
	}
}

func listManagedClusterNames(ctx context.Context) ([]string, error) {
	target := strings.TrimRight(config.Get("SVC_CLUSTER", "http://127.0.0.1:9001"), "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target+"/api/cluster/clusters?page=1&pageSize=200", nil)
	if err != nil {
		return nil, err
	}
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("集群服务返回 HTTP %d", resp.StatusCode)
	}
	parsed := struct {
		Code int              `json:"code"`
		Data []map[string]any `json:"data"`
	}{}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(parsed.Data))
	for _, row := range parsed.Data {
		name := textOr(row["name"], "")
		if name != "" {
			names = append(names, name)
		}
	}
	return names, nil
}

func pollAlertmanagerCluster(ctx context.Context, conn *sql.DB, cacheClient *cache.Client, cluster string) error {
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	available, err := monitoringResourceAvailable(ctx, clients, monitoringCoreGroup+"/v1", "alertmanagers")
	if err != nil {
		return err
	}
	if !available {
		return nil
	}
	body, err := alertmanagerRequest(ctx, clients, http.MethodGet, "/api/v2/alerts", nil)
	if err != nil {
		return err
	}
	alerts, err := parseAlertmanagerAlerts(body)
	if err != nil {
		return err
	}
	_, _, _, err = syncAlertmanagerEvents(ctx, conn, cacheClient, cluster, alerts, notifyAlertmanagerEvent)
	return err
}
