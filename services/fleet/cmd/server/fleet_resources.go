package main

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"

	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
)

const (
	fleetWorkspaceLabel = "kcloude.io/fleet-workspace"
	fleetManagedLabel   = "kcloude.io/managed"
	fleetRepoSecretKey  = "value"
)

func allowedFleetGitRepoURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "-") {
		return false
	}
	lower := strings.ToLower(raw)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "ssh://") || strings.HasPrefix(lower, "git@") ||
		strings.HasPrefix(lower, "git://")
}

var fleetGitRepoAllowedFields = map[string]bool{
	"workspace": true, "name": true, "repo": true, "branch": true, "revision": true,
	"targetNamespace": true, "serviceAccount": true, "clientSecretName": true,
	"helmSecretName": true, "helmSecretNameForPaths": true, "helmRepoURLRegex": true,
	"caBundle": true, "insecureSkipTLSVerify": true, "paths": true, "targets": true,
	"paused": true, "disablePolling": true, "pollingInterval": true, "keepResources": true,
	"deleteNamespace": true, "correctDrift": true, "imageScanInterval": true,
	"imageScanCommit": true, "ociRegistry": true,
	"username": true, "password": true, "sshPrivateKey": true, "knownHosts": true,
}

func validateGitRepoRequest(body map[string]any) error {
	if mapString(body, "workspace", "") == "" {
		return fmt.Errorf("GitRepo 缺少 workspace")
	}
	for key := range body {
		if !fleetGitRepoAllowedFields[key] {
			return fmt.Errorf("GitRepo 不支持字段 %s", key)
		}
	}
	if raw, exists := body["repo"]; exists {
		repo, ok := raw.(string)
		if !ok || !allowedFleetGitRepoURL(repo) {
			return fmt.Errorf("GitRepo 仓库地址必须为 http(s)/ssh/git@/git:// 地址")
		}
	}
	for _, key := range []string{"branch", "revision", "targetNamespace", "serviceAccount", "clientSecretName", "helmSecretName", "helmSecretNameForPaths", "helmRepoURLRegex", "username", "password", "sshPrivateKey", "knownHosts"} {
		if raw, exists := body[key]; exists && raw != nil {
			if _, ok := raw.(string); !ok {
				return fmt.Errorf("字段 %s 必须是字符串", key)
			}
		}
	}
	if raw := mapString(body, "helmRepoURLRegex", ""); raw != "" {
		if _, err := regexp.Compile(raw); err != nil {
			return fmt.Errorf("helmRepoURLRegex 不是有效的正则表达式: %v", err)
		}
	}
	if raw, exists := body["paths"]; exists && raw != nil {
		paths, err := fleetStringList(raw)
		if err != nil {
			return fmt.Errorf("paths 必须是字符串数组")
		}
		for _, item := range paths {
			rawPath := strings.TrimSpace(item)
			clean := path.Clean(strings.ReplaceAll(rawPath, "\\", "/"))
			if rawPath == "" || strings.HasPrefix(rawPath, "/") || filepathLikeAbsolute(rawPath) || clean == ".." || strings.HasPrefix(clean, "../") {
				return fmt.Errorf("GitRepo path %q 超出仓库范围", item)
			}
		}
	}
	if raw, exists := body["targets"]; exists && raw != nil {
		targets, err := fleetTargetList(raw)
		if err != nil {
			return err
		}
		if len(targets) == 0 {
			return fmt.Errorf("GitRepo 至少需要一个 target")
		}
		for i, target := range targets {
			if err := validateFleetGitTarget(target, i); err != nil {
				return err
			}
		}
	} else {
		return fmt.Errorf("GitRepo 至少需要一个 target")
	}
	for _, key := range []string{"pollingInterval", "imageScanInterval"} {
		if raw := mapString(body, key, ""); raw != "" {
			duration, parseErr := time.ParseDuration(raw)
			if parseErr != nil || duration < time.Second {
				return fmt.Errorf("%s 必须是有效的 Go duration 且不小于 1s", key)
			}
			body[key] = duration.String()
		}
	}
	for _, key := range []string{"insecureSkipTLSVerify", "paused", "disablePolling", "keepResources", "deleteNamespace"} {
		if _, exists := body[key]; !exists {
			continue
		}
		value, ok := crud.Bool(body, key)
		if !ok {
			return fmt.Errorf("字段 %s 必须是布尔值", key)
		}
		body[key] = value
	}
	if raw, exists := body["caBundle"]; exists && raw != nil {
		text, ok := raw.(string)
		if !ok {
			return fmt.Errorf("caBundle 必须是 base64 或 PEM 字符串")
		}
		normalized, err := normalizeFleetCABundle(text)
		if err != nil {
			return err
		}
		body["caBundle"] = normalized
	}
	if raw, exists := body["correctDrift"]; exists && raw != nil {
		value, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("correctDrift 必须是对象")
		}
		for key := range value {
			if key != "enabled" && key != "force" && key != "keepFailHistory" {
				return fmt.Errorf("correctDrift 不支持字段 %s", key)
			}
		}
		for _, key := range []string{"enabled", "force", "keepFailHistory"} {
			if _, exists := value[key]; !exists {
				continue
			}
			parsed, ok := crud.Bool(value, key)
			if !ok {
				return fmt.Errorf("correctDrift.%s 必须是布尔值", key)
			}
			value[key] = parsed
		}
	}
	if raw, exists := body["imageScanCommit"]; exists && raw != nil {
		value, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("imageScanCommit 必须是对象")
		}
		for key := range value {
			if key != "authorName" && key != "authorEmail" && key != "messageTemplate" {
				return fmt.Errorf("imageScanCommit 不支持字段 %s", key)
			}
		}
		for key, item := range value {
			if item == nil {
				continue
			}
			if _, ok := item.(string); !ok {
				return fmt.Errorf("imageScanCommit.%s 必须是字符串", key)
			}
		}
	}
	if raw, exists := body["ociRegistry"]; exists && raw != nil {
		value, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("ociRegistry 必须是对象")
		}
		for key := range value {
			if key != "reference" && key != "authSecretName" && key != "basicHTTP" && key != "insecureSkipTLS" {
				return fmt.Errorf("ociRegistry 不支持字段 %s", key)
			}
		}
		if strings.TrimSpace(mapString(value, "reference", "")) == "" {
			return fmt.Errorf("ociRegistry.reference 不能为空")
		}
		for _, key := range []string{"basicHTTP", "insecureSkipTLS"} {
			if _, exists := value[key]; !exists {
				continue
			}
			parsed, ok := crud.Bool(value, key)
			if !ok {
				return fmt.Errorf("ociRegistry.%s 必须是布尔值", key)
			}
			value[key] = parsed
		}
	}
	return nil
}

