package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"kcloude/kcloude-common/config"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/version"

	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/middleware"
)

const (
	k3sUpgradeImage     = "rancher/k3s-upgrade"
	rke2UpgradeImage    = "rancher/rke2-upgrade"
	systemUpgradeNS     = "cattle-system"
	upgradeEnabledLabel = "upgrade.cattle.io/kubernetes-upgrade"
	rancherManagedLabel = "rancher-managed"
)

var upgradePlanGVR = schema.GroupVersionResource{
	Group: "upgrade.cattle.io", Version: "v1", Resource: "plans",
}

func detectKubernetesDistribution(kubeletVersion string) string {
	lower := strings.ToLower(strings.TrimSpace(kubeletVersion))
	switch {
	case strings.Contains(lower, "+k3s") || strings.Contains(lower, "-k3s"):
		return "k3s"
	case strings.Contains(lower, "+rke2") || strings.Contains(lower, "-rke2"):
		return "rke2"
	case strings.Contains(lower, "+orb") || strings.Contains(lower, "orbstack"):
		return "orbstack"
	case lower == "":
		return "unknown"
	default:
		return "kubernetes"
	}
}

func normalizeKubernetesVersion(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw != "" && !strings.HasPrefix(raw, "v") {
		raw = "v" + raw
	}
	return raw
}

func validateKubernetesUpgrade(currentVersion, targetVersion string) (string, error) {
	distro := detectKubernetesDistribution(currentVersion)
	switch distro {
	case "k3s", "rke2":
	case "orbstack":
		return distro, fmt.Errorf("当前集群为 OrbStack（%s），不支持 Kcloude 受控 Kubernetes 节点升级；请使用 OrbStack 自身的 Kubernetes 升级机制", currentVersion)
	default:
		return distro, fmt.Errorf("当前集群发行版 %s 不支持 Kcloude 受控节点升级，仅支持 K3s / RKE2", distro)
	}
	current, err := version.ParseGeneric(strings.TrimSpace(currentVersion))
	if err != nil {
		return distro, fmt.Errorf("当前 Kubernetes 版本无效: %s", currentVersion)
	}
	target := normalizeKubernetesVersion(targetVersion)
	parsedTarget, err := version.ParseGeneric(target)
	if err != nil {
		return distro, fmt.Errorf("目标 Kubernetes 版本无效: %s", targetVersion)
	}
	if parsedTarget.Major() < current.Major() ||
		(parsedTarget.Major() == current.Major() && parsedTarget.Minor() < current.Minor()) ||
		(parsedTarget.Major() == current.Major() && parsedTarget.Minor() == current.Minor() && parsedTarget.Patch() <= current.Patch()) {
		return distro, fmt.Errorf("目标版本 %s 必须高于当前版本 %s", target, currentVersion)
	}
	return distro, nil
}

func normalizeKubernetesUpgradeTarget(currentVersion, targetVersion, distro string) string {
	target := normalizeKubernetesVersion(targetVersion)
	if strings.Contains(target, "+") {
		return target
	}
	current := normalizeKubernetesVersion(currentVersion)
	if index := strings.Index(current, "+"); index >= 0 {
		suffix := current[index+1:]
		lower := strings.ToLower(suffix)
		if strings.HasPrefix(lower, distro) {
			return target + "+" + suffix
		}
	}
	return target + "+" + distro + "1"
}

func upgradePlanImage(distro string) string {
	if distro == "rke2" {
		return rke2UpgradeImage
	}
	return k3sUpgradeImage
}

func planUpgradeImageTag(version string) string {
	return strings.ReplaceAll(strings.TrimSpace(version), "+", "-")
}

func upgradeNodeSelector(master bool) map[string]any {
	roleOperator := "In"
	roleKey := "node-role.kubernetes.io/master"
	if !master {
		roleOperator = "DoesNotExist"
	}
	return map[string]any{
		"matchExpressions": []any{
			map[string]any{
				"key": roleKey, "operator": roleOperator, "values": []string{"true"},
			},
			map[string]any{
				"key": upgradeEnabledLabel, "operator": "In", "values": []string{"true"},
			},
		},
	}
}

