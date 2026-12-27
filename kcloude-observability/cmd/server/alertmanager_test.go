package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	kubeclient "kcloude/kcloude-common/k8s"
)

func sampleAlertmanagerAlert() alertmanagerAlert {
	return alertmanagerAlert{
		Labels: map[string]string{
			"alertname": "HighCPU",
			"cluster":   "local",
			"namespace": "team-a",
			"pod":       "api-0",
			"severity":  "严重",
		},
		Annotations: map[string]string{
			"value":   "0.95",
			"summary": "CPU high",
		},
		StartsAt:    time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		EndsAt:      time.Date(2026, 1, 2, 4, 4, 5, 0, time.UTC),
		UpdatedAt:   time.Date(2026, 1, 2, 3, 5, 5, 0, time.UTC),
		Fingerprint: "fp001",
		Receivers:   []alertmanagerReceiver{{Name: "kcloude-webhook"}},
	}
}

func TestAlertmanagerAlertToEventMapsLabelsStatusAndSilence(t *testing.T) {
	alert := sampleAlertmanagerAlert()
	alert.Status.SilencedBy = []string{"silence-1"}
	alert.Status.InhibitedBy = []string{"inhibit-1"}
	event := alertmanagerAlertToEvent(alert, "local")
	for key, want := range map[string]any{
		"rule":        "HighCPU",
		"target":      "api-0",
		"namespace":   "team-a",
		"cluster":     "local",
		"severity":    "严重",
		"source":      "alertmanager",
		"silenced":    true,
		"fingerprint": "fp001",
		"status":      "Silenced",
		"pod":         "api-0",
	} {
		if got := event[key]; got != want {
			t.Fatalf("event[%s] = %#v, want %#v", key, got, want)
		}
	}
	if event["id"] != "am-fp001-1767323045" {
		t.Fatalf("event id = %#v", event["id"])
	}
	if event["firing"] != true {
		t.Fatalf("firing = %#v", event["firing"])
	}
}

func TestSyncAlertmanagerEventsCreatesUpdatesResolvesOnce(t *testing.T) {
	ctx := context.Background()
	store := newMemoryAlertEventStore()
	now := time.Date(2026, 1, 2, 5, 0, 0, 0, time.UTC)
	alert := sampleAlertmanagerAlert()
	created, updated, resolved, err := syncAlertmanagerEventsWithStore(
		ctx, store, "local", []alertmanagerAlert{alert}, now, 5*time.Minute,
	)
	if err != nil {
		t.Fatalf("first sync: %v", err)
	}
	if created != 1 || updated != 0 || resolved != 0 {
		t.Fatalf("first sync counts = %d/%d/%d", created, updated, resolved)
	}
	row := store.row("am-fp001-1767323045")
	if row == nil || row["status"] != "Firing" || row["silenced"] != false {
		t.Fatalf("stored firing event = %#v", row)
	}

	created, updated, resolved, err = syncAlertmanagerEventsWithStore(
		ctx, store, "local", []alertmanagerAlert{alert}, now.Add(time.Minute), 5*time.Minute,
	)
	if err != nil {
		t.Fatalf("repeat sync: %v", err)
	}
	if created != 0 || updated != 0 || resolved != 0 {
		t.Fatalf("repeat sync created=%d updated=%d resolved=%d", created, updated, resolved)
	}

	silenced := alert
	silenced.Status.SilencedBy = []string{"silence-1"}
	created, updated, resolved, err = syncAlertmanagerEventsWithStore(
		ctx, store, "local", []alertmanagerAlert{silenced}, now.Add(2*time.Minute), 5*time.Minute,
	)
	if err != nil {
		t.Fatalf("silenced sync: %v", err)
	}
	if created != 0 || updated != 1 || resolved != 0 {
		t.Fatalf("silenced sync created=%d updated=%d resolved=%d", created, updated, resolved)
	}
	row = store.row("am-fp001-1767323045")
	if row["status"] != "Silenced" || row["silenced"] != true {
		t.Fatalf("silenced event = %#v", row)
	}

	_, _, resolved, err = syncAlertmanagerEventsWithStore(
		ctx, store, "local", nil, now.Add(3*time.Minute), 5*time.Minute,
	)
	if err != nil {
		t.Fatalf("short absence sync: %v", err)
	}
	if resolved != 0 {
		t.Fatalf("event resolved before grace period: %d", resolved)
	}

	_, _, resolved, err = syncAlertmanagerEventsWithStore(
		ctx, store, "local", nil, now.Add(10*time.Minute), 5*time.Minute,
	)
	if err != nil {
		t.Fatalf("resolve sync: %v", err)
	}
	// 恢复只记录一次：平台不再发送通知，通知由 Alertmanager 负责。
	if resolved != 1 {
		t.Fatalf("resolve result resolved=%d", resolved)
	}
	row = store.row("am-fp001-1767323045")
	if row["status"] != "Resolved" || row["firing"] != false || row["resolvedAt"] == "" {
		t.Fatalf("resolved event = %#v", row)
	}
	_, _, resolved, err = syncAlertmanagerEventsWithStore(
		ctx, store, "local", nil, now.Add(11*time.Minute), 5*time.Minute,
	)
	if err != nil {
		t.Fatalf("repeat resolve sync: %v", err)
	}
	if resolved != 0 {
		t.Fatalf("repeat resolve resolved=%d", resolved)
	}
}

