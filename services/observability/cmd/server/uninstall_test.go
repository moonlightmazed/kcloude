package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"testing"
	"time"

	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/release"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"

	kubeclient "kcloude/kcloude-common/k8s"
)

func TestCustomResourcesFromManifestKeepsOnlyOperatorFinalizerKinds(t *testing.T) {
	manifest := `---
# Source: rancher-monitoring/templates/prometheus/prometheus.yaml
apiVersion: monitoring.coreos.com/v1
kind: Prometheus
metadata:
  name: rancher-monitoring-prometheus
  namespace: cattle-monitoring-system
---
# Source: rancher-monitoring/templates/prometheus/rules.yaml
apiVersion: monitoring.coreos.com/v1
kind: PrometheusRule
metadata:
  name: rancher-monitoring-prometheus-general-rules
  namespace: cattle-monitoring-system
---
# Source: rancher-monitoring/templates/alertmanager/alertmanager.yaml
apiVersion: monitoring.coreos.com/v1
kind: Alertmanager
metadata:
  name: rancher-monitoring-alertmanager
  namespace: cattle-monitoring-system
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: rancher-monitoring-prometheus
`
	got := customResourcesFromManifest(manifest)
	if len(got) != 2 {
		t.Fatalf("release 自定义资源数量 = %d，应为 2: %+v", len(got), got)
	}
	if got[0].GVR.Resource != "prometheuses" || got[0].Name != "rancher-monitoring-prometheus" || got[0].Namespace != "cattle-monitoring-system" {
		t.Errorf("Prometheus 资源解析错误: %+v", got[0])
	}
	if got[1].GVR.Resource != "alertmanagers" || got[1].Name != "rancher-monitoring-alertmanager" {
		t.Errorf("Alertmanager 资源解析错误: %+v", got[1])
	}
}

func TestExistingCustomResourcesSkipsDeletedObjects(t *testing.T) {
	prometheusRule := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "monitoring.coreos.com/v1",
		"kind":       "Prometheus",
		"metadata":   map[string]any{"name": "rancher-monitoring-prometheus", "namespace": "cattle-monitoring-system"},
	}}
	scheme := runtime.NewScheme()
	dynamic := dynamicfake.NewSimpleDynamicClient(scheme, prometheusRule)
	clients := &kubeclient.Clients{Dynamic: dynamic}
	items := []releaseCustomResource{
		{GVR: gvrPrometheuses, Namespace: "cattle-monitoring-system", Name: "rancher-monitoring-prometheus"},
		{GVR: gvrAlertmanagerTest, Namespace: "cattle-monitoring-system", Name: "rancher-monitoring-alertmanager"},
	}
	pending, err := existingCustomResources(context.Background(), clients, items)
	if err != nil {
		t.Fatalf("existingCustomResources: %v", err)
	}
	if len(pending) != 1 || pending[0].GVR.Resource != "prometheuses" {
		t.Fatalf("仍存在的资源 = %+v，应只剩 prometheuses", pending)
	}
}

func TestCRDNamesFromChartCoversAllLayouts(t *testing.T) {
	tgz := tarGzip(t, map[string]string{
		"crd/crd-monitoring.yaml": "apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\nmetadata:\n  name: prometheusrules.monitoring.coreos.com\nspec:\n  group: monitoring.coreos.com\n  names:\n    kind: PrometheusRule\n    name: prometheusrules\n",
	})
	loaded := &chart.Chart{
		Metadata: &chart.Metadata{Name: "rancher-monitoring-crd", Version: "106.0.0"},
		Files: []*chart.File{
			{Name: "crds/alertmanagerconfigs.yaml", Data: []byte(
				"apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\nmetadata:\n  name: alertmanagerconfigs.monitoring.coreos.com\n")},
			{Name: "files/crd-manifest.tgz", Data: tgz},
		},
		Templates: []*chart.File{{Name: "templates/logging.yaml", Data: []byte(
			"{{- if .Values.enabled }}\napiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\nmetadata:\n  name: loggings.logging.banzaicloud.io\n{{- end }}\n")}},
	}
	names, err := crdNamesFromChart(loaded)
	if err != nil {
		t.Fatalf("crdNamesFromChart: %v", err)
	}
	want := []string{"alertmanagerconfigs.monitoring.coreos.com", "loggings.logging.banzaicloud.io", "prometheusrules.monitoring.coreos.com"}
	if len(names) != len(want) {
		t.Fatalf("CRD 清单 = %v，应为 %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Errorf("CRD[%d] = %s，应为 %s", i, names[i], want[i])
		}
	}
}

