package search

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSearchLogsWithRangeBuildsNamespaceAndTimeRangeQuery(t *testing.T) {
	var captured map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		captured = map[string]any{}
		_ = json.Unmarshal(raw, &captured)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"hits":{"total":{"value":1},"hits":[{"_id":"log-1","_source":{"id":"log-1","namespace":"team-a","time":"2026-01-02 03:04:05","msg":"panic"}}]}}`))
	}))
	defer server.Close()
	client := New(server.URL, "kcloudde-logs")
	client.http = server.Client()
	rows, total, err := client.SearchLogsWithRange(
		context.Background(), "panic", map[string]string{"namespace": "team-a"},
		0, 10, "time", "descend", "2026-01-02 00:00:00", "2026-01-02 23:59:59",
	)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if total != 1 || len(rows) != 1 || rows[0]["pod"] != nil {
		t.Fatalf("search result = total %d rows %#v", total, rows)
	}
	raw, _ := json.Marshal(captured["query"])
	query := string(raw)
	for _, fragment := range []string{
		`"namespace":"team-a"`,
		`"gte":"2026-01-02 00:00:00"`,
		`"lte":"2026-01-02 23:59:59"`,
		`"range":{"time"`,
	} {
		if !strings.Contains(query, fragment) {
			t.Fatalf("query missing %s: %s", fragment, query)
		}
	}
}

func TestEnsureLogsIndexMapsKubernetesMetadataAsFlattened(t *testing.T) {
	var created map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &created)
		_, _ = w.Write([]byte(`{"acknowledged":true}`))
	}))
	defer server.Close()
	client := New(server.URL, "kcloudde-logs")
	client.http = server.Client()
	if err := client.EnsureLogsIndex(context.Background()); err != nil {
		t.Fatalf("EnsureLogsIndex: %v", err)
	}
	properties, _ := created["mappings"].(map[string]any)["properties"].(map[string]any)
	// 标签键含点号，交给动态映射会在不同 Pod 之间产生字段冲突并让日志写入失败。
	for _, field := range []string{"kubernetes", "kubernetes_namespace"} {
		if typ, _ := properties[field].(map[string]any)["type"].(string); typ != "flattened" {
			t.Fatalf("%s mapping = %#v, want flattened", field, properties[field])
		}
	}
	if typ, _ := properties["msg"].(map[string]any)["type"].(string); typ != "text" {
		t.Fatalf("msg mapping = %#v", properties["msg"])
	}
}

func TestEnsureIndexSurfacesMappingPatchFailureOnExistingIndex(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/_mapping") {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"mapper [kubernetes] cannot be changed"}`))
	}))
	defer server.Close()
	client := New(server.URL, "kcloudde-logs")
	client.http = server.Client()
	err := client.EnsureLogsIndex(context.Background())
	// 既有索引的映射追加失败必须反馈出来，否则部分文档会一直写入失败而无人察觉。
	if err == nil || !strings.Contains(err.Error(), "es update mapping kcloudde-logs") || !strings.Contains(err.Error(), "cannot be changed") {
		t.Fatalf("mapping patch failure = %v", err)
	}
}