func validateFleetGitTarget(target map[string]any, index int) error {
	for key := range target {
		switch key {
		case "name", "clusterName", "clusterSelector", "clusterGroup", "clusterGroupSelector":
		default:
			return fmt.Errorf("GitRepo target[%d] 不支持字段 %s", index, key)
		}
	}
	for _, key := range []string{"name", "clusterName", "clusterGroup"} {
		if raw, exists := target[key]; exists && raw != nil {
			if _, ok := raw.(string); !ok {
				return fmt.Errorf("GitRepo target[%d].%s 必须是字符串", index, key)
			}
		}
	}
	for _, key := range []string{"clusterSelector", "clusterGroupSelector"} {
		if raw, exists := target[key]; exists && raw != nil {
			selector, ok := raw.(map[string]any)
			if !ok || !selectorHasValue(selector) {
				return fmt.Errorf("GitRepo target[%d].%s 必须是有效的 LabelSelector", index, key)
			}
			for field := range selector {
				if field != "matchLabels" && field != "matchExpressions" {
					return fmt.Errorf("GitRepo target[%d].%s 不支持字段 %s", index, key, field)
				}
			}
		}
	}
	if mapString(target, "clusterName", "") != "" || mapString(target, "clusterGroup", "") != "" {
		return nil
	}
	if !selectorHasValue(target["clusterSelector"]) && !selectorHasValue(target["clusterGroupSelector"]) {
		return fmt.Errorf("GitRepo target[%d] 必须指定 clusterName、clusterGroup 或 selector", index)
	}
	return nil
}

func normalizeFleetCABundle(raw string) (string, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", nil
	}
	if strings.Contains(text, "-----BEGIN") {
		return base64.StdEncoding.EncodeToString([]byte(text)), nil
	}
	if _, err := base64.StdEncoding.DecodeString(text); err != nil {
		return "", fmt.Errorf("caBundle 必须是有效的 base64 或 PEM")
	}
	return text, nil
}

func filepathLikeAbsolute(raw string) bool {
	if len(raw) >= 2 && ((raw[0] >= 'A' && raw[0] <= 'Z') || (raw[0] >= 'a' && raw[0] <= 'z')) && raw[1] == ':' {
		return true
	}
	return strings.HasPrefix(raw, "\\\\")
}