func TestAlertmanagerSilenceRequestBuildsSafeMatchers(t *testing.T) {
	now := time.Date(2026, 1, 2, 5, 0, 0, 0, time.UTC)
	payload, err := buildAlertmanagerSilenceRequest(map[string]any{
		"cluster":   "local",
		"alertname": "HighCPU",
		"namespace": "team-a",
		"pod":       "api-0",
		"duration":  "2h",
		"comment":   "maintenance",
	}, "alice", now)
	if err != nil {
		t.Fatalf("build silence: %v", err)
	}
	if payload["createdBy"] != "alice" || payload["comment"] != "maintenance" {
		t.Fatalf("payload metadata = %#v", payload)
	}
	if payload["startsAt"] != now.Format(time.RFC3339) || payload["endsAt"] != now.Add(2*time.Hour).Format(time.RFC3339) {
		t.Fatalf("payload times = %#v / %#v", payload["startsAt"], payload["endsAt"])
	}
	matchers := payload["matchers"].([]map[string]any)
	// cluster 只用于定位 Alertmanager；告警默认没有 cluster 标签，不能成为匹配条件。
	wantMatchers := map[string]string{"alertname": "HighCPU", "namespace": "team-a", "pod": "api-0"}
	if len(matchers) != len(wantMatchers) {
		t.Fatalf("matchers = %#v", matchers)
	}
	for _, matcher := range matchers {
		name, _ := matcher["name"].(string)
		value, _ := matcher["value"].(string)
		if wantMatchers[name] != value || matcher["isRegex"] != false || matcher["isEqual"] != true {
			t.Fatalf("matcher = %#v", matcher)
		}
	}
	invalidCases := []map[string]any{
		{"alertname": "HighCPU", "evil": "x"},
		{"cluster": "local", "duration": "1h"},
		{"alertname": "HighCPU", "duration": "30s"},
		{"alertname": "HighCPU", "duration": "8d"},
	}
	for _, body := range invalidCases {
		if _, err := buildAlertmanagerSilenceRequest(body, "alice", now); err == nil {
			t.Fatalf("invalid silence body accepted: %#v", body)
		}
	}
	defaultPayload, err := buildAlertmanagerSilenceRequest(map[string]any{"alertname": "HighCPU"}, "alice", now)
	if err != nil {
		t.Fatalf("default duration: %v", err)
	}
	if defaultPayload["endsAt"] != now.Add(time.Hour).Format(time.RFC3339) {
		t.Fatalf("default endsAt = %#v", defaultPayload["endsAt"])
	}
}

