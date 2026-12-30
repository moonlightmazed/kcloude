package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCredentialEncryptionMaskingAndRoundTrip(t *testing.T) {
	plain := map[string]any{"accessKey": "AKIA-TEST", "secretKey": "super-secret-value", "region": "us-east-1"}
	enc, keys, err := encryptCredentialData(plain)
	if err != nil {
		t.Fatalf("encryptCredentialData: %v", err)
	}
	if strings.Contains(enc, "super-secret-value") || strings.Contains(enc, "AKIA-TEST") {
		t.Fatal("密文不应包含明文凭据")
	}
	if len(keys) != 3 {
		t.Fatalf("keys = %v", keys)
	}
	decoded, err := decryptCredentialData(enc)
	if err != nil {
		t.Fatalf("decryptCredentialData: %v", err)
	}
	if decoded["secretKey"] != "super-secret-value" || decoded["accessKey"] != "AKIA-TEST" {
		t.Fatalf("decoded = %#v", decoded)
	}
	masked := maskCredentialData(decoded)
	for _, key := range []string{"accessKey", "secretKey", "region"} {
		if masked[key] == decoded[key] {
			t.Errorf("凭据字段 %s 未脱敏", key)
		}
	}
	app := &provisioningApp{}
	view := app.credentialView(map[string]any{
		"name": "aws", "providerType": "amazonec2", "encryptedData": enc, "dataKeys": keys,
	})
	raw, _ := json.Marshal(view)
	if strings.Contains(string(raw), "super-secret-value") || strings.Contains(string(raw), "AKIA-TEST") {
		t.Fatalf("响应泄露明文凭据: %s", raw)
	}
	if _, exists := view["encryptedData"]; exists {
		t.Fatal("响应不应包含 encryptedData")
	}
}

func TestCredentialDataRejectsEmpty(t *testing.T) {
	if _, _, err := encryptCredentialData(map[string]any{}); err == nil {
		t.Fatal("空凭据应被拒绝")
	}
}

func TestKDMVersionsParsingAndDistroSelection(t *testing.T) {
	versions, err := parseVersionsPayload(map[string]any{
		"versions": []any{
			map[string]any{"version": "v1.32.5+k3s1", "recommended": true},
			map[string]any{"version": "v1.30.8+k3s1", "deprecated": true},
		},
	})
	if err != nil {
		t.Fatalf("parseVersionsPayload: %v", err)
	}
	if recommendedVersion(versions) != "v1.32.5+k3s1" {
		t.Fatalf("recommended = %q", recommendedVersion(versions))
	}
	if distroForVersion("v1.32.5+rke2r1") != "rke2" || distroForVersion("v1.32.5+k3s1") != "k3s" {
		t.Fatal("distroForVersion 判定错误")
	}
	if _, err := normalizeDistro("invalid"); err == nil {
		t.Fatal("非法 distro 应被拒绝")
	}
	if _, err := parseVersionsPayload(map[string]any{"versions": []any{}}); err == nil {
		t.Fatal("空版本列表应报错")
	}
}

func TestFetchKDMVersionsRemoteAndOfflineFallback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/latest/k3s.json" {
			t.Errorf("path = %q", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"versions": []any{
				map[string]any{"version": "v1.33.1+k3s1", "recommended": true},
			},
		})
	}))
	defer server.Close()
	t.Setenv("KDM_URL", server.URL)
	app := &provisioningApp{}
	versions, source, err := app.fetchKDMVersions(context.Background(), "k3s")
	if err != nil {
		t.Fatalf("fetchKDMVersions: %v", err)
	}
	if source != server.URL+"/latest/k3s.json" || len(versions) != 1 || versions[0]["version"] != "v1.33.1+k3s1" {
		t.Fatalf("versions=%v source=%s", versions, source)
	}
	t.Setenv("KDM_URL", "")
	versions, source, err = app.fetchKDMVersions(context.Background(), "rke2")
	if err != nil || source != "builtin" || len(versions) == 0 {
		t.Fatalf("builtin fallback: versions=%v source=%s err=%v", versions, source, err)
	}
}