// buildKubernetesUpgradePlans creates the same two-plan model Rancher uses
// for imported K3s/RKE2 clusters: a control-plane plan followed by a worker
// plan whose prepare init container waits for the control-plane plan.
func buildKubernetesUpgradePlans(distro, targetVersion string, serverConcurrency, workerConcurrency int, drainServer, drainWorker bool) ([]map[string]any, error) {
	if distro != "k3s" && distro != "rke2" {
		return nil, fmt.Errorf("仅 K3s / RKE2 支持受控升级 Plan")
	}
	targetVersion = normalizeKubernetesVersion(targetVersion)
	image := upgradePlanImage(distro)
	masterName := distro + "-master-plan"
	workerName := distro + "-worker-plan"
	baseSpec := func(concurrency int, drain bool, master bool) map[string]any {
		spec := map[string]any{
			"concurrency":        concurrency,
			"serviceAccountName": "system-upgrade-controller",
			"cordon":             true,
			"version":            targetVersion,
			"upgrade":            map[string]any{"image": image},
			"nodeSelector":       upgradeNodeSelector(master),
			"tolerations":        []any{map[string]any{"operator": "Exists"}},
		}
		if drain {
			spec["drain"] = map[string]any{"force": true}
		}
		return spec
	}
	masterSpec := baseSpec(serverConcurrency, drainServer, true)
	workerSpec := baseSpec(workerConcurrency, drainWorker, false)
	workerSpec["prepare"] = map[string]any{
		"image": image + ":" + planUpgradeImageTag(targetVersion),
		"args":  []string{"prepare", masterName},
	}
	plan := func(name string, spec map[string]any) map[string]any {
		return map[string]any{
			"apiVersion": "upgrade.cattle.io/v1",
			"kind":       "Plan",
			"metadata": map[string]any{
				"name": name, "namespace": systemUpgradeNS,
				"labels": map[string]any{rancherManagedLabel: "true", "kcloude.io/managed": "true"},
			},
			"spec": spec,
		}
	}
	return []map[string]any{plan(masterName, masterSpec), plan(workerName, workerSpec)}, nil
}

func optionalPositiveInt(body map[string]any, key string, fallback int) (int, error) {
	if _, exists := body[key]; !exists {
		return fallback, nil
	}
	value, ok := crud.Int(body, key)
	if !ok || value < 1 || value > 100 {
		return 0, fmt.Errorf("%s 必须是 1 到 100 之间的整数", key)
	}
	return value, nil
}

func isKubernetesResourceMissing(err error) bool {
	if err == nil {
		return false
	}
	if apierrors.IsNotFound(err) || apierrors.IsMethodNotSupported(err) {
		return true
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "the server could not find the requested resource") ||
		strings.Contains(message, "no matches for kind")
}

func installSystemUpgradeController(ctx context.Context, clusterName string) error {
	target := strings.TrimRight(config.Get("SVC_WORKLOAD", "http://127.0.0.1:9002"), "/")
	payload, _ := json.Marshal(map[string]any{"cluster": clusterName})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target+"/internal/workload/cluster-tools/system-upgrade-controller/install", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 10 * time.Minute}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var envelope struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &envelope); err == nil && envelope.Code != 0 {
		return fmt.Errorf("%s", envelope.Message)
	}
	return nil
}

func upgradeKubernetesAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	clusterName := targetName(a.Current["name"])
	currentVersion := targetName(a.Current["kubernetesVersion"])
	if currentVersion == "" {
		currentVersion = targetName(a.Current["version"])
	}
	targetVersion := crud.TextField(a.Body, "targetVersion")
	if targetVersion == "" {
		return nil, fmt.Errorf("缺少 targetVersion；受控 Kubernetes 升级仅支持 K3s / RKE2")
	}
	distro, err := validateKubernetesUpgrade(currentVersion, targetVersion)
	if err != nil {
		return nil, err
	}
	targetVersion = normalizeKubernetesUpgradeTarget(currentVersion, targetVersion, distro)
	serverConcurrency, err := optionalPositiveInt(a.Body, "serverConcurrency", 1)
	if err != nil {
		return nil, err
	}
	workerConcurrency, err := optionalPositiveInt(a.Body, "workerConcurrency", 1)
	if err != nil {
		return nil, err
	}
	drainServer, _ := crud.Bool(a.Body, "drainServerNodes")
	drainWorker, _ := crud.Bool(a.Body, "drainWorkerNodes")
	clients, err := kubeclient.ClientsForCluster(ctx, clusterName)
	if err != nil {
		return nil, fmt.Errorf("连接集群失败: %w", err)
	}
	if _, err := clients.Dynamic.Resource(upgradePlanGVR).Namespace(systemUpgradeNS).List(ctx, metav1.ListOptions{Limit: 1}); err != nil {
		if isKubernetesResourceMissing(err) {
			if !systemFeatureEnabled(ctx, "managed-system-upgrade-controller") {
				return nil, fmt.Errorf("集群未安装 system-upgrade-controller（缺少 upgrade.cattle.io/v1 Plan CRD），且 managed-system-upgrade-controller 未开启")
			}
			if installErr := installSystemUpgradeController(ctx, clusterName); installErr != nil {
				return nil, fmt.Errorf("自动安装 system-upgrade-controller 失败: %w", installErr)
			}
			if _, retryErr := clients.Dynamic.Resource(upgradePlanGVR).Namespace(systemUpgradeNS).List(ctx, metav1.ListOptions{Limit: 1}); retryErr != nil {
				return nil, fmt.Errorf("system-upgrade-controller 安装后仍无法读取 upgrade.cattle.io/v1 Plan CRD: %w", retryErr)
			}
		} else {
			return nil, fmt.Errorf("检查 system-upgrade-controller 失败: %w", err)
		}
	}
	if _, err := clients.Kube.CoreV1().Namespaces().Get(ctx, systemUpgradeNS, metav1.GetOptions{}); apierrors.IsNotFound(err) {
		if _, err := clients.Kube.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: systemUpgradeNS}}, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
			return nil, fmt.Errorf("创建 %s Namespace 失败: %w", systemUpgradeNS, err)
		}
	} else if err != nil {
		return nil, fmt.Errorf("读取 %s Namespace 失败: %w", systemUpgradeNS, err)
	}
	nodes, err := clients.Kube.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取节点失败: %w", err)
	}
	for i := range nodes.Items {
		node := &nodes.Items[i]
		if node.Labels == nil {
			node.Labels = map[string]string{}
		}
		changed := false
		if node.Labels[upgradeEnabledLabel] != "true" {
			node.Labels[upgradeEnabledLabel] = "true"
			changed = true
		}
		_, hasControlPlane := node.Labels["node-role.kubernetes.io/control-plane"]
		_, hasMaster := node.Labels["node-role.kubernetes.io/master"]
		if hasControlPlane && !hasMaster {
			node.Labels["node-role.kubernetes.io/master"] = "true"
			changed = true
		}
		if changed {
			if _, err := clients.Kube.CoreV1().Nodes().Update(ctx, node, metav1.UpdateOptions{}); err != nil {
				return nil, fmt.Errorf("标记待升级节点 %s 失败: %w", node.Name, err)
			}
		}
	}
	plans, err := buildKubernetesUpgradePlans(distro, targetVersion, serverConcurrency, workerConcurrency, drainServer, drainWorker)
	if err != nil {
		return nil, err
	}
	planNames := make([]string, 0, len(plans))
	for _, plan := range plans {
		object := &unstructured.Unstructured{Object: plan}
		metadata := object.GetAnnotations()
		if metadata == nil {
			metadata = map[string]string{}
		}
		metadata["kcloude.io/upgrade-started-at"] = time.Now().UTC().Format(time.RFC3339)
		object.SetAnnotations(metadata)
		resource := clients.Dynamic.Resource(upgradePlanGVR).Namespace(systemUpgradeNS)
		existing, getErr := resource.Get(ctx, object.GetName(), metav1.GetOptions{})
		if apierrors.IsNotFound(getErr) {
			if _, err := resource.Create(ctx, object, metav1.CreateOptions{}); err != nil {
				return nil, fmt.Errorf("创建升级 Plan %s 失败: %w", object.GetName(), err)
			}
		} else if getErr != nil {
			return nil, fmt.Errorf("读取升级 Plan %s 失败: %w", object.GetName(), getErr)
		} else {
			object.SetResourceVersion(existing.GetResourceVersion())
			if _, err := resource.Update(ctx, object, metav1.UpdateOptions{}); err != nil {
				return nil, fmt.Errorf("更新升级 Plan %s 失败: %w", object.GetName(), err)
			}
		}
		planNames = append(planNames, object.GetName())
	}
	now := crud.Now()
	state := map[string]any{
		"phase": "Rolling", "distribution": distro, "currentVersion": currentVersion,
		"targetVersion": targetVersion, "plans": planNames,
		"startedAt": now, "updatedAt": now, "message": "已创建 K3s/RKE2 受控升级 Plan，等待 system-upgrade-controller 滚动升级节点",
	}
	a.Current["kubernetesUpgrade"] = state
	a.Current["conditions"] = updateClusterConditionList(a.Current["conditions"], map[string]any{
		"type": "Upgraded", "status": "False", "reason": "Rolling", "message": state["message"],
	}, now)
	if _, err := a.Save(ctx); err != nil {
		return nil, err
	}
	return map[string]any{"cluster": clusterName, "upgrade": state, "plans": planNames}, nil
}

