package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	_ "github.com/go-sql-driver/mysql"
)

func TestProjectBindingCleanupTaskCapturesNamespaces(t *testing.T) {
	task, err := projectBindingCleanupTaskData(map[string]any{
		"projectId": float64(7), "clusterName": "prod", "name": "prtb-alice",
	}, []string{"team-b", "team-a", "team-a", "  "})
	if err != nil {
		t.Fatalf("projectBindingCleanupTaskData: %v", err)
	}
	if task["kind"] != "project" || task["sourceName"] != "prtb-alice" || task["clusterName"] != "prod" {
		t.Fatalf("task = %#v", task)
	}
	namespaces := task["namespaces"].([]string)
	if strings.Join(namespaces, ",") != "team-a,team-b" {
		t.Fatalf("namespaces = %v", namespaces)
	}
}

func TestOfflineBindingDeletePersistsIntentAndReconciles(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("KCLOUDE_E2E_MYSQL_DSN"))
	if dsn == "" {
		t.Skip("未设置 KCLOUDE_E2E_MYSQL_DSN，跳过离线 RBAC 清理集成测试")
	}
	conn, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatalf("open mysql: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := conn.Exec("DROP TABLE IF EXISTS `security_rbac_cleanup_tasks`"); err != nil {
		t.Fatalf("drop task table: %v", err)
	}
	ctx := context.Background()
	if err := ensureBindingCleanupTaskSchema(ctx, conn); err != nil {
		t.Fatalf("ensure schema: %v", err)
	}
	binding := map[string]any{
		"clusterName": "prod", "name": "crtb-alice", "roleTemplateName": "cluster-member", "userName": "alice",
	}
	t.Setenv("SVC_CLUSTER", "http://127.0.0.1:1")
	if err := queueClusterRoleTemplateBindingCleanup(ctx, conn, binding); err != nil {
		t.Fatalf("queue offline cleanup: %v", err)
	}
	var count int
	var raw []byte
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*), MAX(data) FROM `security_rbac_cleanup_tasks`").Scan(&count, &raw); err != nil {
		t.Fatalf("read task: %v", err)
	}
	if count != 1 {
		t.Fatalf("cleanup task count = %d, want 1", count)
	}
	task := map[string]any{}
	if err := json.Unmarshal(raw, &task); err != nil {
		t.Fatalf("decode task: %v", err)
	}
	if task["kind"] != "cluster" || task["sourceName"] != "crtb-alice" {
		t.Fatalf("task = %#v", task)
	}

	var deleteSeen bool
	clusterService := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/internal/k8s-proxy/prod/") {
			deleteSeen = true
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Success"}`))
	}))
	defer clusterService.Close()
	t.Setenv("SVC_CLUSTER", clusterService.URL)
	if err := reconcileBindingCleanupTasks(ctx, conn); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if !deleteSeen {
		t.Fatal("reconcile did not call downstream Kubernetes delete")
	}
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM `security_rbac_cleanup_tasks`").Scan(&count); err != nil {
		t.Fatalf("count after reconcile: %v", err)
	}
	if count != 0 {
		t.Fatalf("cleanup task count after reconcile = %d, want 0", count)
	}
}
