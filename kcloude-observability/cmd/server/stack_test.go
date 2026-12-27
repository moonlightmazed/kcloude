package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	fakediscovery "k8s.io/client-go/discovery/fake"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8sfake "k8s.io/client-go/kubernetes/fake"

	kubeclient "kcloude/kcloude-common/k8s"
)

func TestObservabilityChartSpecsPinRancherV211Versions(t *testing.T) {
	t.Setenv("OBSERVABILITY_CHART_BASE_URL", "https://charts.rancher.io/assets")
	cases := map[string]struct {
		mainName string
		crdName  string
		version  string
	}{
		"monitoring": {
			mainName: "rancher-monitoring",
			crdName:  "rancher-monitoring-crd",
			version:  monitoringChartVersion,
		},
		"logging": {
			mainName: "rancher-logging",
			crdName:  "rancher-logging-crd",
			version:  loggingChartVersion,
		},
	}
	if monitoringChartVersion != "106.0.0+up66.7.1-rancher.2" {
		t.Fatalf("monitoring version = %q", monitoringChartVersion)
	}
	if loggingChartVersion != "106.0.0+up4.10.0-rancher.1" {
		t.Fatalf("logging version = %q", loggingChartVersion)
	}
	for component, want := range cases {
		specs, err := observabilityChartSpecs(component)
		if err != nil {
			t.Fatalf("%s specs: %v", component, err)
		}
		if len(specs) != 2 {
			t.Fatalf("%s spec count = %d, want 2", component, len(specs))
		}
		if specs[0].Name != want.crdName || specs[1].Name != want.mainName {
			t.Fatalf("%s order = %s,%s", component, specs[0].Name, specs[1].Name)
		}
		for _, spec := range specs {
			if spec.Version != want.version {
				t.Fatalf("%s version = %q, want %q", spec.Name, spec.Version, want.version)
			}
			wantURL := "https://charts.rancher.io/assets/" + spec.Name + "/" + spec.Name + "-" + want.version + ".tgz"
			if spec.URL != wantURL {
				t.Fatalf("%s URL = %q, want %q", spec.Name, spec.URL, wantURL)
			}
		}
	}
	if _, err := observabilityChartSpecs("unknown"); err == nil {
		t.Fatal("unknown component should fail")
	}
}

func TestObservabilityChartValuesUseKcloudeMinimalHAProfile(t *testing.T) {
	monitoring := monitoringChartValues()
	for key, want := range map[string]bool{
		// 与 Rancher 默认一致：启用 prometheus-adapter 提供自定义指标 API（HPA 用）。
		"prometheus-adapter": true,
		"thanosRuler":        false,
		"windowsMonitoring":  false,
		"rancherMonitoring":  false,
	} {
		entry, ok := monitoring[key].(map[string]any)
		if !ok {
			t.Fatalf("monitoring values missing %s", key)
		}
		if enabled, _ := entry["enabled"].(bool); enabled != want {
			t.Fatalf("monitoring %s.enabled = %v, want %v", key, enabled, want)
		}
	}
	// Rancher 的 Monitoring 不提供资源指标：metrics.k8s.io 来自集群自身的 metrics-server。
	// adapter 只有显式配置 rules.resource 才会注册 v1beta1.metrics.k8s.io，这里必须保持 chart 默认。
	adapter, _ := monitoring["prometheus-adapter"].(map[string]any)
	if rules, _ := adapter["rules"].(map[string]any); rules != nil {
		if _, set := rules["resource"]; set {
			t.Fatalf("prometheus-adapter.rules.resource must stay unset to match Rancher, got %#v", rules["resource"])
		}
	}
	prometheus, _ := monitoring["prometheus"].(map[string]any)
	spec, _ := prometheus["prometheusSpec"].(map[string]any)
	if spec["scrapeInterval"] != "30s" || spec["evaluationInterval"] != "15s" {
		t.Fatalf("prometheus intervals = %v/%v", spec["scrapeInterval"], spec["evaluationInterval"])
	}
	if replicas, _ := spec["replicas"].(int); replicas != 1 {
		t.Fatalf("prometheus replicas = %v, want 1", spec["replicas"])
	}
	if _, ok := spec["resources"].(map[string]any); !ok {
		t.Fatal("prometheus resources must be explicit")
	}

	logging := loggingChartValues()
	loggingSpec, _ := logging["logging"].(map[string]any)
	if enabled, _ := loggingSpec["enabled"].(bool); !enabled {
		t.Fatal("logging.enabled must be true")
	}
	if loggingSpec["controlNamespace"] != loggingNamespace {
		t.Fatalf("logging controlNamespace = %v, want %s", loggingSpec["controlNamespace"], loggingNamespace)
	}
	if disablePVC, _ := logging["disablePvc"].(bool); !disablePVC {
		t.Fatal("logging disablePvc must be true")
	}
}

