package main

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/middleware"
)

var opsIDPattern = regexp.MustCompile(`^OPS-[0-9]{8}-[0-9]{6}-[0-9a-f]{8}$`)

func opsResource(t *testing.T) *crud.Resource {
	t.Helper()
	for _, r := range resources {
		if r.Name == "ops" {
			return r
		}
	}
	t.Fatal("未找到 ops 资源定义")
	return nil
}

// 运维记录的唯一键是 (目标集群, 编号)。登记表单不传编号，编号必须由服务端生成且互不相同，
// 否则同一集群的第二条记录会因唯一键都是“<集群>/”而创建失败。
func TestOpsBeforeCreateGeneratesUniqueID(t *testing.T) {
	r := opsResource(t)
	ctx := middleware.WithIdentity(context.Background(), "alice", nil)

	ids := map[string]bool{}
	for i := 0; i < 50; i++ {
		body := map[string]any{"type": "节点维护", "target": "prod"}
		if err := r.BeforeCreate(ctx, body); err != nil {
			t.Fatalf("BeforeCreate 返回错误: %v", err)
		}
		id, _ := body["id"].(string)
		if !opsIDPattern.MatchString(id) {
			t.Fatalf("生成的编号 %q 不符合 OPS-日期-时间-随机后缀 的格式", id)
		}
		if ids[id] {
			t.Fatalf("编号 %q 重复生成，第二条记录会撞唯一键", id)
		}
		ids[id] = true
	}
}

func TestOpsBeforeCreateFillsDefaultsAndKeepsCustomID(t *testing.T) {
	r := opsResource(t)
	ctx := middleware.WithIdentity(context.Background(), "alice", nil)

	body := map[string]any{"id": " OPS-7 ", "target": "prod"}
	if err := r.BeforeCreate(ctx, body); err != nil {
		t.Fatalf("BeforeCreate 返回错误: %v", err)
	}
	if got := crud.TextField(body, "id"); got != "OPS-7" {
		t.Fatalf("用户自带的编号应保留，得到 %q", got)
	}

	filled := map[string]any{"target": "prod"}
	if err := r.BeforeCreate(ctx, filled); err != nil {
		t.Fatalf("BeforeCreate 返回错误: %v", err)
	}
	for key, want := range map[string]string{"type": "其他", "status": "成功", "operator": "alice"} {
		if got := crud.TextField(filled, key); got != want {
			t.Errorf("缺省字段 %s 应补为 %q，得到 %q", key, want, got)
		}
	}
	if crud.TextField(filled, "startedAt") == "" {
		t.Error("未填写开始时间时应补为当前时间")
	}
}

func TestNodeActionClientsUsesCallerIdentityForAllUsers(t *testing.T) {
	dir := t.TempDir()
	kubeconfig := filepath.Join(dir, "config")
	if err := os.WriteFile(kubeconfig, []byte(`apiVersion: v1
kind: Config
current-context: orbstack
clusters:
- name: orbstack
  cluster:
    server: https://127.0.0.1:6443
contexts:
- name: orbstack
  context:
    cluster: orbstack
    user: orbstack
users:
- name: orbstack
  user:
    token: test
`), 0o600); err != nil {
		t.Fatalf("write test kubeconfig: %v", err)
	}
	t.Setenv("KUBECONFIG_ALLOW_LOCAL", "1")
	t.Setenv("KUBECONFIG", kubeconfig)
	t.Setenv("SVC_CLUSTER", "http://127.0.0.1:1")
	action := &crud.ActionContext{Current: map[string]any{
		"name":    "orbstack",
		"cluster": "orbstack",
	}}

	userCtx := middleware.WithIdentityGroups(context.Background(), "alice", nil, []string{"github:ops"})
	name, cluster, clients, err := nodeActionClients(userCtx, action)
	if err != nil {
		t.Fatalf("nodeActionClients for user failed: %v", err)
	}
	if name != "orbstack" || cluster != "orbstack" {
		t.Fatalf("target = %q/%q, want orbstack/orbstack", cluster, name)
	}
	if got := clients.RestConfig.Impersonate.UserName; got != "alice" {
		t.Fatalf("impersonated user = %q, want alice", got)
	}
	groups := clients.RestConfig.Impersonate.Groups
	if len(groups) != 2 || groups[0] != "system:authenticated" || groups[1] != "github:ops" {
		t.Fatalf("impersonated groups = %v, want [system:authenticated github:ops]", groups)
	}

	adminCtx := middleware.WithIdentity(context.Background(), "root", []string{"platform-admin"})
	_, _, adminClients, err := nodeActionClients(adminCtx, action)
	if err != nil {
		t.Fatalf("nodeActionClients for admin failed: %v", err)
	}
	if got := adminClients.RestConfig.Impersonate.UserName; got != "root" {
		t.Fatalf("admin impersonated user = %q, want root", got)
	}
	if groups := adminClients.RestConfig.Impersonate.Groups; len(groups) != 1 || groups[0] != "system:authenticated" {
		t.Fatalf("admin impersonated groups = %v, want [system:authenticated]", groups)
	}
}