func TestAlertmanagerServiceProxyRequests(t *testing.T) {
	var mu sync.Mutex
	var methods []string
	var paths []string
	var bodies []string
	var impersonatedUsers []string
	failStatus := 0
	restConfig := &rest.Config{
		Host: "http://cluster.test",
		Impersonate: rest.ImpersonationConfig{
			UserName: "alice",
		},
		WrapTransport: func(_ http.RoundTripper) http.RoundTripper {
			return roundTripperFunc(func(req *http.Request) (*http.Response, error) {
				var raw []byte
				if req.Body != nil {
					raw, _ = io.ReadAll(req.Body)
				}
				mu.Lock()
				methods = append(methods, req.Method)
				paths = append(paths, req.URL.EscapedPath())
				bodies = append(bodies, string(raw))
				impersonatedUsers = append(impersonatedUsers, req.Header.Get("Impersonate-User"))
				status := failStatus
				mu.Unlock()
				if status != 0 {
					return testHTTPResponse(req, status, `{"status":"error","error":"denied"}`), nil
				}
				// 与 Alertmanager 的真实路由一致：删除单个静默走 /api/v2/silence/{id}（单数），其余路径 404。
				if req.Method == http.MethodDelete && !strings.HasSuffix(req.URL.Path, "/proxy/api/v2/silence/sil-1") {
					return testHTTPResponse(req, http.StatusNotFound, `{"status":"error"}`), nil
				}
				if req.Method == http.MethodGet {
					return testHTTPResponse(req, http.StatusOK, `[]`), nil
				}
				return testHTTPResponse(req, http.StatusOK, `{"silenceID":"sil-1"}`), nil
			})
		},
	}
	kube, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		t.Fatalf("kube client: %v", err)
	}
	clients := &kubeclient.Clients{Kube: kube}
	ctx := context.Background()
	if _, err := alertmanagerRequest(ctx, clients, http.MethodGet, "/api/v2/alerts", nil); err != nil {
		t.Fatalf("GET alerts: %v", err)
	}
	payload, _ := json.Marshal(map[string]any{"matchers": []any{}})
	body, err := alertmanagerRequest(ctx, clients, http.MethodPost, "/api/v2/silences", payload)
	if err != nil {
		t.Fatalf("POST silence: %v", err)
	}
	if !strings.Contains(string(body), "sil-1") {
		t.Fatalf("POST response = %s", body)
	}
	if _, err := alertmanagerRequest(ctx, clients, http.MethodDelete, "/api/v2/silence/sil-1", nil); err != nil {
		t.Fatalf("DELETE silence: %v", err)
	}
	mu.Lock()
	if len(methods) != 3 || methods[0] != http.MethodGet || methods[1] != http.MethodPost || methods[2] != http.MethodDelete {
		t.Fatalf("methods = %#v", methods)
	}
	for i, path := range paths {
		if !strings.Contains(path, "/api/v1/namespaces/cattle-monitoring-system/services/http:rancher-monitoring-alertmanager:9093/proxy/api/v2/") {
			t.Fatalf("path[%d] = %q", i, path)
		}
		if impersonatedUsers[i] != "alice" {
			t.Fatalf("Impersonate-User[%d] = %q", i, impersonatedUsers[i])
		}
	}
	if !strings.HasSuffix(paths[2], "/proxy/api/v2/silence/sil-1") {
		t.Fatalf("DELETE path = %q, want the singular Alertmanager route", paths[2])
	}
	if !strings.Contains(bodies[1], "matchers") {
		t.Fatalf("POST body = %q", bodies[1])
	}
	mu.Unlock()

	mu.Lock()
	failStatus = http.StatusForbidden
	mu.Unlock()
	if _, err := alertmanagerRequest(ctx, clients, http.MethodGet, "/api/v2/alerts", nil); !apierrors.IsForbidden(err) {
		t.Fatalf("403 error = %v", err)
	}
	mu.Lock()
	failStatus = http.StatusNotFound
	mu.Unlock()
	if _, err := alertmanagerRequest(ctx, clients, http.MethodDelete, "/api/v2/silence/missing", nil); !apierrors.IsNotFound(err) {
		t.Fatalf("404 error = %v", err)
	}
}