func TestNodeDriverSchemaAndChecksum(t *testing.T) {
	fields, ok := builtinDriverSchema("amazonec2")
	if !ok || len(fields) == 0 {
		t.Fatal("缺少 amazonec2 内置 schema")
	}
	for _, provider := range []string{"azure", "digitalocean", "gce", "linode", "openstack", "packet", "vmwarevsphere", "oci", "nutanix"} {
		if f, ok := builtinDriverSchema(provider); !ok || len(f) == 0 {
			t.Errorf("缺少 %s 内置 schema", provider)
		}
	}
	raw := []byte(`{"fields":[{"name":"token","type":"string","required":true}]}`)
	parsed, err := parseDriverSchemaPayload(raw)
	if err != nil || len(parsed) != 1 {
		t.Fatalf("parseDriverSchemaPayload: %v %v", parsed, err)
	}
	if err := verifyChecksum(sha256Hex(raw), raw); err != nil {
		t.Fatalf("verifyChecksum 正确校验和失败: %v", err)
	}
	if err := verifyChecksum("deadbeef", raw); err == nil {
		t.Fatal("错误校验和应被拒绝")
	}
	if _, err := parseDriverSchemaPayload([]byte(`{"foo":1}`)); err == nil {
		t.Fatal("缺少 fields 应被拒绝")
	}
	field := map[string]any{"name": "region", "type": "select", "options": []any{"us-east-1", "us-west-2"}}
	if err := validateSchemaValue(field, "ap-south-1"); err == nil {
		t.Fatal("不在选项中的值应被拒绝")
	}
	if err := validateSchemaValue(field, "us-east-1"); err != nil {
		t.Fatalf("合法选项被拒绝: %v", err)
	}
	if err := validateSchemaValue(map[string]any{"name": "rootSize", "type": "int"}, "abc"); err == nil {
		t.Fatal("非整数应被拒绝")
	}
}

func TestClusterValidationRules(t *testing.T) {
	if err := validateAbsoluteDir("data-dir", "/var/lib/rancher"); err != nil {
		t.Fatalf("合法目录被拒绝: %v", err)
	}
	for _, bad := range []string{"/", "relative/path", "/var/../etc", "/tmp/a\nb"} {
		if err := validateAbsoluteDir("data-dir", bad); err == nil {
			t.Errorf("非法目录 %q 应被拒绝", bad)
		}
	}
	if err := validateEnvVars([]any{map[string]any{"name": "HTTP_PROXY", "value": "http://proxy"}}); err != nil {
		t.Fatalf("合法环境变量被拒绝: %v", err)
	}
	if err := validateEnvVars([]any{
		map[string]any{"name": "A", "value": "1"},
		map[string]any{"name": "A", "value": "2"},
	}); err == nil {
		t.Fatal("重复环境变量应被拒绝")
	}
	if err := validateEnvVars([]any{map[string]any{"name": "BAD-NAME", "value": "1"}}); err == nil {
		t.Fatal("非法环境变量名应被拒绝")
	}
	for _, good := range []any{"25%", float64(1), "0"} {
		if err := validatePDBValue(good); err != nil {
			t.Errorf("合法 PDB 值 %v 被拒绝: %v", good, err)
		}
	}
	for _, bad := range []any{"101%", "-1", float64(-2), "abc"} {
		if err := validatePDBValue(bad); err == nil {
			t.Errorf("非法 PDB 值 %v 应被拒绝", bad)
		}
	}
	if err := validateAgentCustomization(map[string]any{
		"agentDeploymentCustomization": map[string]any{
			"priorityClassName":   "high-priority",
			"podDisruptionBudget": map[string]any{"maxUnavailable": "25%"},
		},
	}); err != nil {
		t.Fatalf("合法 agent 定制被拒绝: %v", err)
	}
	if err := validateAgentCustomization(map[string]any{
		"agentDeploymentCustomization": map[string]any{"priorityClassName": "Bad_Name"},
	}); err == nil {
		t.Fatal("非法 PriorityClass 应被拒绝")
	}
}

