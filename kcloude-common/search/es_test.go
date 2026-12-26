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