func TestMonitoringChartValuesAllowKubectlHookImageOverride(t *testing.T) {
	t.Setenv("OBSERVABILITY_KUBECTL_REPOSITORY", "rancher/shell")
	t.Setenv("OBSERVABILITY_KUBECTL_TAG", "v0.2.1")
	values := monitoringChartValues()
	global, _ := values["global"].(map[string]any)
	kubectl, _ := global["kubectl"].(map[string]any)
	if kubectl["repository"] != "rancher/shell" || kubectl["tag"] != "v0.2.1" {
		t.Fatalf("global.kubectl override = %#v", kubectl)
	}
	// 告警驱动 chart 带有同一个 patch-sa hook，必须拿到相同的覆盖，否则它的升级会卡在 hook 上。
	drivers, err := stackValuesFor("rancher-alerting-drivers", "orbstack", nil)
	if err != nil {
		t.Fatalf("alerting-drivers values: %v", err)
	}
	driversGlobal, _ := drivers["global"].(map[string]any)
	if driversKubectl, _ := driversGlobal["kubectl"].(map[string]any); driversKubectl["repository"] != "rancher/shell" || driversKubectl["tag"] != "v0.2.1" {
		t.Fatalf("alerting-drivers global.kubectl override = %#v", driversKubectl)
	}
	if enabled, _ := drivers["prom2teams"].(map[string]any)["enabled"].(bool); !enabled {
		t.Fatalf("alerting-drivers must keep both drivers enabled: %#v", drivers)
	}
	// Logging chart 没有该 hook，不写入无关的 global 值。
	if logging := loggingChartValues(); logging["global"] != nil {
		t.Fatalf("logging values must not carry the kubectl override: %#v", logging["global"])
	}
}

func unreadyObjects() []runtime.Object {
	return []runtime.Object{
		&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "rancher-monitoring-operator", Namespace: monitoringNamespace},
			Spec:       appsv1.DeploymentSpec{Replicas: int32Ptr(1)},
			Status:     appsv1.DeploymentStatus{ReadyReplicas: 0},
		},
	}
}