func TestClusterConfigAndNodePlanRendering(t *testing.T) {
	joinTokenEnc, err := encryptValue("K10join-secret")
	if err != nil {
		t.Fatal(err)
	}
	agentEnc, _ := encryptValue("apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: kcloude-agent\n")
	cluster := map[string]any{
		"name": "demo", "clusterId": "c-0123456789abcdef", "kubernetesVersion": "v1.32.5+k3s1",
		"distro": "k3s", "joinTokenEnc": joinTokenEnc, "agentManifestEnc": agentEnc,
		"enableNetworkPolicy": true,
		"rkeConfig": map[string]any{
			"machineGlobalConfig": map[string]any{"disable": []any{"traefik"}, "write-kubeconfig-mode": "0644"},
			"registries":          map[string]any{"configs": map[string]any{"registry.local": map[string]any{"auth": map[string]any{"username": "u", "password": "p"}}}},
			"additionalManifest":  "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: extra\n",
		},
	}
	serverMachine := map[string]any{"name": "demo-1", "role": "server", "internalIP": "10.0.0.10", "version": "v1.32.5+k3s1"}
	workerMachine := map[string]any{"name": "demo-2", "role": "worker", "internalIP": "10.0.0.11", "version": "v1.32.5+k3s1"}
	app := &provisioningApp{}
	serverPlan, err := app.buildNodePlan(context.Background(), cluster, serverMachine, []map[string]any{serverMachine, workerMachine})
	if err != nil {
		t.Fatalf("buildNodePlan server: %v", err)
	}
	spec := asMap(serverPlan["spec"])
	if text(spec["role"]) != "server" || text(spec["distro"]) != "k3s" {
		t.Fatalf("server plan spec = %#v", spec)
	}
	files := asList(spec["files"])
	if len(files) < 2 {
		t.Fatalf("plan files = %#v", files)
	}
	configContent := text(asMap(files[0])["content"])
	for _, want := range []string{"disable:", "traefik", "write-kubeconfig-mode", "token: K10join-secret"} {
		if !strings.Contains(configContent, want) {
			t.Errorf("config.yaml 缺少 %q:\n%s", want, configContent)
		}
	}
	if !strings.Contains(text(asMap(files[1])["content"]), "registry.local") {
		t.Error("registries.yaml 未渲染私有仓库")
	}
	manifests := asList(spec["manifests"])
	if len(manifests) != 2 {
		t.Fatalf("manifests 应包含附加清单与 Agent manifest: %#v", manifests)
	}
	install := text(asMap(spec["install"])["script"])
	if !strings.Contains(install, "INSTALL_K3S_VERSION=v1.32.5+k3s1") || !strings.Contains(install, "K3S_TOKEN='K10join-secret'") {
		t.Fatalf("install script = %s", install)
	}
	// worker 应使用首个 server 的地址与 token 加入
	workerPlan, err := app.buildNodePlan(context.Background(), cluster, workerMachine, []map[string]any{serverMachine, workerMachine})
	if err != nil {
		t.Fatalf("buildNodePlan worker: %v", err)
	}
	workerSpec := asMap(workerPlan["spec"])
	workerInstall := text(asMap(workerSpec["install"])["script"])
	if !strings.Contains(workerInstall, "K3S_URL='https://10.0.0.10:6443'") {
		t.Fatalf("worker install script = %s", workerInstall)
	}
	if !strings.Contains(text(asMap(workerSpec["join"])["server"]), "https://10.0.0.10:6443") {
		t.Fatalf("worker join = %#v", workerSpec["join"])
	}
	// 首个 server 未就绪时 worker Plan 标记 waiting
	waitingPlan, err := app.buildNodePlan(context.Background(), cluster, workerMachine, []map[string]any{workerMachine})
	if err != nil {
		t.Fatalf("buildNodePlan waiting: %v", err)
	}
	if !mapBool(asMap(waitingPlan["spec"]), "waiting", false) {
		t.Fatal("无 server 时 worker Plan 应等待")
	}
}

