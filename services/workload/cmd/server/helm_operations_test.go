package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"kcloude/kcloude-common/middleware"
)

func TestPrepareHelmOperationCreateNormalizesInstallAndHidesValues(t *testing.T) {
	ctx := middleware.WithIdentityGroups(context.Background(), "alice", []string{"developer"}, []string{"team-a"})
	body := map[string]any{
		"action":      "INSTALL",
		"release":     "demo",
		"namespace":   "team-a",
		"cluster":     "local",
		"repo":        "catalog-a",
		"chart":       "demo",
		"version":     "1.0.0",
		"values":      "replicaCount: 2\n",
		"description": "install demo",
	}
	if err := prepareHelmOperationCreate(ctx, body); err != nil {
		t.Fatalf("prepareHelmOperationCreate: %v", err)
	}
	name := mapString(body, "name", "")
	if !strings.HasPrefix(name, "helm-op-") {
		t.Fatalf("operation name = %q", name)
	}
	if body["action"] != "install" || body["status"] != "Pending" || body["progress"] != 0 {
		t.Fatalf("normalized operation = %#v", body)
	}
	if body["actor"] != "alice" || body["release"] != "demo" || body["cluster"] != "local" {
		t.Fatalf("operation identity/target = %#v", body)
	}
	if _, leaked := body["values"]; leaked {
		t.Fatal("values must be stored inside hidden payload")
	}
	payload, ok := body["payload"].(map[string]any)
	if !ok || mapString(payload, "values", "") == "" {
		t.Fatalf("payload = %#v", body["payload"])
	}
	view := helmOperationPublicView(body)
	for _, hidden := range []string{"payload", "roles", "groups"} {
		if _, leaked := view[hidden]; leaked {
			t.Errorf("public operation view leaked %s: %#v", hidden, view)
		}
	}
}

func TestPrepareHelmOperationCreateRejectsInvalidRequests(t *testing.T) {
	ctx := middleware.WithIdentity(context.Background(), "alice", []string{"developer"})
	for _, body := range []map[string]any{
		{"action": "install", "cluster": "local", "namespace": "kube-system", "repo": "r", "chart": "c"},
		{"action": "upgrade", "release": "demo", "cluster": "local", "namespace": "default"},
		{"action": "install", "release": "demo", "cluster": "local", "namespace": "default"},
	} {
		if err := prepareHelmOperationCreate(ctx, body); err == nil {
			t.Errorf("prepareHelmOperationCreate(%#v) should fail", body)
		}
	}
}

func TestPrepareHelmOperationCreateAllowsAutoReleaseNameAndMultiCharts(t *testing.T) {
	ctx := middleware.WithIdentity(context.Background(), "alice", []string{"developer"})
	body := map[string]any{
		"action": "install", "cluster": "local", "namespace": "team-a",
		"charts": []any{
			map[string]any{"repo": "catalog-a", "chartName": "crds", "version": "1.0.0"},
			map[string]any{"repo": "catalog-a", "chartName": "app", "version": "2.0.0", "releaseName": "demo", "annotations": map[string]any{"example.com/key": "value"}, "labels": map[string]any{"example.com/label": "yes"}},
		},
		"timeout": "2m", "wait": true, "noHooks": true, "disableOpenAPIValidation": true,
	}
	if err := prepareHelmOperationCreate(ctx, body); err != nil {
		t.Fatalf("prepareHelmOperationCreate: %v", err)
	}
	payload, _ := body["payload"].(map[string]any)
	charts, _ := payload["charts"].([]map[string]any)
	if len(charts) != 2 || charts[0]["releaseName"] != "" || charts[1]["releaseName"] != "demo" {
		t.Fatalf("charts = %#v", charts)
	}
	if payload["wait"] != true || payload["noHooks"] != true || payload["disableOpenAPIValidation"] != true {
		t.Fatalf("options = %#v", payload)
	}
	labels, _ := charts[1]["labels"].(map[string]string)
	if labels["example.com/label"] != "yes" {
		t.Fatalf("labels = %#v", charts[1]["labels"])
	}
	merged := helmReleaseLabelsWithChart("catalog-a", charts[1])
	if merged["catalog.cattle.io/cluster-repo-name"] != "catalog-a" || merged["example.com/label"] != "yes" {
		t.Fatalf("merged labels = %#v", merged)
	}
}

func TestHelmOperationHistoryIsImmutable(t *testing.T) {
	if err := helmOperationBeforeUpdate(context.Background(), 1, map[string]any{}, map[string]any{}); err == nil {
		t.Fatal("Helm operations must not be editable")
	}
	if err := helmOperationBeforeDelete(context.Background(), map[string]any{}); err == nil {
		t.Fatal("Helm operations must not be deleted through generic API")
	}
}

func TestHelmOperationHeartbeatStale(t *testing.T) {
	if !helmOperationHeartbeatStale("") {
		t.Fatal("空心跳应视为失联")
	}
	if !helmOperationHeartbeatStale(time.Now().Add(-3 * time.Minute).Format(time.RFC3339)) {
		t.Fatal("超过 2 分钟心跳应视为失联")
	}
	if helmOperationHeartbeatStale(time.Now().Format(time.RFC3339)) {
		t.Fatal("新鲜心跳不应视为失联")
	}
	if helmOperationHeartbeatStale(time.Now().Format("2006-01-02 15:04:05")) {
		t.Fatal("crud.Now 格式的新鲜心跳不应视为失联")
	}
}