func fleetStringList(value any) ([]string, error) {
	switch typed := value.(type) {
	case nil:
		return []string{}, nil
	case []string:
		return append([]string{}, typed...), nil
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			text, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("expected string")
			}
			out = append(out, text)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("expected string array")
	}
}

func fleetTargetList(value any) ([]map[string]any, error) {
	switch typed := value.(type) {
	case nil:
		return []map[string]any{}, nil
	case []map[string]any:
		return typed, nil
	case []any:
		out := make([]map[string]any, 0, len(typed))
		for _, item := range typed {
			target, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("GitRepo targets 必须是对象数组")
			}
			out = append(out, target)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("GitRepo targets 必须是对象数组")
	}
}

func selectorHasValue(value any) bool {
	selector, ok := value.(map[string]any)
	if !ok || len(selector) == 0 {
		return false
	}
	for _, key := range []string{"matchLabels", "matchExpressions"} {
		if item, exists := selector[key]; exists && item != nil {
			if nested, ok := item.(map[string]any); ok && len(nested) > 0 {
				return true
			}
			if list, ok := item.([]any); ok && len(list) > 0 {
				return true
			}
		}
	}
	return false
}

func fleetResourceView(kind string, obj *unstructured.Unstructured) map[string]any {
	if obj == nil {
		return map[string]any{}
	}
	spec, _ := obj.Object["spec"].(map[string]any)
	status, _ := obj.Object["status"].(map[string]any)
	if spec == nil {
		spec = map[string]any{}
	}
	if status == nil {
		status = map[string]any{}
	}
	conditions := fleetConditions(status)
	state := nestedString(status, "display", "state")
	message := nestedString(status, "display", "message")
	if message == "" && len(conditions) > 0 {
		message = mapString(conditions[len(conditions)-1], "message", "")
	}
	ready := fleetConditionTrue(obj.Object, "Ready")
	if state == "" && ready {
		state = "Ready"
	}
	view := map[string]any{
		"kind":            kind,
		"name":            obj.GetName(),
		"namespace":       obj.GetNamespace(),
		"uid":             string(obj.GetUID()),
		"generation":      obj.GetGeneration(),
		"resourceVersion": obj.GetResourceVersion(),
		"labels":          obj.GetLabels(),
		"annotations":     obj.GetAnnotations(),
		"createdAt":       formatFleetTime(obj.GetCreationTimestamp()),
		"spec":            spec,
		"status":          status,
		"conditions":      conditions,
		"state":           state,
		"message":         message,
		"ready":           ready,
	}
	switch kind {
	case "GitRepo":
		view["commit"] = mapString(status, "commit", "")
		view["gitJobStatus"] = mapString(status, "gitJobStatus", "")
		view["readyClusters"] = int64Value(status["readyClusters"])
		view["desiredReadyClusters"] = int64Value(status["desiredReadyClusters"])
		view["readyBundleDeployments"] = nestedString(status, "display", "readyBundleDeployments")
		view["error"] = boolValueFromAny(statusDisplay(status, "error"))
	case "Bundle":
		view["summary"] = statusMap(status, "summary")
		view["resourceCounts"] = statusMap(status, "resourceCounts")
		view["paused"] = mapBool(spec, "paused")
	case "BundleDeployment":
		modified, _ := status["modifiedStatus"].([]any)
		nonReady, _ := status["nonReadyStatus"].([]any)
		drift := len(modified) > 0
		if drift {
			view["state"] = "OutOfSync"
		}
		view["drift"] = drift
		view["nonModified"] = boolValueFromAny(status["nonModified"])
		view["modifiedStatus"] = modified
		view["nonReadyStatus"] = nonReady
		view["resourceCounts"] = statusMap(status, "resourceCounts")
		view["ready"] = boolValueFromAny(status["ready"])
		view["workspace"] = obj.GetLabels()["fleet.cattle.io/bundle-namespace"]
		view["bundleName"] = obj.GetLabels()["fleet.cattle.io/bundle-name"]
		view["cluster"] = obj.GetLabels()["fleet.cattle.io/cluster"]
		view["clusterNamespace"] = obj.GetLabels()["fleet.cattle.io/cluster-namespace"]
		view["correctDrift"] = mapMap(spec, "correctDrift")
	case "Cluster":
		view["agent"] = statusMap(status, "agent")
		view["summary"] = statusMap(status, "summary")
		view["readyGitRepos"] = int64Value(status["readyGitRepos"])
		view["desiredReadyGitRepos"] = int64Value(status["desiredReadyGitRepos"])
		view["readyBundles"] = nestedString(status, "display", "readyBundles")
	case "ClusterGroup":
		view["clusterCount"] = int64Value(status["clusterCount"])
		view["nonReadyClusterCount"] = int64Value(status["nonReadyClusterCount"])
		view["readyClusters"] = nestedString(status, "display", "readyClusters")
		view["readyBundles"] = nestedString(status, "display", "readyBundles")
		view["summary"] = statusMap(status, "summary")
	}
	return view
}