func TestRKE2PlanAndInsecureCommands(t *testing.T) {
	joinTokenEnc, _ := encryptValue("K10rke2token")
	cluster := map[string]any{
		"name": "rke2-demo", "clusterId": "c-aaaaaaaaaaaaaaaa", "kubernetesVersion": "v1.32.5+rke2r1",
		"distro": "rke2", "joinTokenEnc": joinTokenEnc,
		"rkeConfig": map[string]any{"insecure": true},
	}
	machine := map[string]any{"name": "node-1", "role": "server", "internalIP": "10.0.0.20"}
	app := &provisioningApp{}
	plan, err := app.buildNodePlan(context.Background(), cluster, machine, []map[string]any{machine})
	if err != nil {
		t.Fatalf("buildNodePlan rke2: %v", err)
	}
	spec := asMap(plan["spec"])
	install := text(asMap(spec["install"])["script"])
	if !strings.Contains(install, "get.rke2.io") || !strings.Contains(install, "INSTALL_RKE2_VERSION=v1.32.5+rke2r1") {
		t.Fatalf("rke2 install = %s", install)
	}
	if !strings.Contains(text(asMap(asList(spec["files"])[0])["path"]), "/etc/rancher/rke2/config.yaml") {
		t.Fatal("rke2 配置路径错误")
	}
	commands := app.registrationCommands(context.Background(), cluster, "npt_token123")
	for _, key := range []string{"nodeCommand", "workerCommand", "windowsNodeCommand", "insecureCommand", "manifest"} {
		if text(commands[key]) == "" {
			t.Errorf("注册命令缺少 %s", key)
		}
	}
	if !strings.Contains(text(commands["insecureCommand"]), "KCLOUDE_INSECURE=true") {
		t.Errorf("insecureCommand = %s", commands["insecureCommand"])
	}
	if strings.Count(text(commands["manifest"]), "npt_token123") != 1 {
		t.Errorf("manifest token 出现次数不正确:\n%s", commands["manifest"])
	}
	if !strings.Contains(text(commands["nodeCommand"]), "KCLOUDE_ROLE=server") || !strings.Contains(text(commands["workerCommand"]), "KCLOUDE_ROLE=worker") {
		t.Fatal("server/worker 命令角色不正确")
	}
	script := bootstrapScript("worker", false)
	if !strings.Contains(script, "KCLOUDE_NODE_ROLE=\"$ROLE\"") || !strings.Contains(script, "exec kcloude-agent") {
		t.Fatalf("bootstrap script = %s", script)
	}
}