func TestAlertEventSilenceActionUsesAlertmanagerNotLocalOnly(t *testing.T) {
	now := time.Date(2026, 1, 2, 5, 0, 0, 0, time.UTC)
	created := 0
	var captured map[string]any
	creator := func(_ context.Context, _ *kubeclient.Clients, payload map[string]any) (string, error) {
		created++
		captured = payload
		return "sil-1", nil
	}
	event := map[string]any{
		"id": "am-fp001-1", "rule": "HighCPU", "cluster": "local",
		"namespace": "team-a", "pod": "api-0", "status": "Firing",
	}
	updated, err := silenceEventWithCreator(
		context.Background(), nil, event, time.Hour, "alice", now, creator,
	)
	if err != nil {
		t.Fatalf("cluster silence: %v", err)
	}
	if created != 1 || updated["status"] != "Silenced" || updated["silenced"] != true ||
		updated["alertmanagerSilenceID"] != "sil-1" || updated["silencedUntil"] == "" {
		t.Fatalf("cluster silence updated=%#v captured=%#v", updated, captured)
	}
	matchers := captured["matchers"].([]map[string]any)
	names := map[string]bool{}
	for _, matcher := range matchers {
		names[matcher["name"].(string)] = true
	}
	for _, required := range []string{"alertname", "namespace", "pod"} {
		if !names[required] {
			t.Fatalf("matchers missing %s: %#v", required, matchers)
		}
	}
	// 事件的 cluster 是目标集群而不是告警标签，不能出现在匹配条件里，否则静默永远命中不了。
	if names["cluster"] {
		t.Fatalf("cluster must not be a silence matcher: %#v", matchers)
	}
	// 静默统一为 Alertmanager Silence：没有集群的事件不再做本地静默。
	global := map[string]any{"id": "local-1", "rule": "HighCPU", "cluster": "", "status": "Firing"}
	if _, err := silenceEventWithCreator(
		context.Background(), nil, global, time.Hour, "alice", now, creator,
	); err == nil {
		t.Fatal("event without cluster must not be silenced locally")
	}
	if created != 1 {
		t.Fatalf("event without cluster must not call Alertmanager, created=%d", created)
	}
}

type memoryAlertEventStore struct {
	nextID uint64
	rows   map[string]alertEventRecord
}

func newMemoryAlertEventStore() *memoryAlertEventStore {
	return &memoryAlertEventStore{rows: map[string]alertEventRecord{}}
}

func (s *memoryAlertEventStore) ListByCluster(_ context.Context, cluster string) ([]alertEventRecord, error) {
	out := make([]alertEventRecord, 0)
	for _, row := range s.rows {
		if textOr(row.Data["cluster"], "") == cluster {
			out = append(out, alertEventRecord{ID: row.ID, Data: cloneAnyMap(row.Data)})
		}
	}
	return out, nil
}

func (s *memoryAlertEventStore) Insert(_ context.Context, name string, data map[string]any) error {
	s.nextID++
	s.rows[name] = alertEventRecord{ID: s.nextID, Data: cloneAnyMap(data)}
	return nil
}

func (s *memoryAlertEventStore) Update(_ context.Context, id uint64, data map[string]any) error {
	for name, row := range s.rows {
		if row.ID == id {
			s.rows[name] = alertEventRecord{ID: id, Data: cloneAnyMap(data)}
			return nil
		}
	}
	return nil
}

func (s *memoryAlertEventStore) row(name string) map[string]any {
	row, ok := s.rows[name]
	if !ok {
		return nil
	}
	return row.Data
}