func TestCRDNamePatternIgnoresNestedNames(t *testing.T) {
	document := "kind: CustomResourceDefinition\nmetadata:\n  name: probes.monitoring.coreos.com\nspec:\n  names:\n    kind: Probe\n    name: probes\n"
	match := crdNamePattern.FindStringSubmatch(document)
	if len(match) != 2 || match[1] != "probes.monitoring.coreos.com" {
		t.Fatalf("CRD 名称匹配结果 = %v", match)
	}
}

func tarGzip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	gz := gzip.NewWriter(&buffer)
	writer := tar.NewWriter(gz)
	for name, content := range files {
		if err := writer.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Size: int64(len(content)), Mode: 0o644}); err != nil {
			t.Fatalf("写入 tar 头失败: %v", err)
		}
		if _, err := writer.Write([]byte(content)); err != nil {
			t.Fatalf("写入 tar 内容失败: %v", err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("关闭 tar 失败: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("关闭 gzip 失败: %v", err)
	}
	return buffer.Bytes()
}

var gvrAlertmanagerTest = schema.GroupVersionResource{Group: "monitoring.coreos.com", Version: "v1", Resource: "alertmanagers"}

func TestStackValuesKeepUserOverridesAndRejectUnsupportedKeys(t *testing.T) {
	overrides := map[string]any{"alertmanager.config": "route:\n  receiver: ops\n"}
	values, err := stackValuesFor("rancher-monitoring", "prod", overrides)
	if err != nil {
		t.Fatalf("stackValuesFor: %v", err)
	}
	alertmanager, _ := values["alertmanager"].(map[string]any)
	if alertmanager["config"] != "route:\n  receiver: ops\n" {
		t.Fatalf("alertmanager.config = %#v", alertmanager["config"])
	}
	marker, _ := values[stackOverridesKey].(map[string]any)
	stored, _ := marker["overrides"].(map[string]any)
	if stored["alertmanager.config"] != overrides["alertmanager.config"] {
		t.Fatalf("overrides must be recorded for later upgrades: %#v", marker)
	}

	if _, err := stackValuesFor("rancher-monitoring", "prod", map[string]any{"prometheus.retention": "30d"}); err == nil {
		t.Fatal("keys outside the allowlist must be rejected")
	}
	if _, err := stackValuesFor("rancher-logging", "prod", map[string]any{"alertmanager.config": "x"}); err == nil {
		t.Fatal("overrides must be limited to the chart that supports them")
	}
}

func TestStackOverridesFromReleaseAndMerge(t *testing.T) {
	rel := &release.Release{Config: map[string]any{
		stackOverridesKey: map[string]any{"overrides": map[string]any{"alertmanager.config": "a"}},
		"alertmanager":    map[string]any{"config": "a"},
	}}
	base := stackOverridesFromRelease(rel)
	if base["alertmanager.config"] != "a" {
		t.Fatalf("overrides from release = %#v", base)
	}
	merged := mergeStackOverrides(base, map[string]any{"alertmanager.config": "b"})
	if merged["alertmanager.config"] != "b" || len(merged) != 1 {
		t.Fatalf("merged overrides = %#v", merged)
	}
	if len(stackOverridesFromRelease(&release.Release{Config: map[string]any{"alertmanager": map[string]any{"config": "a"}}})) != 0 {
		t.Fatal("values without the override marker must not be treated as user overrides")
	}
}

func TestGrafanaEntranceAndPathSegment(t *testing.T) {
	if got := grafanaPathSegment("prod-1"); got != "prod-1" {
		t.Fatalf("safe cluster name = %q", got)
	}
	for _, unsafe := range []string{"", "a/b", "..", "prod east", "c?x=1", "集群"} {
		if grafanaPathSegment(unsafe) != "" {
			t.Errorf("unsafe cluster name %q must be rejected", unsafe)
		}
	}
	values, err := stackValuesFor("rancher-monitoring", "prod-1", nil)
	if err != nil {
		t.Fatalf("stackValuesFor: %v", err)
	}
	grafana, _ := values["grafana"].(map[string]any)
	// 子 chart 模板读取的是名为 "grafana.ini" 的顶层键；写到 "ini" 下会被 chart 静默忽略。
	if _, wrongKey := grafana["ini"]; wrongKey {
		t.Fatalf("grafana.ini must be set under the %q key the bundled chart reads, got an %q key", grafanaINIKey, "ini")
	}
	ini, _ := grafana[grafanaINIKey].(map[string]any)
	server, _ := ini["server"].(map[string]any)
	if server["root_url"] != "%(protocol)s://%(domain)s:/v1/grafana/prod-1/" || server["serve_from_sub_url"] != true {
		t.Fatalf("grafana.ini.server = %#v", server)
	}
	if _, unsafe := stackValuesFor("rancher-monitoring", "a/b", nil); unsafe != nil {
		t.Fatalf("unsafe cluster name must not fail the install: %v", unsafe)
	}
	// 集群名无法用于入口路径时不下发 root_url，Grafana 保持 chart 默认配置。
	unsafeValues, err := stackValuesFor("rancher-monitoring", "a/b", nil)
	if err != nil {
		t.Fatalf("stackValuesFor unsafe cluster: %v", err)
	}
	unsafeGrafana, _ := unsafeValues["grafana"].(map[string]any)
	if _, set := unsafeGrafana[grafanaINIKey]; set {
		t.Fatalf("grafana.ini must not be set for a cluster name that cannot be used in a path: %#v", unsafeGrafana[grafanaINIKey])
	}
}

func TestGrafanaTicketsAndSessions(t *testing.T) {
	t.Setenv("JWT_SECRET", "grafana-test-secret")
	session := grafanaSession{Actor: "alice", Groups: []string{"ops"}, Cluster: "prod", ExpiresAt: time.Now().Add(time.Hour).Unix(), Impersonate: true}
	issueGrafanaTicket("ticket-1", grafanaTicket{cluster: "prod", session: session, expiresAt: time.Now().Add(time.Minute)})
	got, ok := consumeGrafanaTicket("prod", "ticket-1")
	if !ok || got.Actor != "alice" || !got.Impersonate {
		t.Fatalf("consume ticket = %+v ok=%v", got, ok)
	}
	if _, ok := consumeGrafanaTicket("prod", "ticket-1"); ok {
		t.Fatal("ticket must be single use")
	}
	issueGrafanaTicket("ticket-2", grafanaTicket{cluster: "other", session: session, expiresAt: time.Now().Add(time.Minute)})
	if _, ok := consumeGrafanaTicket("prod", "ticket-2"); ok {
		t.Fatal("ticket must be bound to its cluster")
	}

	cookie, err := signGrafanaSession(session)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	verified, err := verifyGrafanaSession(cookie, "prod")
	if err != nil || verified.Actor != "alice" {
		t.Fatalf("verify = %+v err=%v", verified, err)
	}
	if _, err := verifyGrafanaSession(cookie, "other"); err == nil {
		t.Fatal("session of another cluster must be rejected")
	}
	if _, err := verifyGrafanaSession(cookie[:len(cookie)-2]+"zz", "prod"); err == nil {
		t.Fatal("tampered session must be rejected")
	}
	expired := session
	expired.ExpiresAt = time.Now().Add(-time.Minute).Unix()
	expiredCookie, _ := signGrafanaSession(expired)
	if _, err := verifyGrafanaSession(expiredCookie, "prod"); err == nil {
		t.Fatal("expired session must be rejected")
	}
}