func TestQueryObservabilityStacksUsesRealCRDsAndWorkloads(t *testing.T) {
	ctx := context.Background()

	emptyKube := k8sfake.NewSimpleClientset()
	emptyDynamic := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
	empty := &kubeclient.Clients{Kube: emptyKube, Dynamic: emptyDynamic}
	status, err := queryObservabilityStacksWithClients(ctx, empty)
	if err != nil {
		t.Fatalf("empty query: %v", err)
	}
	monitoring := status["monitoring"].(map[string]any)
	if monitoring["installed"].(bool) || monitoring["ready"].(bool) {
		t.Fatalf("empty monitoring must not be installed/ready: %#v", monitoring)
	}

	discoveryResources := []*metav1.APIResourceList{
		{
			GroupVersion: "monitoring.coreos.com/v1",
			APIResources: []metav1.APIResource{
				{Name: "prometheuses"}, {Name: "alertmanagers"}, {Name: "prometheusrules"},
				{Name: "servicemonitors"}, {Name: "podmonitors"},
			},
		},
		{
			GroupVersion: "monitoring.coreos.com/v1alpha1",
			APIResources: []metav1.APIResource{{Name: "alertmanagerconfigs"}},
		},
		{
			GroupVersion: "logging.banzaicloud.io/v1beta1",
			APIResources: []metav1.APIResource{
				{Name: "loggings"}, {Name: "flows"}, {Name: "clusterflows"},
				{Name: "outputs"}, {Name: "clusteroutputs"},
			},
		},
	}

	notReadyKube := k8sfake.NewSimpleClientset(unreadyObjects()...)
	setDiscoveryResources(notReadyKube, discoveryResources)
	notReady := &kubeclient.Clients{
		Kube:    notReadyKube,
		Dynamic: dynamicfake.NewSimpleDynamicClient(runtime.NewScheme()),
	}
	status, err = queryObservabilityStacksWithClients(ctx, notReady)
	if err != nil {
		t.Fatalf("not-ready query: %v", err)
	}
	// 与 Rancher 一致：只有 CRD 而没有主 chart 的 Helm release，不算已安装。
	crdsOnly := status["monitoring"].(map[string]any)
	if crdsOnly["installed"].(bool) {
		t.Fatalf("CRDs present without Helm release must report installed=false: %#v", crdsOnly)
	}
	if !crdsOnly["crdsInstalled"].(bool) {
		t.Fatal("all CRDs present should report crdsInstalled=true")
	}
	if crdsOnly["ready"].(bool) {
		t.Fatal("unready deployment must keep ready=false")
	}

	installedKube := k8sfake.NewSimpleClientset(append([]runtime.Object{
		helmReleaseSecret("rancher-monitoring", monitoringNamespace, "rancher-monitoring", monitoringChartVersion),
	}, unreadyObjects()...)...)
	setDiscoveryResources(installedKube, discoveryResources)
	installed := &kubeclient.Clients{
		Kube:    installedKube,
		Dynamic: dynamicfake.NewSimpleDynamicClient(runtime.NewScheme()),
	}
	status, err = queryObservabilityStacksWithClients(ctx, installed)
	if err != nil {
		t.Fatalf("installed query: %v", err)
	}
	installedStatus := status["monitoring"].(map[string]any)
	if !installedStatus["installed"].(bool) || !installedStatus["crdsInstalled"].(bool) || installedStatus["ready"].(bool) {
		t.Fatalf("release present but workload unready: %#v", installedStatus)
	}
	if installedStatus["releaseStatus"] != "deployed" {
		t.Fatalf("releaseStatus = %v", installedStatus["releaseStatus"])
	}

	readyObjects := []runtime.Object{
		readyDeployment("rancher-monitoring-operator", monitoringNamespace),
		readyDeployment("rancher-monitoring-grafana", monitoringNamespace),
		readyDeployment("rancher-monitoring-kube-state-metrics", monitoringNamespace),
		readyStatefulSet("prometheus-rancher-monitoring-prometheus", monitoringNamespace),
		readyStatefulSet("alertmanager-rancher-monitoring-alertmanager", monitoringNamespace),
		readyDaemonSet("rancher-monitoring-prometheus-node-exporter", monitoringNamespace),
		zeroDaemonSet("rancher-monitoring-windows-exporter", monitoringNamespace),
		readyDeployment("rancher-logging", loggingNamespace),
		readyStatefulSet("rancher-logging-root-fluentd", loggingNamespace),
		readyDaemonSet("rancher-logging-root-fluentbit", loggingNamespace),
		helmReleaseSecret("rancher-monitoring", monitoringNamespace, "rancher-monitoring", monitoringChartVersion),
		helmReleaseSecret("rancher-logging", loggingNamespace, "rancher-logging", loggingChartVersion),
	}
	readyKube := k8sfake.NewSimpleClientset(readyObjects...)
	setDiscoveryResources(readyKube, discoveryResources)
	ready := &kubeclient.Clients{
		Kube:    readyKube,
		Dynamic: dynamicfake.NewSimpleDynamicClient(runtime.NewScheme()),
	}
	status, err = queryObservabilityStacksWithClients(ctx, ready)
	if err != nil {
		t.Fatalf("ready query: %v", err)
	}
	monitoring = status["monitoring"].(map[string]any)
	if !monitoring["ready"].(bool) {
		t.Fatalf("monitoring should be ready: %#v", monitoring)
	}
	if monitoring["version"] != monitoringChartVersion {
		t.Fatalf("monitoring version = %v, want %s", monitoring["version"], monitoringChartVersion)
	}
	if !status["logging"].(map[string]any)["ready"].(bool) {
		t.Fatalf("logging should be ready: %#v", status["logging"])
	}
}