func sameKubernetesCoreVersion(a, b string) bool {
	va, errA := version.ParseGeneric(strings.TrimSpace(a))
	vb, errB := version.ParseGeneric(strings.TrimSpace(b))
	if errA != nil || errB != nil {
		return false
	}
	return va.Major() == vb.Major() && va.Minor() == vb.Minor() && va.Patch() == vb.Patch()
}

func reconcileKubernetesUpgradeState(ctx context.Context, cluster map[string]any, clients *kubeclient.Clients, nodes []map[string]any) map[string]any {
	rawState, ok := cluster["kubernetesUpgrade"].(map[string]any)
	if !ok || targetName(rawState["phase"]) != "Rolling" {
		return nil
	}
	state := map[string]any{}
	for key, value := range rawState {
		state[key] = value
	}
	target := targetName(state["targetVersion"])
	allUpgraded := len(nodes) > 0
	for _, node := range nodes {
		if !sameKubernetesCoreVersion(targetName(node["kubelet"]), target) {
			allUpgraded = false
			break
		}
	}
	now := crud.Now()
	if allUpgraded {
		state["phase"] = "Completed"
		state["updatedAt"] = now
		state["message"] = "全部节点已升级到目标 Kubernetes 版本"
		return state
	}
	plans, err := clients.Dynamic.Resource(upgradePlanGVR).Namespace(systemUpgradeNS).List(ctx, metav1.ListOptions{})
	if err == nil {
		for _, plan := range plans.Items {
			conditions, _, _ := unstructured.NestedSlice(plan.Object, "status", "conditions")
			for _, rawCondition := range conditions {
				condition, _ := rawCondition.(map[string]any)
				if strings.EqualFold(targetName(condition["type"]), "Failed") && strings.EqualFold(targetName(condition["status"]), "True") {
					state["phase"] = "Failed"
					state["updatedAt"] = now
					state["message"] = targetName(condition["message"])
					if state["message"] == "" {
						state["message"] = "system-upgrade-controller Plan 报告失败"
					}
					return state
				}
			}
		}
	}
	return nil
}

func upgradeAgentAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	clusterName := targetName(a.Current["name"])
	if targetName(a.Current["importMode"]) != "agent" {
		return nil, fmt.Errorf("只有 Agent 模式导入的集群支持 Agent 升级")
	}
	image := crud.TextField(a.Body, "image")
	if image == "" {
		image = agentManifestImage()
	}
	if strings.ContainsAny(image, " \t\r\n;|&$`") {
		return nil, fmt.Errorf("Agent 镜像地址包含非法字符")
	}
	clients, err := kubeclient.ClientsForCluster(ctx, clusterName)
	if err != nil {
		return nil, fmt.Errorf("连接集群失败: %w", err)
	}
	var previous string
	for attempt := 0; attempt < 3; attempt++ {
		deployment, err := clients.Kube.AppsV1().Deployments(agentNamespace).Get(ctx, agentDeploymentName, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("读取 Agent Deployment 失败: %w", err)
		}
		if len(deployment.Spec.Template.Spec.Containers) == 0 {
			return nil, fmt.Errorf("Agent Deployment 缺少容器定义")
		}
		container := &deployment.Spec.Template.Spec.Containers[0]
		for i := range deployment.Spec.Template.Spec.Containers {
			if deployment.Spec.Template.Spec.Containers[i].Name == "agent" {
				container = &deployment.Spec.Template.Spec.Containers[i]
				break
			}
		}
		previous = container.Image
		container.Image = image
		if deployment.Annotations == nil {
			deployment.Annotations = map[string]string{}
		}
		deployment.Annotations["kcloude.io/agent-upgraded-by"] = middleware.ActorFromContext(ctx)
		deployment.Annotations["kcloude.io/agent-updated-at"] = time.Now().UTC().Format(time.RFC3339)
		if _, err := clients.Kube.AppsV1().Deployments(agentNamespace).Update(ctx, deployment, metav1.UpdateOptions{}); err == nil {
			return map[string]any{
				"cluster": clusterName, "deployment": agentDeploymentName, "previousImage": previous,
				"image": image, "started": true, "message": "Agent Deployment 镜像已更新，正在滚动升级",
			}, nil
		} else if !apierrors.IsConflict(err) || attempt == 2 {
			return nil, fmt.Errorf("更新 Agent Deployment 失败: %w", err)
		}
		time.Sleep(time.Duration(attempt+1) * 100 * time.Millisecond)
	}
	return nil, fmt.Errorf("更新 Agent Deployment 失败")
}
