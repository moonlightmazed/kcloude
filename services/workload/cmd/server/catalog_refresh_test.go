package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"kcloude/kcloude-common/crud"
)

func TestCatalogRepoDisabledPreservesChartsAndCondition(t *testing.T) {
	body := map[string]any{
		"name": "demo", "type": "helm", "enabled": false, "generation": 3,
		"charts":     []any{map[string]any{"name": "cached", "version": "1.0.0"}},
		"chartCount": 1, "versionCount": 1,
	}
	applyCatalogRepoDisabled(body, crud.Now())
	if body["status"] != "Disabled" {
		t.Fatalf("status = %v", body["status"])
	}
	if body["observedGeneration"] != 3 || body["nextRetryAt"] != "" {
		t.Fatalf("disabled state = %#v", body)
	}
	if charts, _ := body["charts"].([]any); len(charts) != 1 {
		t.Fatalf("cached charts must be preserved: %#v", body["charts"])
	}
	conditions, _ := body["conditions"].([]any)
	if len(conditions) != 1 {
		t.Fatalf("conditions = %#v", body["conditions"])
	}
	condition, _ := conditions[0].(map[string]any)
	if condition["type"] != "Downloaded" || condition["status"] != "False" || condition["reason"] != "Disabled" {
		t.Fatalf("condition = %#v", condition)
	}
}

func TestCatalogRepoRefreshFailureBackoffAndCache(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream down", http.StatusInternalServerError)
	}))
	defer server.Close()
	body := map[string]any{
		"name": "demo", "type": "helm", "url": server.URL, "enabled": true,
		"refreshInterval": 3600, "generation": 2,
		"exponentialBackOffValues": map[string]any{"minWait": 1, "maxWait": 5, "maxRetries": 3},
		"charts":                   []any{map[string]any{"name": "cached", "version": "1.0.0"}},
		"chartCount":               1, "versionCount": 1,
	}
	if err := refreshCatalogRepoState(context.Background(), body, crud.Now()); err != nil {
		t.Fatalf("refreshCatalogRepoState: %v", err)
	}
	if body["status"] != "Error" || body["observedGeneration"] != 2 {
		t.Fatalf("failure state = %#v", body)
	}
	if body["numberOfRetries"] != 1 || body["nextRetryAt"] == "" {
		t.Fatalf("backoff state = %#v", body)
	}
	if charts, _ := body["charts"].([]any); len(charts) != 1 {
		t.Fatalf("cached charts must be preserved: %#v", body["charts"])
	}
	conditions, _ := body["conditions"].([]any)
	condition, _ := conditions[0].(map[string]any)
	if condition["status"] != "False" || condition["reason"] != "DownloadFailed" {
		t.Fatalf("condition = %#v", condition)
	}

	body["numberOfRetries"] = 0
	body["exponentialBackOffValues"] = map[string]any{"minWait": 1, "maxWait": 5, "maxRetries": 0}
	if err := refreshCatalogRepoState(context.Background(), body, crud.Now()); err != nil {
		t.Fatalf("refreshCatalogRepoState maxRetries=0: %v", err)
	}
	if body["numberOfRetries"] != 0 || body["nextRetryAt"] != "" {
		t.Fatalf("maxRetries exceeded state = %#v", body)
	}
}

func TestCatalogRepoDueAndBackoffBounds(t *testing.T) {
	now := time.Now()
	if catalogRepoDue(map[string]any{"enabled": false, "generation": 2, "observedGeneration": 1}, now) {
		t.Fatal("disabled repo must not be due")
	}
	if !catalogRepoDue(map[string]any{"enabled": true, "generation": 2, "observedGeneration": 1}, now) {
		t.Fatal("observedGeneration < generation must be due immediately")
	}
	if catalogRepoDue(map[string]any{"enabled": true, "generation": 1, "observedGeneration": 1, "nextRetryAt": now.Add(time.Hour).UTC().Format(time.RFC3339)}, now) {
		t.Fatal("future nextRetryAt must not be due")
	}
	if !catalogRepoDue(map[string]any{"enabled": true, "generation": 1, "observedGeneration": 1, "lastSyncAt": now.Add(-2 * time.Hour).Format("2006-01-02 15:04:05"), "refreshInterval": 3600}, now) {
		t.Fatal("expired refreshInterval must be due")
	}
	for retries := 1; retries <= 5; retries++ {
		delay := catalogRepoBackoffDelay(retries, 5, 20)
		if delay < 5*time.Second || delay > 20*time.Second {
			t.Fatalf("retries=%d delay=%s out of bounds", retries, delay)
		}
	}
	if catalogRepoErrorCode(context.Canceled) != 0 {
		t.Fatal("unrelated error must not map to OCI status")
	}
}

func TestHelmProjectInitialRolesReady(t *testing.T) {
	if helmProjectInitialRolesReady([]map[string]any{{"type": "InitialRolesPopulated", "status": "False"}}) {
		t.Fatal("False condition must not be ready")
	}
	if !helmProjectInitialRolesReady([]map[string]any{{"type": "InitialRolesPopulated", "status": "True"}}) {
		t.Fatal("True condition must be ready")
	}
}