func TestComponentStatusReadsReleaseWithPlatformIdentity(t *testing.T) {
	ctx := context.Background()
	// 调用者身份（例如集群成员）读不到组件命名空间里的 Helm release Secret；
	// 平台身份读得到 release 与工作负载。
	caller := &kubeclient.Clients{
		Kube:    k8sfake.NewSimpleClientset(),
		Dynamic: dynamicfake.NewSimpleDynamicClient(runtime.NewScheme()),
	}
	platform := &kubeclient.Clients{
		Kube: k8sfake.NewSimpleClientset(append([]runtime.Object{
			helmReleaseSecret("rancher-monitoring", monitoringNamespace, "rancher-monitoring", monitoringChartVersion),
		}, unreadyObjects()...)...),
		Dynamic: dynamicfake.NewSimpleDynamicClient(runtime.NewScheme()),
	}
	original := platformStatusClients
	platformStatusClients = func(*kubeclient.Clients) *kubeclient.Clients { return platform }
	t.Cleanup(func() { platformStatusClients = original })

	status, err := queryComponentStatus(ctx, caller, "monitoring")
	if err != nil {
		t.Fatalf("queryComponentStatus: %v", err)
	}
	if !status["installed"].(bool) || status["version"] != monitoringChartVersion {
		t.Fatalf("member must see monitoring as installed via the platform identity: installed=%v version=%v",
			status["installed"], status["version"])
	}
	if status["releaseStatus"] != "deployed" {
		t.Fatalf("releaseStatus = %v", status["releaseStatus"])
	}

	// 构造不出平台身份时退回调用者身份，不得 panic。
	if got := defaultPlatformStatusClients(caller); got != caller {
		t.Fatal("falling back must return the caller clients unchanged")
	}
}

func TestMonitoringUIAccessClusterRoleIsAggregatedAndResourceNameScoped(t *testing.T) {
	role := monitoringUIAccessClusterRole()
	if role.Name != monitoringUIAccessRoleName {
		t.Fatalf("role name = %q", role.Name)
	}
	if role.Labels["rbac.authorization.k8s.io/aggregate-to-view"] != "true" ||
		role.Labels["rbac.authorization.k8s.io/aggregate-to-edit"] != "true" {
		t.Fatalf("aggregation labels = %#v", role.Labels)
	}
	if len(role.Rules) != 2 {
		t.Fatalf("rule count = %d, want 2", len(role.Rules))
	}
	proxyRule := role.Rules[0]
	if len(proxyRule.ResourceNames) != 6 || proxyRule.Resources[0] != "services/proxy" {
		t.Fatalf("proxy rule = %#v", proxyRule)
	}
	for _, name := range proxyRule.ResourceNames {
		if !strings.Contains(name, "rancher-monitoring-") && !strings.Contains(name, "grafana") {
			t.Fatalf("unexpected proxy resource name %q", name)
		}
	}
	endpointRule := role.Rules[1]
	if len(endpointRule.ResourceNames) != 3 || endpointRule.Resources[0] != "endpoints" {
		t.Fatalf("endpoint rule = %#v", endpointRule)
	}

	fakeKube := k8sfake.NewSimpleClientset()
	clients := &kubeclient.Clients{Kube: fakeKube, Dynamic: dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())}
	if err := ensureMonitoringUIViewAccess(context.Background(), clients); err != nil {
		t.Fatalf("ensure role: %v", err)
	}
	got, err := fakeKube.RbacV1().ClusterRoles().Get(context.Background(), monitoringUIAccessRoleName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("read created role: %v", err)
	}
	if len(got.Rules) != len(role.Rules) {
		t.Fatalf("created rules = %#v", got.Rules)
	}
}