func fleetConditions(status map[string]any) []map[string]any {
	raw, _ := status["conditions"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		condition, ok := item.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, map[string]any{
			"type":               mapString(condition, "type", ""),
			"status":             mapString(condition, "status", ""),
			"reason":             mapString(condition, "reason", ""),
			"message":            mapString(condition, "message", ""),
			"lastUpdateTime":     mapString(condition, "lastUpdateTime", ""),
			"lastTransitionTime": mapString(condition, "lastTransitionTime", ""),
		})
	}
	return out
}

func statusDisplay(status map[string]any, key string) any {
	display, _ := status["display"].(map[string]any)
	return display[key]
}

func statusMap(status map[string]any, key string) map[string]any {
	value, _ := status[key].(map[string]any)
	if value == nil {
		return map[string]any{}
	}
	return value
}

func mapMap(source map[string]any, key string) map[string]any {
	value, _ := source[key].(map[string]any)
	if value == nil {
		return map[string]any{}
	}
	return value
}

func mapBool(source map[string]any, key string) bool {
	value, _ := source[key].(bool)
	return value
}

func boolValueFromAny(value any) bool {
	result, _ := value.(bool)
	return result
}

func int64Value(value any) int64 {
	switch typed := value.(type) {
	case int64:
		return typed
	case int:
		return int64(typed)
	case float64:
		return int64(typed)
	case json.Number:
		n, _ := typed.Int64()
		return n
	default:
		return 0
	}
}

