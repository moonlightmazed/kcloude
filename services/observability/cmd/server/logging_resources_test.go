package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/search"
)

func TestNormalizeLogEntryFromFluentdKafkaPayload(t *testing.T) {
	timestamp := "2026-01-02T03:04:05Z"
	parsed, _ := time.Parse(time.RFC3339, timestamp)
	wantTime := parsed.Local().Format("2006-01-02 15:04:05")
	input := map[string]any{
		"cluster":    "local",
		"message":    "ERROR request failed",
		"@timestamp": timestamp,
		"stream":     "stdout",
		"kubernetes": map[string]any{
			"namespace_name": "team-a",
			"pod_name":       "api-0",
			"container_name": "app",
		},
	}
	normalized := normalizeLogEntry(input)
	if normalized["pod"] != "api-0" || normalized["namespace"] != "team-a" ||
		normalized["container"] != "app" || normalized["stream"] != "stdout" ||
		normalized["cluster"] != "local" || normalized["msg"] != "ERROR request failed" {
		t.Fatalf("normalized entry = %#v", normalized)
	}
	if normalized["time"] != wantTime || normalized["level"] != "ERROR" {
		t.Fatalf("normalized time/level = %#v/%#v, want %s/ERROR", normalized["time"], normalized["level"], wantTime)
	}
	id, _ := normalized["id"].(string)
	if !strings.HasPrefix(id, "log-") || len(id) < 20 {
		t.Fatalf("normalized id = %q", id)
	}
	again := normalizeLogEntry(input)
	if again["id"] != id {
		t.Fatalf("id is not stable: %q != %q", again["id"], id)
	}
	changed := map[string]any{}
	for key, value := range input {
		changed[key] = value
	}
	changed["message"] = "WARNING another message"
	other := normalizeLogEntry(changed)
	if other["id"] == id {
		t.Fatal("different message must produce different id")
	}
	if other["level"] != "WARN" {
		t.Fatalf("warning level = %#v", other["level"])
	}
	if _, mutated := input["pod"]; mutated {
		t.Fatal("normalizeLogEntry must not mutate the input map")
	}
}

func TestValidateLoggingCRDs(t *testing.T) {
	validFlow := loggingObject("Flow", "app-flow", "default", map[string]any{
		"match":      []any{map[string]any{"select": map[string]any{}}},
		"outputRefs": []any{"app-output"},
	})
	if err := validateLoggingResource(validFlow); err != nil {
		t.Fatalf("valid Flow: %v", err)
	}
	validOutput := loggingObject("Output", "app-output", "default", map[string]any{
		"kafka": map[string]any{"brokers": "kafka:9092", "default_topic": "logs"},
	})
	if err := validateLoggingResource(validOutput); err != nil {
		t.Fatalf("valid Output: %v", err)
	}
	validClusterOutput := loggingObject("ClusterOutput", "external-es", loggingNamespace, map[string]any{
		"elasticsearch": map[string]any{"host": "es.example.com", "port": 9200},
	})
	if err := validateLoggingResource(validClusterOutput); err != nil {
		t.Fatalf("valid ClusterOutput: %v", err)
	}
	validClusterFlow := loggingObject("ClusterFlow", "all-logs", loggingNamespace, map[string]any{
		"match":            []any{map[string]any{"select": map[string]any{}}},
		"globalOutputRefs": []any{"external-es"},
	})
	if err := validateLoggingResource(validClusterFlow); err != nil {
		t.Fatalf("valid ClusterFlow: %v", err)
	}
	invalidCases := []struct {
		name   string
		object *unstructured.Unstructured
	}{
		{"flow empty match", loggingObject("Flow", "bad", "default", map[string]any{"match": []any{}, "outputRefs": []any{"out"}})},
		{"flow empty output refs", loggingObject("Flow", "bad", "default", map[string]any{"match": []any{map[string]any{"select": map[string]any{}}}, "outputRefs": []any{}})},
		{"output no type", loggingObject("Output", "bad", "default", map[string]any{})},
		{"output two types", loggingObject("Output", "bad", "default", map[string]any{"kafka": map[string]any{}, "http": map[string]any{}})},
		{"cluster output reserved name", loggingObject("ClusterOutput", "kcloude-custom", loggingNamespace, map[string]any{"kafka": map[string]any{"brokers": "kafka:9092"}})},
		{"cluster flow reserved name", loggingObject("ClusterFlow", "kcloude-custom", loggingNamespace, map[string]any{"match": []any{map[string]any{"select": map[string]any{}}}, "globalOutputRefs": []any{"out"}})},
		{"cluster output wrong namespace", loggingObject("ClusterOutput", "external-es", "default", map[string]any{"elasticsearch": map[string]any{"host": "es"}})},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateLoggingResource(tc.object); err == nil {
				t.Fatal("expected validation failure")
			}
		})
	}
}