func TestConfigureLoggingPipelineCreatesRealKafkaFlowAndOutput(t *testing.T) {
	t.Setenv("LOGGING_KAFKA_BROKERS", "p5-kafka:9092")
	t.Setenv("KCLOUDE_LOG_TOPIC", "kcloudde.logs")
	dyn := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
	clients := &kubeclient.Clients{Kube: k8sfake.NewSimpleClientset(), Dynamic: dyn}
	if err := configureLoggingPipeline(context.Background(), clients, "local"); err != nil {
		t.Fatalf("configure pipeline: %v", err)
	}
	output, err := dyn.Resource(gvrLoggingClusterOutputs).Namespace(loggingNamespace).Get(context.Background(), loggingDefaultOutputName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get cluster output: %v", err)
	}
	brokers, _, _ := unstructured.NestedString(output.Object, "spec", "kafka", "brokers")
	topic, _, _ := unstructured.NestedString(output.Object, "spec", "kafka", "default_topic")
	formatType, _, _ := unstructured.NestedString(output.Object, "spec", "kafka", "format", "type")
	if brokers != "p5-kafka:9092" || topic != "kcloudde.logs" || formatType != "json" {
		t.Fatalf("output spec = %#v", output.Object["spec"])
	}
	// 日志中心要能近实时检索：默认输出不能沿用 operator 的 10 分钟一批。
	timekey, _, _ := unstructured.NestedString(output.Object, "spec", "kafka", "buffer", "timekey")
	timekeyWait, _, _ := unstructured.NestedString(output.Object, "spec", "kafka", "buffer", "timekey_wait")
	flushAtShutdown, _, _ := unstructured.NestedBool(output.Object, "spec", "kafka", "buffer", "flush_at_shutdown")
	chunkLimit, _, _ := unstructured.NestedString(output.Object, "spec", "kafka", "buffer", "chunk_limit_size")
	if timekey != "1m" || timekeyWait != "5s" || !flushAtShutdown || chunkLimit != "512k" {
		t.Fatalf("output buffer = %#v", output.Object["spec"].(map[string]any)["kafka"].(map[string]any)["buffer"])
	}
	flow, err := dyn.Resource(gvrLoggingClusterFlows).Namespace(loggingNamespace).Get(context.Background(), loggingDefaultFlowName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get cluster flow: %v", err)
	}
	refs, _, _ := unstructured.NestedStringSlice(flow.Object, "spec", "globalOutputRefs")
	if len(refs) != 1 || refs[0] != loggingDefaultOutputName {
		t.Fatalf("flow outputRefs = %#v", refs)
	}
	filters, _, _ := unstructured.NestedSlice(flow.Object, "spec", "filters")
	if len(filters) != 1 {
		t.Fatalf("flow filters = %#v", filters)
	}
	transformer, _ := filters[0].(map[string]any)["record_transformer"].(map[string]any)
	records, _ := transformer["records"].([]any)
	if len(records) != 1 || records[0].(map[string]any)["cluster"] != "local" {
		t.Fatalf("flow filter records = %#v", records)
	}

	t.Setenv("LOGGING_KAFKA_BROKERS", "")
	emptyDyn := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
	emptyClients := &kubeclient.Clients{Kube: k8sfake.NewSimpleClientset(), Dynamic: emptyDyn}
	if err := configureLoggingPipeline(context.Background(), emptyClients, "local"); err != nil {
		t.Fatalf("unconfigured pipeline: %v", err)
	}
	for _, action := range emptyDyn.Actions() {
		if action.GetVerb() != "list" && action.GetVerb() != "get" {
			t.Fatalf("unconfigured pipeline must not write objects: %#v", action)
		}
	}
}

func setDiscoveryResources(client *k8sfake.Clientset, resources []*metav1.APIResourceList) {
	discovery, ok := client.Discovery().(*fakediscovery.FakeDiscovery)
	if !ok {
		panic("unexpected discovery client")
	}
	discovery.Resources = resources
}

func int32Ptr(value int32) *int32 { return &value }

func readyDeployment(name, namespace string) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec:       appsv1.DeploymentSpec{Replicas: int32Ptr(1)},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: 1},
	}
}

func readyStatefulSet(name, namespace string) *appsv1.StatefulSet {
	return &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec:       appsv1.StatefulSetSpec{Replicas: int32Ptr(1)},
		Status:     appsv1.StatefulSetStatus{ReadyReplicas: 1},
	}
}

func readyDaemonSet(name, namespace string) *appsv1.DaemonSet {
	return &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Status:     appsv1.DaemonSetStatus{DesiredNumberScheduled: 1, NumberReady: 1},
	}
}

func zeroDaemonSet(name, namespace string) *appsv1.DaemonSet {
	return &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Status:     appsv1.DaemonSetStatus{DesiredNumberScheduled: 0, NumberReady: 0},
	}
}

func helmReleaseSecret(name, namespace, releaseName, version string) *corev1.Secret {
	release := map[string]any{
		"name": releaseName,
		"info": map[string]any{"status": "deployed"},
		"chart": map[string]any{
			"metadata": map[string]any{"name": releaseName, "version": version},
		},
	}
	raw, _ := json.Marshal(release)
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	_, _ = writer.Write(raw)
	_ = writer.Close()
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "sh.helm.release.v1." + releaseName + ".v1",
			Namespace: namespace,
			Labels: map[string]string{
				"owner":   "helm",
				"name":    releaseName,
				"version": "1",
			},
		},
		Data: map[string][]byte{
			"release": []byte(base64.StdEncoding.EncodeToString(compressed.Bytes())),
		},
	}
}