func formatFleetTime(value metav1.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

func fleetPauseGitRepo(ctx context.Context, clients *kubeclient.Clients, namespace, name string, paused bool) (map[string]any, error) {
	patch, _ := json.Marshal(map[string]any{"spec": map[string]any{"paused": paused}})
	updated, err := clients.Dynamic.Resource(gvrFleetGitRepos).Namespace(namespace).Patch(
		ctx, name, types.MergePatchType, patch, metav1.PatchOptions{},
	)
	if err != nil {
		return nil, err
	}
	return fleetResourceView("GitRepo", updated), nil
}

func fleetSyncGitRepo(ctx context.Context, clients *kubeclient.Clients, namespace, name string) (map[string]any, error) {
	current, err := clients.Dynamic.Resource(gvrFleetGitRepos).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	generation, _, _ := unstructured.NestedInt64(current.Object, "spec", "forceSyncGeneration")
	patch, _ := json.Marshal(map[string]any{"spec": map[string]any{"forceSyncGeneration": generation + 1}})
	updated, err := clients.Dynamic.Resource(gvrFleetGitRepos).Namespace(namespace).Patch(
		ctx, name, types.MergePatchType, patch, metav1.PatchOptions{},
	)
	if err != nil {
		return nil, err
	}
	return fleetResourceView("GitRepo", updated), nil
}

func fleetCorrectBundleDeploymentDrift(ctx context.Context, clients *kubeclient.Clients, namespace, name string, enabled bool) (map[string]any, error) {
	current, err := clients.Dynamic.Resource(gvrFleetBundleDeployments).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	labels := current.GetLabels()
	repoName := strings.TrimSpace(labels["fleet.cattle.io/repo-name"])
	workspace := strings.TrimSpace(labels["fleet.cattle.io/bundle-namespace"])
	if repoName != "" && workspace != "" {
		patch, _ := json.Marshal(map[string]any{"spec": map[string]any{"correctDrift": map[string]any{"enabled": enabled}}})
		if _, err := clients.Dynamic.Resource(gvrFleetGitRepos).Namespace(workspace).Patch(
			ctx, repoName, types.MergePatchType, patch, metav1.PatchOptions{},
		); err != nil {
			return nil, fmt.Errorf("更新父 GitRepo %s/%s 漂移策略失败: %w", workspace, repoName, err)
		}
		view := fleetResourceView("BundleDeployment", current)
		view["requestedCorrectDrift"] = enabled
		view["correctDriftTarget"] = "GitRepo/" + workspace + "/" + repoName
		return view, nil
	}
	patch, _ := json.Marshal(map[string]any{"spec": map[string]any{"correctDrift": map[string]any{"enabled": enabled}}})
	updated, err := clients.Dynamic.Resource(gvrFleetBundleDeployments).Namespace(namespace).Patch(
		ctx, name, types.MergePatchType, patch, metav1.PatchOptions{},
	)
	if err != nil {
		return nil, err
	}
	return fleetResourceView("BundleDeployment", updated), nil
}

func listFleetBundleDeployments(ctx context.Context, clients *kubeclient.Clients, workspace string) ([]map[string]any, error) {
	list, err := clients.Dynamic.Resource(gvrFleetBundleDeployments).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	rows := make([]map[string]any, 0)
	for i := range list.Items {
		item := &list.Items[i]
		if item.GetLabels()["fleet.cattle.io/bundle-namespace"] != workspace {
			continue
		}
		rows = append(rows, fleetResourceView("BundleDeployment", item))
	}
	sort.Slice(rows, func(i, j int) bool {
		left := mapString(rows[i], "cluster", "") + "/" + mapString(rows[i], "bundleName", "") + "/" + mapString(rows[i], "name", "")
		right := mapString(rows[j], "cluster", "") + "/" + mapString(rows[j], "bundleName", "") + "/" + mapString(rows[j], "name", "")
		return left < right
	})
	return rows, nil
}

func fleetGitRepoSecretName(repoName, kind string) string {
	sum := sha1.Sum([]byte(kind + ":" + repoName))
	return "kcloude-fleet-git-" + hex.EncodeToString(sum[:])[:12]
}

func ensureFleetGitRepoSecret(ctx context.Context, clients *kubeclient.Clients, workspace, repoName string, body map[string]any) (string, error) {
	if existing := mapString(body, "clientSecretName", ""); existing != "" {
		return existing, nil
	}
	username := mapString(body, "username", "")
	password, hasPassword := body["password"].(string)
	privateKey, hasPrivateKey := body["sshPrivateKey"].(string)
	hasPassword = hasPassword && strings.TrimSpace(password) != ""
	hasPrivateKey = hasPrivateKey && strings.TrimSpace(privateKey) != ""
	if username == "" && !hasPassword && !hasPrivateKey {
		return "", nil
	}
	kind := "basic"
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      fleetGitRepoSecretName(repoName, kind),
			Namespace: workspace,
			Labels: map[string]string{
				fleetManagedLabel: "true",
			},
			Annotations: map[string]string{"kcloude.io/fleet-gitrepo": repoName},
		},
	}
	if hasPrivateKey {
		kind = "ssh"
		secret.Name = fleetGitRepoSecretName(repoName, kind)
		secret.Type = corev1.SecretTypeSSHAuth
		secret.Data = map[string][]byte{
			corev1.SSHAuthPrivateKey: []byte(privateKey),
		}
		if knownHosts := mapString(body, "knownHosts", ""); knownHosts != "" {
			secret.Data["known_hosts"] = []byte(knownHosts)
		}
	} else {
		secret.Type = corev1.SecretTypeBasicAuth
		secret.Data = map[string][]byte{
			corev1.BasicAuthUsernameKey: []byte(username),
			corev1.BasicAuthPasswordKey: []byte(password),
		}
	}
	existing, err := clients.Kube.CoreV1().Secrets(workspace).Get(ctx, secret.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		if _, err := clients.Kube.CoreV1().Secrets(workspace).Create(ctx, secret, metav1.CreateOptions{}); err != nil {
			return "", fmt.Errorf("创建 GitRepo 凭据 Secret 失败: %w", err)
		}
		return secret.Name, nil
	}
	if err != nil {
		return "", fmt.Errorf("读取 GitRepo 凭据 Secret 失败: %w", err)
	}
	existing.Type = secret.Type
	existing.Data = secret.Data
	existing.Labels = secret.Labels
	existing.Annotations = secret.Annotations
	if _, err := clients.Kube.CoreV1().Secrets(workspace).Update(ctx, existing, metav1.UpdateOptions{}); err != nil {
		return "", fmt.Errorf("更新 GitRepo 凭据 Secret 失败: %w", err)
	}
	return secret.Name, nil
}