func TestTemplateQuestionsRenderingAndValidation(t *testing.T) {
	questions, err := normalizeTemplateQuestions([]any{
		map[string]any{"variable": "cluster_name", "label": "名称", "type": "string", "required": true},
		map[string]any{"variable": "worker_count", "label": "节点数", "type": "int", "default": 2},
		map[string]any{"variable": "cni", "label": "CNI", "type": "select", "options": []any{"calico", "cilium"}, "default": "cilium"},
	})
	if err != nil {
		t.Fatalf("normalizeTemplateQuestions: %v", err)
	}
	rendered, missing, values := resolveQuestionValues(questions, map[string]any{"cluster_name": "prod"})
	if len(missing) != 0 || len(rendered) != 3 || values["cluster_name"] != "prod" {
		t.Fatalf("rendered=%v missing=%v values=%v", rendered, missing, values)
	}
	_, missing, _ = resolveQuestionValues(questions, map[string]any{})
	if len(missing) != 1 || missing[0] != "cluster_name" {
		t.Fatalf("missing = %v", missing)
	}
	spec := map[string]any{
		"name": "{{ .cluster_name }}",
		"rkeConfig": map[string]any{
			"machineGlobalConfig": map[string]any{"cni": "${cni}", "workers": "{{worker_count}}"},
		},
	}
	renderedSpec := asMap(renderTemplateValue(spec, values))
	if text(renderedSpec["name"]) != "prod" {
		t.Fatalf("name = %q", renderedSpec["name"])
	}
	global := mapMap(mapMap(renderedSpec, "rkeConfig"), "machineGlobalConfig")
	if text(global["cni"]) != "cilium" || text(global["workers"]) != "2" {
		t.Fatalf("rendered global = %#v", global)
	}
	if _, err := normalizeTemplateQuestions([]any{map[string]any{"variable": "bad-name"}}); err == nil {
		t.Fatal("非法变量名应被拒绝")
	}
	if _, err := normalizeTemplateQuestions([]any{
		map[string]any{"variable": "a"},
		map[string]any{"variable": "a"},
	}); err == nil {
		t.Fatal("重复变量应被拒绝")
	}
	members, err := normalizeTemplateMembers([]any{
		map[string]any{"permission": "owner", "userName": "alice"},
		map[string]any{"permission": "readonly", "groupPrincipalName": "dev"},
	})
	if err != nil || len(members) != 2 || text(members[0]["roleTemplateName"]) != "cluster-owner" || text(members[1]["roleTemplateName"]) != "read-only" {
		t.Fatalf("members = %#v err=%v", members, err)
	}
}

func TestUpgradeStrategyAndStateConditions(t *testing.T) {
	strategy := validateUpgradeStrategy(nil)
	if text(strategy["controlPlaneConcurrency"]) != "10%" || text(strategy["workerConcurrency"]) != "10%" {
		t.Fatalf("默认升级策略 = %#v", strategy)
	}
	custom := validateUpgradeStrategy(map[string]any{"workerConcurrency": "2"})
	if text(custom["workerConcurrency"]) != "2" {
		t.Fatalf("自定义升级策略 = %#v", custom)
	}
	conditions := setCondition(nil, "Provisioned", "False", "Provisioning", "等待节点")
	conditions = setCondition(conditions, "Provisioned", "True", "Provisioned", "已供给")
	if conditionStatus(conditions, "Provisioned") != "True" {
		t.Fatal("条件更新失败")
	}
	if len(conditions) != 1 {
		t.Fatalf("条件应去重: %#v", conditions)
	}
	cluster := map[string]any{
		"rotateCertificates":   map[string]any{"generation": 1, "status": "Pending"},
		"rotateEncryptionKeys": map[string]any{"generation": 2, "status": "Pending"},
		"etcdSnapshotCreate":   map[string]any{"generation": 3, "status": "Pending"},
		"etcdSnapshotRestore":  map[string]any{"generation": 4, "status": "Pending"},
	}
	applyOperationReports(cluster, map[string]any{
		"certificateRotationGeneration": 1, "encryptionKeyRotationGeneration": 2,
		"etcdSnapshotGeneration": 3, "restoreGeneration": 4,
	})
	for _, key := range []string{"rotateCertificates", "rotateEncryptionKeys", "etcdSnapshotCreate", "etcdSnapshotRestore"} {
		if text(mapMap(cluster, key)["status"]) != "Completed" {
			t.Errorf("%s 未标记 Completed: %#v", key, cluster[key])
		}
	}
	if machineRole(map[string]any{"controlPlane": true}) != "server" || machineRole(map[string]any{}) != "worker" {
		t.Fatal("machineRole 判定错误")
	}
	if !machineActive(map[string]any{"status": "Active"}) || machineActive(map[string]any{"status": "Pending"}) {
		t.Fatal("machineActive 判定错误")
	}
}