func TestLogsListTimeRangeAppliedToMySQLAndESSearch(t *testing.T) {
	var mu sync.Mutex
	var requestBody map[string]any
	esServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if len(raw) == 0 {
			raw, _ = json.Marshal(map[string]any{})
		}
		payload := map[string]any{}
		_ = json.Unmarshal(raw, &payload)
		mu.Lock()
		requestBody = payload
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"hits":{"total":{"value":1},"hits":[{"_id":"log-1","_source":{"id":"log-1","pod":"api-0","namespace":"team-a","time":"2026-01-02 03:04:05","msg":"boom"}}]}}`))
	}))
	defer esServer.Close()

	resource := logsResource(search.New(esServer.URL, "test-logs"))
	if resource.TimeField != "time" {
		t.Fatalf("TimeField = %q", resource.TimeField)
	}
	query := crud.ListQuery{
		Page: 1, PageSize: 100,
		Start: "2026-01-02 00:00:00", End: "2026-01-02 23:59:59",
		Filters: map[string]string{"namespace": "team-a", "cluster": "local"},
	}
	result, handled, err := resource.ExternalList(context.Background(), query)
	if err != nil || !handled || result.Total != 1 {
		t.Fatalf("ES search handled=%v total=%d err=%v", handled, result.Total, err)
	}
	mu.Lock()
	body := requestBody
	mu.Unlock()
	raw, _ := json.Marshal(body["query"])
	if !strings.Contains(string(raw), `"namespace":"team-a"`) || !strings.Contains(string(raw), `"gte":"2026-01-02 00:00:00"`) ||
		!strings.Contains(string(raw), `"lte":"2026-01-02 23:59:59"`) {
		t.Fatalf("ES query body = %s", raw)
	}

	failingES := search.New("http://127.0.0.1:1", "test-logs")
	resource = logsResource(failingES)
	_, handled, err = resource.ExternalList(context.Background(), query)
	if err == nil || handled {
		t.Fatalf("ES failure should return handled=false for MySQL fallback: handled=%v err=%v", handled, err)
	}
}

func TestStoreLogEntryPersistsToMySQLEvenWhenESReturnsError(t *testing.T) {
	esCalled := make(chan struct{}, 1)
	esServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case esCalled <- struct{}{}:
		default:
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer esServer.Close()
	executor := &fakeLogExecutor{}
	entry := map[string]any{
		"cluster": "local",
		"message": "hello from pod",
		"kubernetes": map[string]any{
			"namespace_name": "team-a",
			"pod_name":       "api-0",
		},
		"@timestamp": "2026-01-02T03:04:05Z",
	}
	if err := storeLogEntryWithExecutor(context.Background(), executor, nil, search.New(esServer.URL, "test-logs"), entry); err != nil {
		t.Fatalf("MySQL insert should succeed despite ES failure: %v", err)
	}
	if executor.inserts != 1 {
		t.Fatalf("insert count = %d", executor.inserts)
	}
	select {
	case <-esCalled:
	case <-time.After(time.Second):
		t.Fatal("ES write was not attempted")
	}
	var raw []byte
	for _, arg := range executor.lastArgs {
		if bytes, ok := arg.([]byte); ok {
			raw = bytes
		}
	}
	stored := map[string]any{}
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatalf("stored JSON: %v", err)
	}
	if stored["pod"] != "api-0" || stored["namespace"] != "team-a" || stored["msg"] != "hello from pod" {
		t.Fatalf("stored log = %#v", stored)
	}
	executor.duplicate = true
	if err := storeLogEntryWithExecutor(context.Background(), executor, nil, nil, entry); err != nil {
		t.Fatalf("duplicate log should be idempotent: %v", err)
	}
	if executor.inserts != 2 {
		t.Fatalf("duplicate insert attempts = %d", executor.inserts)
	}
}

func loggingObject(kind, name, namespace string, spec map[string]any) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "logging.banzaicloud.io/v1beta1",
		"kind":       kind,
		"metadata":   map[string]any{"name": name, "namespace": namespace},
		"spec":       spec,
	}}
}

type fakeLogExecutor struct {
	mu        sync.Mutex
	inserts   int
	duplicate bool
	lastArgs  []any
}

func (f *fakeLogExecutor) ExecContext(_ context.Context, _ string, args ...any) (sql.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inserts++
	f.lastArgs = append([]any{}, args...)
	if f.duplicate {
		return nil, &mysql.MySQLError{Number: 1062, Message: "Duplicate entry"}
	}
	return fakeLogResult(1), nil
}

type fakeLogResult int64

func (r fakeLogResult) LastInsertId() (int64, error) { return int64(r), nil }
func (r fakeLogResult) RowsAffected() (int64, error) { return int64(r), nil }

func TestLoggingResourceWriteGuardAcceptsOperator4OutputRefsAndSkipsDelete(t *testing.T) {
	match := []any{map[string]any{"select": map[string]any{"labels": map[string]any{"app": "web"}}}}
	// logging-operator 4.x 用 localOutputRefs / globalOutputRefs 引用输出，不能只认废弃的 outputRefs。
	for _, field := range []string{"localOutputRefs", "globalOutputRefs", "outputRefs"} {
		flow := loggingObject("Flow", "app", "team-a", map[string]any{
			"match": match, field: []any{"app-output"},
		})
		if err := loggingResourceWriteGuard(flow, nil, "create"); err != nil {
			t.Fatalf("Flow with %s rejected: %v", field, err)
		}
	}
	// 删除没有期望对象；若仍走内容校验，所有身份都无法通过 API 删除 Flow / Output。
	if err := loggingResourceWriteGuard(nil, nil, "delete"); err != nil {
		t.Fatalf("delete must not run content validation: %v", err)
	}
}