func validateFleetGitRepoSecrets(ctx context.Context, clients *kubeclient.Clients, workspace string, body map[string]any) error {
	if clients == nil || clients.Kube == nil {
		return nil
	}
	hasCredentials := strings.TrimSpace(mapString(body, "username", "")) != "" ||
		strings.TrimSpace(mapString(body, "password", "")) != "" ||
		strings.TrimSpace(mapString(body, "sshPrivateKey", "")) != ""
	check := func(field, name string) error {
		name = strings.TrimSpace(name)
		if name == "" {
			return nil
		}
		if _, err := clients.Kube.CoreV1().Secrets(workspace).Get(ctx, name, metav1.GetOptions{}); err != nil {
			if apierrors.IsNotFound(err) {
				return fmt.Errorf("%s 引用的 Secret %s/%s 不存在", field, workspace, name)
			}
			return fmt.Errorf("读取 %s 引用的 Secret 失败: %w", field, err)
		}
		return nil
	}
	if !hasCredentials {
		if err := check("clientSecretName", mapString(body, "clientSecretName", "")); err != nil {
			return err
		}
	}
	if err := check("helmSecretName", mapString(body, "helmSecretName", "")); err != nil {
		return err
	}
	if err := check("helmSecretNameForPaths", mapString(body, "helmSecretNameForPaths", "")); err != nil {
		return err
	}
	if oci, ok := body["ociRegistry"].(map[string]any); ok {
		if err := check("ociRegistry.authSecretName", mapString(oci, "authSecretName", "")); err != nil {
			return err
		}
	}
	return nil
}

func deleteFleetGitRepoSecret(ctx context.Context, clients *kubeclient.Clients, workspace, repoName, secretName string) {
	if secretName == "" {
		return
	}
	secret, err := clients.Kube.CoreV1().Secrets(workspace).Get(ctx, secretName, metav1.GetOptions{})
	if err != nil || secret.Labels[fleetManagedLabel] != "true" || secret.Annotations["kcloude.io/fleet-gitrepo"] != repoName {
		return
	}
	_ = clients.Kube.CoreV1().Secrets(workspace).Delete(ctx, secretName, metav1.DeleteOptions{})
}

func gitRepoSpecFromRequest(existing map[string]any, body map[string]any, secretName string) map[string]any {
	spec := cloneFleetMap(existing)
	if spec == nil {
		spec = map[string]any{}
	}
	if value := mapString(body, "repo", ""); value != "" {
		spec["repo"] = value
	}
	for _, key := range []string{"branch", "revision", "targetNamespace", "serviceAccount", "pollingInterval", "imageScanInterval", "helmSecretName", "helmSecretNameForPaths", "helmRepoURLRegex"} {
		if raw, exists := body[key]; exists {
			if raw == nil || strings.TrimSpace(fmt.Sprint(raw)) == "" {
				delete(spec, key)
			} else {
				spec[key] = strings.TrimSpace(fmt.Sprint(raw))
			}
		}
	}
	if raw, exists := body["paths"]; exists {
		paths, _ := fleetStringList(raw)
		spec["paths"] = paths
	}
	if raw, exists := body["targets"]; exists {
		targets, _ := fleetTargetList(raw)
		spec["targets"] = targets
	}
	for _, key := range []string{"insecureSkipTLSVerify", "paused", "disablePolling", "keepResources", "deleteNamespace"} {
		if value, exists := body[key]; exists {
			spec[key] = boolValueFromAny(value)
		}
	}
	if raw, exists := body["caBundle"]; exists {
		if raw == nil || strings.TrimSpace(fmt.Sprint(raw)) == "" {
			delete(spec, "caBundle")
		} else {
			spec["caBundle"] = strings.TrimSpace(fmt.Sprint(raw))
		}
	}
	if raw, exists := body["correctDrift"]; exists {
		if raw == nil {
			delete(spec, "correctDrift")
		} else if value, ok := raw.(map[string]any); ok {
			spec["correctDrift"] = value
		}
	}
	if raw, exists := body["imageScanCommit"]; exists {
		if raw == nil {
			delete(spec, "imageScanCommit")
		} else if value, ok := raw.(map[string]any); ok {
			spec["imageScanCommit"] = value
		}
	}
	if raw, exists := body["ociRegistry"]; exists {
		if raw == nil {
			delete(spec, "ociRegistry")
		} else if value, ok := raw.(map[string]any); ok {
			spec["ociRegistry"] = value
		}
	}
	if raw, exists := body["clientSecretName"]; exists {
		if raw == nil || strings.TrimSpace(fmt.Sprint(raw)) == "" {
			delete(spec, "clientSecretName")
		} else {
			spec["clientSecretName"] = strings.TrimSpace(fmt.Sprint(raw))
		}
	}
	if secretName != "" {
		spec["clientSecretName"] = secretName
	}
	return spec
}