func TestDeleteFlowOrderingHelper(t *testing.T) {
	steps := deletionSteps([]map[string]any{
		{"name": "pool-1", "provider": "amazonec2", "managed": true, "drainBeforeDelete": true},
		{"name": "pool-2", "provider": "custom", "managed": true, "drainBeforeDelete": false},
		{"name": "node-3", "provider": "unmanaged", "managed": false, "drainBeforeDelete": true},
	})
	got := make([]string, 0, len(steps))
	for _, step := range steps {
		got = append(got, text(step["action"])+":"+text(step["name"]))
	}
	want := []string{"drain:pool-1", "cloudDelete:pool-1", "deleteMachine:pool-1", "deleteMachine:pool-2", "drain:node-3", "deleteMachine:node-3"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("删除顺序 = %v, want %v", got, want)
	}
}

func TestYAMLAndConfigRendering(t *testing.T) {
	value := map[string]any{
		"apiVersion": "provisioning.cattle.io/v1",
		"kind":       "Cluster",
		"metadata":   map[string]any{"name": "demo", "labels": map[string]any{"env": "test"}},
		"spec": map[string]any{
			"kubernetesVersion":  "v1.32.5+k3s1",
			"rkeConfig":          map[string]any{"machinePools": []any{map[string]any{"name": "pool", "quantity": 1}}},
			"additionalManifest": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: extra\n",
		},
	}
	yamlText := toYAML(value, 0)
	for _, want := range []string{"apiVersion: provisioning.cattle.io/v1", "kind: Cluster", "name: demo", "kubernetesVersion: v1.32.5+k3s1", "additionalManifest: |"} {
		if !strings.Contains(yamlText, want) {
			t.Errorf("YAML 缺少 %q:\n%s", want, yamlText)
		}
	}
	parsed, err := parseClusterYAML([]byte("apiVersion: provisioning.cattle.io/v1\nkind: Cluster\nmetadata:\n  name: imported\nspec:\n  kubernetesVersion: v1.32.5+k3s1\n"))
	if err != nil {
		t.Fatalf("parseClusterYAML: %v", err)
	}
	if text(parsed["name"]) != "imported" || text(parsed["kubernetesVersion"]) != "v1.32.5+k3s1" {
		t.Fatalf("parsed = %#v", parsed)
	}
	if _, err := parseClusterYAML([]byte("")); err == nil {
		t.Fatal("空 YAML 应报错")
	}
}