func TestAlertingDriversComponentIsOptionalAndScopedToItsWorkloads(t *testing.T) {
	specs, err := observabilityChartSpecs("alerting-drivers")
	if err != nil || len(specs) != 1 {
		t.Fatalf("alerting-drivers specs = %#v err=%v", specs, err)
	}
	if specs[0].Name != "rancher-alerting-drivers" || specs[0].Version != alertingDriversChartVersion || specs[0].Namespace != monitoringNamespace {
		t.Fatalf("alerting-drivers spec = %#v", specs[0])
	}
	values, err := stackValuesFor("rancher-alerting-drivers", "prod", nil)
	if err != nil {
		t.Fatalf("stackValuesFor: %v", err)
	}
	for _, driver := range []string{"prom2teams", "sachet"} {
		entry, _ := values[driver].(map[string]any)
		if enabled, _ := entry["enabled"].(bool); !enabled {
			t.Fatalf("%s must be enabled by default", driver)
		}
	}
	if err := removeObservabilityCRDs(context.Background(), "", "alerting-drivers"); err == nil {
		t.Fatal("alerting-drivers has no CRD chart")
	}

	driver := readyDeployment("rancher-alerting-drivers-prom2teams", monitoringNamespace)
	driver.Labels = map[string]string{"app.kubernetes.io/name": "prom2teams"}
	driver.Spec.Template.Labels = map[string]string{"app.kubernetes.io/name": "prom2teams"}
	unrelated := readyDeployment("rancher-monitoring-grafana", monitoringNamespace)
	unrelated.Status.ReadyReplicas = 0
	kube := k8sfake.NewSimpleClientset(
		helmReleaseSecret("rancher-alerting-drivers", monitoringNamespace, "rancher-alerting-drivers", alertingDriversChartVersion),
		driver, unrelated,
	)
	clients := &kubeclient.Clients{Kube: kube, Dynamic: dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())}
	status, err := queryComponentStatus(context.Background(), clients, "alerting-drivers")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if status["installed"] != true || status["ready"] != true || status["crdsInstalled"] != true {
		t.Fatalf("alerting-drivers status = %#v", status)
	}
	presets, _ := status["webhookPresets"].(map[string]any)
	if presets["msTeams"] != alertingDriversMSTeamsURL || presets["alibabaSMS"] != alertingDriversAlibabaSMSURL {
		t.Fatalf("webhook presets = %#v", presets)
	}
}

func TestEnsureSystemProjectNamespaceCreatesAndLabelsMissingNamespace(t *testing.T) {
	client := k8sfake.NewSimpleClientset()
	if err := ensureSystemProjectNamespace(context.Background(), client.CoreV1().Namespaces(), "cattle-monitoring-system"); err != nil {
		t.Fatalf("ensureSystemProjectNamespace: %v", err)
	}
	created, err := client.CoreV1().Namespaces().Get(context.Background(), "cattle-monitoring-system", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get namespace: %v", err)
	}
	// Prometheus 抓取与 Alertmanager 通知要从组件命名空间进入项目命名空间，
	// 命名空间必须落在项目默认 NetworkPolicy 放行的 System 项目里。
	if created.Labels[systemProjectIDLabel] != "system" {
		t.Fatalf("namespace labels = %#v, want %s=system", created.Labels, systemProjectIDLabel)
	}
}

func TestEnsureSystemProjectNamespaceLabelsExistingButKeepsOtherProject(t *testing.T) {
	existing := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: "cattle-logging-system", Labels: map[string]string{"name": "cattle-logging-system"},
	}}
	assigned := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: "custom-monitoring", Labels: map[string]string{systemProjectIDLabel: "p-ops"},
	}}
	client := k8sfake.NewSimpleClientset(existing, assigned)
	namespaces := client.CoreV1().Namespaces()
	ctx := context.Background()
	if err := ensureSystemProjectNamespace(ctx, namespaces, "cattle-logging-system"); err != nil {
		t.Fatalf("ensureSystemProjectNamespace: %v", err)
	}
	patched, err := namespaces.Get(ctx, "cattle-logging-system", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get namespace: %v", err)
	}
	if patched.Labels[systemProjectIDLabel] != "system" || patched.Labels["name"] != "cattle-logging-system" {
		t.Fatalf("patched labels = %#v, want system project label added and existing labels kept", patched.Labels)
	}
	// 用户已把命名空间归到别的项目时不改归属。
	if err := ensureSystemProjectNamespace(ctx, namespaces, "custom-monitoring"); err != nil {
		t.Fatalf("ensureSystemProjectNamespace: %v", err)
	}
	kept, err := namespaces.Get(ctx, "custom-monitoring", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get namespace: %v", err)
	}
	if kept.Labels[systemProjectIDLabel] != "p-ops" {
		t.Fatalf("assigned namespace labels = %#v, want project unchanged", kept.Labels)
	}
}