func cloneFleetMap(source map[string]any) map[string]any {
	if source == nil {
		return nil
	}
	raw, err := json.Marshal(source)
	if err != nil {
		return nil
	}
	out := map[string]any{}
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

func fleetWorkspaceRows(ctx context.Context, clients *kubeclient.Clients) ([]map[string]any, error) {
	namespaces, err := clients.Kube.CoreV1().Namespaces().List(ctx, metav1.ListOptions{LabelSelector: fleetWorkspaceLabel + "=true"})
	if err != nil {
		return nil, err
	}
	rows := make([]map[string]any, 0, len(namespaces.Items)+1)
	seen := map[string]bool{}
	for i := range namespaces.Items {
		ns := &namespaces.Items[i]
		seen[ns.Name] = true
		rows = append(rows, map[string]any{
			"name":        ns.Name,
			"description": ns.Annotations["kcloude.io/description"],
			"reserved":    ns.Name == fleetLocalNamespace,
			"createdAt":   formatFleetTime(ns.CreationTimestamp),
		})
	}
	if !seen[fleetLocalNamespace] {
		if ns, getErr := clients.Kube.CoreV1().Namespaces().Get(ctx, fleetLocalNamespace, metav1.GetOptions{}); getErr == nil {
			rows = append(rows, map[string]any{
				"name":        ns.Name,
				"description": "Fleet 本地管理集群 Workspace",
				"reserved":    true,
				"createdAt":   formatFleetTime(ns.CreationTimestamp),
			})
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		return mapString(rows[i], "name", "") < mapString(rows[j], "name", "")
	})
	return rows, nil
}

func visibleFleetWorkspaces(rows []map[string]any, admin bool) []map[string]any {
	if admin {
		return rows
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if mapString(row, "name", "") == fleetLocalNamespace {
			continue
		}
		out = append(out, row)
	}
	return out
}

func createFleetWorkspace(ctx context.Context, clients *kubeclient.Clients, name, description string) (map[string]any, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("Workspace 名称不能为空")
	}
	if name == fleetLocalNamespace {
		return nil, fmt.Errorf("fleet-local 是 Fleet 保留 Workspace")
	}
	if errors := validation.IsDNS1123Label(name); len(errors) > 0 {
		return nil, fmt.Errorf("Workspace 名称无效: %s", strings.Join(errors, "; "))
	}
	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name:   name,
			Labels: map[string]string{fleetWorkspaceLabel: "true"},
			Annotations: map[string]string{
				"kcloude.io/description": strings.TrimSpace(description),
			},
		},
	}
	created, err := clients.Kube.CoreV1().Namespaces().Create(ctx, ns, metav1.CreateOptions{})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"name":        created.Name,
		"description": created.Annotations["kcloude.io/description"],
		"reserved":    false,
		"createdAt":   formatFleetTime(created.CreationTimestamp),
	}, nil
}

func deleteFleetWorkspace(ctx context.Context, clients *kubeclient.Clients, name string) error {
	if name == fleetLocalNamespace {
		return fmt.Errorf("fleet-local 是 Fleet 保留 Workspace，不能删除")
	}
	ns, err := clients.Kube.CoreV1().Namespaces().Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if ns.Labels[fleetWorkspaceLabel] != "true" {
		return fmt.Errorf("Namespace %s 不是 Kcloude 管理的 Fleet Workspace", name)
	}
	return clients.Kube.CoreV1().Namespaces().Delete(ctx, name, metav1.DeleteOptions{})
}

func ensureFleetNamespace(ctx context.Context, clients *kubeclient.Clients, name, description string) error {
	if _, err := clients.Kube.CoreV1().Namespaces().Get(ctx, name, metav1.GetOptions{}); err == nil {
		return nil
	} else if !apierrors.IsNotFound(err) {
		return err
	}
	_, err := createFleetWorkspace(ctx, clients, name, description)
	return err
}