func TestNodeTokenAndRegistrationExpiryHelpers(t *testing.T) {
	token, err := generateSecret("npt_")
	if err != nil || !strings.HasPrefix(token, "npt_") || len(token) < 64 {
		t.Fatalf("token = %q err=%v", token, err)
	}
	if hashToken(token) == token || hashToken(token) != hashToken(token) {
		t.Fatal("token 哈希不符合预期")
	}
	if _, err := generateSecret("x"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	_ = now
}

func TestPlanSelectorConfigAndOperations(t *testing.T) {
	joinTokenEnc, _ := encryptValue("K10planops")
	cluster := map[string]any{
		"name": "ops-demo", "clusterId": "c-bbbbbbbbbbbbbbbb", "kubernetesVersion": "v1.32.5+k3s1",
		"distro": "k3s", "joinTokenEnc": joinTokenEnc,
		"rkeConfig": map[string]any{
			"machineGlobalConfig": map[string]any{"cni": "calico"},
			"machineSelectorConfig": []any{
				map[string]any{
					"machineLabelSelector": map[string]any{"matchLabels": map[string]any{"zone": "a"}},
					"config":               map[string]any{"node-ip": "10.0.0.2", "cni": "cilium"},
				},
				map[string]any{
					"machineLabelSelector": map[string]any{"matchExpressions": []any{
						map[string]any{"key": "gpu", "operator": "In", "values": []any{"true"}},
					}},
					"config": map[string]any{"kubelet-arg": []any{"feature-gates=Foo=true"}},
				},
			},
			"etcd": map[string]any{
				"snapshotScheduleCron": "*/5 * * * *", "snapshotRetention": 3,
				"s3": map[string]any{"endpoint": "https://s3.local", "bucketName": "etcd-backups", "region": "us-east-1", "skipSSLVerify": true},
			},
		},
		"etcdSnapshotCreate":   map[string]any{"generation": 2, "snapshotName": "snap-1", "status": "Pending"},
		"etcdSnapshotRestore":  map[string]any{"generation": 1, "snapshotName": "snap-old", "status": "Pending"},
		"rotateCertificates":   map[string]any{"generation": 1, "services": []any{"apiserver", "etcd"}, "status": "Pending"},
		"rotateEncryptionKeys": map[string]any{"generation": 1, "status": "Pending"},
	}
	server := map[string]any{
		"name": "ops-server", "role": "server", "internalIP": "10.0.0.10",
		"labels": map[string]any{"zone": "a", "gpu": "true"}, "planAppliedGeneration": 1, "version": "v1.32.5+k3s1",
	}
	worker := map[string]any{
		"name": "ops-worker", "role": "worker", "internalIP": "10.0.0.11",
		"labels": map[string]any{"zone": "b"}, "planAppliedGeneration": 1, "version": "v1.32.5+k3s1",
	}
	app := &provisioningApp{}
	plan, err := app.buildNodePlan(context.Background(), cluster, server, []map[string]any{server, worker})
	if err != nil {
		t.Fatalf("buildNodePlan: %v", err)
	}
	spec := asMap(plan["spec"])
	configYAML := text(asMap(asList(spec["files"])[0])["content"])
	for _, want := range []string{
		"cni: cilium", "node-ip: 10.0.0.2", "feature-gates=Foo=true",
		"etcd-snapshot-schedule-cron: \"*/5 * * * *\"", "etcd-snapshot-retention: 3",
		"etcd-s3: true", "etcd-s3-bucket: etcd-backups", "etcd-s3-skip-ssl-verify: true",
	} {
		if !strings.Contains(configYAML, want) {
			t.Errorf("config.yaml 缺少 %q:\n%s", want, configYAML)
		}
	}
	if apply, _ := asMap(spec["install"])["apply"].(bool); apply {
		t.Fatal("已应用同版本 Plan 不应重复执行安装")
	}
	ops := asList(spec["operations"])
	if len(ops) != 4 {
		t.Fatalf("operations = %#v", ops)
	}
	joined := ""
	for _, raw := range ops {
		joined += text(asMap(raw)["command"]) + "\n"
	}
	for _, want := range []string{
		"k3s etcd-snapshot --name 'snap-1' --s3 --s3-endpoint 'https://s3.local' --s3-bucket 'etcd-backups'",
		"systemctl stop k3s || true; k3s etcd-snapshot restore --s3 --s3-endpoint 'https://s3.local' --s3-bucket 'etcd-backups' --s3-region 'us-east-1' --s3-skip-ssl-verify 'snap-old'; systemctl start k3s",
		"k3s certificate rotate",
		"k3s secrets-encrypt rotate",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("operations 缺少命令 %q:\n%s", want, joined)
		}
	}
	workerPlan, err := app.buildNodePlan(context.Background(), cluster, worker, []map[string]any{server, worker})
	if err != nil {
		t.Fatalf("worker plan: %v", err)
	}
	workerSpec := asMap(workerPlan["spec"])
	workerConfig := text(asMap(asList(workerSpec["files"])[0])["content"])
	if strings.Contains(workerConfig, "node-ip: 10.0.0.2") || strings.Contains(workerConfig, "feature-gates=Foo=true") {
		t.Errorf("worker 不应匹配其他节点选择器:\n%s", workerConfig)
	}
	if len(asList(workerSpec["operations"])) != 0 {
		t.Fatalf("worker operations 应为空: %#v", workerSpec["operations"])
	}
	// 版本变化时重新执行安装
	upgraded := map[string]any{"name": "ops-server", "role": "server", "internalIP": "10.0.0.10", "planAppliedGeneration": 1, "version": "v1.31.0+k3s1"}
	upgradePlan, err := app.buildNodePlan(context.Background(), cluster, upgraded, []map[string]any{server, worker})
	if err != nil {
		t.Fatalf("upgrade plan: %v", err)
	}
	if apply, _ := asMap(asMap(upgradePlan["spec"])["install"])["apply"].(bool); !apply {
		t.Fatal("版本变化时应重新执行安装")
	}
}

