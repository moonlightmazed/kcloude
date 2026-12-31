package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBootstrapRegisterAndPlanFlow(t *testing.T) {
	var gotRegister map[string]any
	var gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/provisioning/register":
			_ = json.NewDecoder(r.Body).Decode(&gotRegister)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "message": "ok",
				"data": map[string]any{
					"nodeId": 7, "nodeToken": "np_nodecredential", "clusterName": "demo", "role": "server",
					"plan": map[string]any{"spec": map[string]any{"install": map[string]any{"script": "echo install"}}},
				},
			})
		case "/v1/provisioning/plan":
			gotAuth = r.Header.Get("Authorization")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "data": map[string]any{
					"generation": 3, "appliedGeneration": 1,
					"plan": map[string]any{"spec": map[string]any{"install": map[string]any{"script": "echo upgrade"}}},
				},
			})
		case "/v1/provisioning/plan/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "message": "ok"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	cfg := nodeBootstrapConfig{
		ServerURL: "ws" + strings.TrimPrefix(server.URL, "http"),
		Token:     "npt_bootstrap", Role: "server", NodeName: "node-1", Hostname: "node-1", IP: "10.0.0.5",
	}
	registered, err := registerBootstrapNode(context.Background(), server.Client(), cfg)
	if err != nil {
		t.Fatalf("registerBootstrapNode: %v", err)
	}
	if registered.NodeID != 7 || registered.NodeToken != "np_nodecredential" {
		t.Fatalf("registered = %#v", registered)
	}
	if gotRegister["token"] != "npt_bootstrap" || gotRegister["role"] != "server" || gotRegister["internalIP"] != "10.0.0.5" {
		t.Fatalf("register body = %#v", gotRegister)
	}
	plan, generation, applied, err := fetchBootstrapPlan(context.Background(), server.Client(), cfg.ServerURL, registered.NodeID, registered.NodeToken)
	if err != nil {
		t.Fatalf("fetchBootstrapPlan: %v", err)
	}
	if gotAuth != "Bearer np_nodecredential" || generation != 3 || applied != 1 || plan == nil {
		t.Fatalf("plan=%v generation=%d applied=%d auth=%q", plan, generation, applied, gotAuth)
	}
	if err := reportBootstrapPlanStatus(context.Background(), server.Client(), cfg.ServerURL, registered.NodeID, registered.NodeToken, 3, "Active", "v1.32.5+k3s1", "ok"); err != nil {
		t.Fatalf("reportBootstrapPlanStatus: %v", err)
	}
}

func TestBootstrapApplyWritesFilesAndRunsCommand(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	plan := map[string]any{
		"spec": map[string]any{
			"files":   []any{map[string]any{"path": path, "content": "token: test\n"}},
			"install": map[string]any{"script": "echo install"},
		},
	}
	var ran string
	err := applyBootstrapPlan(context.Background(), plan, false, func(ctx context.Context, command string) error {
		ran = command
		return nil
	})
	if err != nil {
		t.Fatalf("applyBootstrapPlan: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != "token: test\n" {
		t.Fatalf("written file = %q err=%v", raw, err)
	}
	if ran != "echo install" {
		t.Fatalf("ran = %q", ran)
	}
	waiting := map[string]any{"spec": map[string]any{"waiting": true, "install": map[string]any{"script": "echo"}}}
	if err := applyBootstrapPlan(context.Background(), waiting, false, nil); err == nil {
		t.Fatal("waiting Plan 不应执行")
	}
}

func TestBootstrapConfigRequiresServerURL(t *testing.T) {
	t.Setenv("KCLOUDE_SERVER_URL", "")
	t.Setenv("KCLOUDE_NODE_BOOTSTRAP_TOKEN", "npt_token")
	if _, err := loadNodeBootstrapConfig(); err == nil {
		t.Fatal("缺少服务地址应报错")
	}
	t.Setenv("KCLOUDE_SERVER_URL", "ws://127.0.0.1:8080")
	t.Setenv("KCLOUDE_NODE_NAME", "node-a")
	t.Setenv("KCLOUDE_NODE_ROLE", "worker")
	cfg, err := loadNodeBootstrapConfig()
	if err != nil {
		t.Fatalf("loadNodeBootstrapConfig: %v", err)
	}
	if cfg.NodeName != "node-a" || cfg.Role != "worker" {
		t.Fatalf("cfg = %#v", cfg)
	}
	base, err := httpBaseFromServerURL(cfg.ServerURL)
	if err != nil || base != "http://127.0.0.1:8080" {
		t.Fatalf("base = %q err=%v", base, err)
	}
}

func TestBootstrapApplyOperationsAndReports(t *testing.T) {
	plan := map[string]any{
		"spec": map[string]any{
			"install": map[string]any{"script": "echo install", "apply": false},
			"operations": []any{
				map[string]any{"type": "etcd-snapshot", "generation": 2, "command": "k3s etcd-snapshot --name snap"},
				map[string]any{"type": "rotate-certificates", "generation": 1, "command": "k3s certificate rotate"},
			},
		},
	}
	var commands []string
	err := applyBootstrapPlan(context.Background(), plan, false, func(ctx context.Context, command string) error {
		commands = append(commands, command)
		return nil
	})
	if err != nil {
		t.Fatalf("applyBootstrapPlan: %v", err)
	}
	if len(commands) != 2 || commands[0] != "k3s etcd-snapshot --name snap" || commands[1] != "k3s certificate rotate" {
		t.Fatalf("commands = %#v", commands)
	}
	reports := planOperationReports(plan)
	if reports["etcdSnapshotGeneration"] != 2 || reports["certificateRotationGeneration"] != 1 {
		t.Fatalf("reports = %#v", reports)
	}
	var got map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
	}))
	defer server.Close()
	cfg := nodeBootstrapConfig{ServerURL: "http://" + strings.TrimPrefix(server.URL, "http://")}
	if err := reportBootstrapPlanStatus(context.Background(), server.Client(), cfg.ServerURL, 7, "token", 3, "Active", "v1.32.5+k3s1", "ok", reports); err != nil {
		t.Fatalf("report: %v", err)
	}
	if got["etcdSnapshotGeneration"] != float64(2) || got["certificateRotationGeneration"] != float64(1) {
		t.Fatalf("reported = %#v", got)
	}
}