func registerFleetCluster(ctx context.Context, clients *kubeclient.Clients, managementCluster, targetCluster, workspace, fleetName string) (map[string]any, error) {
	targetCluster = strings.TrimSpace(targetCluster)
	workspace = strings.TrimSpace(workspace)
	if targetCluster == "" || workspace == "" {
		return nil, fmt.Errorf("目标集群和 Workspace 不能为空")
	}
	if workspace == fleetLocalNamespace {
		return nil, fmt.Errorf("fleet-local 由 Fleet bootstrap 自动注册，不能手工绑定目标集群")
	}
	if targetCluster == managementCluster {
		return nil, fmt.Errorf("Fleet 管理集群本地目标由 bootstrap 自动注册，不能重复绑定到其他 Workspace")
	}
	if fleetName == "" {
		fleetName = targetCluster
	}
	if errors := validation.IsDNS1123Subdomain(fleetName); len(errors) > 0 {
		return nil, fmt.Errorf("Fleet Cluster 名称无效: %s", strings.Join(errors, "; "))
	}
	ns, err := clients.Kube.CoreV1().Namespaces().Get(ctx, workspace, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("Workspace %s 不存在或不可访问: %w", workspace, err)
	}
	if ns.Labels[fleetWorkspaceLabel] != "true" {
		return nil, fmt.Errorf("Namespace %s 不是 Kcloude 管理的 Fleet Workspace", workspace)
	}
	kubeconfig, _, err := kubeclient.FetchClusterKubeconfig(ctx, targetCluster)
	if err != nil {
		return nil, fmt.Errorf("读取目标集群 %s kubeconfig 失败: %w", targetCluster, err)
	}
	secretName := "kcloude-fleet-target-" + fleetGitRepoSecretHash(targetCluster)
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      secretName,
			Namespace: workspace,
			Labels: map[string]string{
				fleetManagedLabel: "true",
			},
			Annotations: map[string]string{"kcloude.io/fleet-cluster": fleetName},
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{fleetRepoSecretKey: []byte(kubeconfig)},
	}
	if existing, getErr := clients.Kube.CoreV1().Secrets(workspace).Get(ctx, secretName, metav1.GetOptions{}); getErr == nil {
		existing.Data = secret.Data
		existing.Labels = secret.Labels
		existing.Annotations = secret.Annotations
		if _, err := clients.Kube.CoreV1().Secrets(workspace).Update(ctx, existing, metav1.UpdateOptions{}); err != nil {
			return nil, err
		}
	} else if apierrors.IsNotFound(getErr) {
		if _, err := clients.Kube.CoreV1().Secrets(workspace).Create(ctx, secret, metav1.CreateOptions{}); err != nil {
			return nil, fmt.Errorf("创建 Fleet 目标凭据 Secret 失败: %w", err)
		}
	} else {
		return nil, getErr
	}
	object := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": fleetGroup + "/" + fleetAPIVersion,
		"kind":       "Cluster",
		"metadata": map[string]any{
			"name":      fleetName,
			"namespace": workspace,
			"labels": map[string]any{
				fleetManagedLabel: "true",
			},
		},
		"spec": map[string]any{
			"kubeConfigSecret":          secretName,
			"kubeConfigSecretNamespace": workspace,
		},
	}}
	created, err := clients.Dynamic.Resource(gvrFleetClusters).Namespace(workspace).Create(ctx, object, metav1.CreateOptions{})
	if err != nil {
		if apierrors.IsAlreadyExists(err) {
			return nil, fmt.Errorf("Fleet Cluster %s/%s 已存在", workspace, fleetName)
		}
		return nil, fmt.Errorf("注册 Fleet 目标集群失败: %w", err)
	}
	return fleetResourceView("Cluster", created), nil
}

func deleteFleetCluster(ctx context.Context, clients *kubeclient.Clients, namespace, name string) (map[string]any, error) {
	namespace = strings.TrimSpace(namespace)
	name = strings.TrimSpace(name)
	if namespace == fleetLocalNamespace {
		return nil, fmt.Errorf("fleet-local 的本地目标由 Fleet bootstrap 管理，不能通过目标移除接口删除")
	}
	if clients == nil || clients.Dynamic == nil {
		return nil, fmt.Errorf("Kubernetes 客户端不可用")
	}
	current, err := clients.Dynamic.Resource(gvrFleetClusters).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	spec := mapMap(current.Object, "spec")
	secretName := mapString(spec, "kubeConfigSecret", "")
	secretNamespace := mapString(spec, "kubeConfigSecretNamespace", namespace)
	if err := clients.Dynamic.Resource(gvrFleetClusters).Namespace(namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil {
		return nil, fmt.Errorf("删除 Fleet Cluster %s/%s 失败: %w", namespace, name, err)
	}
	secretDeleted := false
	if secretName != "" && clients.Kube != nil {
		secret, getErr := clients.Kube.CoreV1().Secrets(secretNamespace).Get(ctx, secretName, metav1.GetOptions{})
		if getErr == nil && secret.Labels[fleetManagedLabel] == "true" && secret.Annotations["kcloude.io/fleet-cluster"] == name {
			if err := clients.Kube.CoreV1().Secrets(secretNamespace).Delete(ctx, secretName, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
				return nil, fmt.Errorf("删除 Fleet 目标凭据 Secret 失败: %w", err)
			}
			secretDeleted = true
		}
	}
	return map[string]any{
		"namespace":     namespace,
		"name":          name,
		"deleted":       true,
		"secretDeleted": secretDeleted,
	}, nil
}

func fleetGitRepoSecretHash(value string) string {
	sum := sha1.Sum([]byte(strings.TrimSpace(value)))
	return hex.EncodeToString(sum[:])[:12]
}