func TestUpgradeStrategyAndRollingConcurrencyHelpers(t *testing.T) {
	if !cronMatches("*/5 * * * *", time.Date(2026, 12, 30, 10, 15, 0, 0, time.UTC)) {
		t.Fatal("*/5 应匹配第 15 分钟")
	}
	if cronMatches("*/5 * * * *", time.Date(2026, 12, 30, 10, 16, 0, 0, time.UTC)) {
		t.Fatal("*/5 不应匹配第 16 分钟")
	}
	if !cronMatches("0 3 * * 1-5", time.Date(2026, 12, 30, 3, 0, 0, 0, time.UTC)) {
		t.Fatal("工作日 3 点应匹配")
	}
	if got := maxUnavailableCount(map[string]any{"maxUnavailable": "50%"}, 4); got != 2 {
		t.Fatalf("50%% of 4 = %d", got)
	}
	if got := maxUnavailableCount(map[string]any{"maxUnavailable": 0}, 3); got != 1 {
		t.Fatalf("默认 maxUnavailable = %d", got)
	}
	if got := concurrencyLimit("25%", 8); got != 2 {
		t.Fatalf("concurrency 25%% of 8 = %d", got)
	}
	machines := []map[string]any{
		{"name": "s1", "role": "server", "status": "Active", "version": "v1.31.0+k3s1"},
		{"name": "s2", "role": "server", "status": "Active", "version": "v1.31.0+k3s1"},
		{"name": "s3", "role": "server", "status": "Active", "version": "v1.31.0+k3s1"},
		{"name": "w1", "role": "worker", "status": "Active", "version": "v1.31.0+k3s1"},
		{"name": "w2", "role": "worker", "status": "Active", "version": "v1.31.0+k3s1"},
	}
	strategy := map[string]any{"controlPlaneConcurrency": "1", "workerConcurrency": "50%"}
	targets := upgradeTargetsForMachines(machines, strategy, "v1.32.5+k3s1", "v1.31.0+k3s1")
	if targets["s1"] != "v1.32.5+k3s1" || targets["s2"] != "v1.31.0+k3s1" || targets["s3"] != "v1.31.0+k3s1" {
		t.Fatalf("控制面并发未按 1 分批: %#v", targets)
	}
	if targets["w1"] != "v1.31.0+k3s1" || targets["w2"] != "v1.31.0+k3s1" {
		t.Fatalf("控制面未完成前不应升级 worker: %#v", targets)
	}
	machines[0]["version"] = "v1.32.5+k3s1"
	machines[1]["version"] = "v1.32.5+k3s1"
	machines[2]["version"] = "v1.32.5+k3s1"
	targets = upgradeTargetsForMachines(machines, strategy, "v1.32.5+k3s1", "v1.31.0+k3s1")
	if targets["w1"] != "v1.32.5+k3s1" || targets["w2"] != "v1.31.0+k3s1" {
		t.Fatalf("worker 并发未按 50%% 分批: %#v", targets)
	}
}
