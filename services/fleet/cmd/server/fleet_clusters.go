package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

const (
	fleetTargetServiceAccount = "kcloude-fleet-target"
	fleetTargetNamespace      = "kcloude-system"
	fleetTargetLabel          = "kcloude.io/fleet-target"
	fleetClusterIDLabel       = "kcloude.io/cluster-id"
	fleetClusterNameLabel     = "kcloude.io/cluster-name"
	fleetClusterDisplayLabel  = "kcloude.io/cluster-display-name"
	fleetTokenExpiresKey      = "kcloude.io/fleet-token-expires-at"
	fleetTokenTTLKey          = "kcloude.io/fleet-token-ttl-seconds"
	fleetTokenRenewBeforeKey  = "kcloude.io/fleet-token-renew-before-seconds"
)

var fleetClusterAllowedFields = map[string]bool{
	"cluster": true, "workspace": true, "name": true,
	"agentEnvVars": true, "agentNamespace": true, "privateRepoURL": true,
	"templateValues": true, "agentTolerations": true, "agentAffinity": true,
	"agentResources": true, "hostNetwork": true, "redeployAgentGeneration": true,
}

func fleetTokenTTL() time.Duration {
	raw := strings.TrimSpace(config.Get("FLEET_TARGET_TOKEN_TTL", "1h"))
	ttl, err := time.ParseDuration(raw)
	if err != nil || ttl < 10*time.Minute {
		return time.Hour
	}
	return ttl
}

func fleetTokenRenewBefore() time.Duration {
	raw := strings.TrimSpace(config.Get("FLEET_TARGET_TOKEN_RENEW_BEFORE", "20m"))
	value, err := time.ParseDuration(raw)
	if err != nil || value <= 0 {
		return 20 * time.Minute
	}
	ttl := fleetTokenTTL()
	if value >= ttl {
		return ttl / 2
	}
	return value
}

func fleetTokenRenewInterval() time.Duration {
	raw := strings.TrimSpace(config.Get("FLEET_TARGET_TOKEN_RENEW_INTERVAL", "1m"))
	value, err := time.ParseDuration(raw)
	if err != nil || value < 5*time.Second {
		return time.Minute
	}
	return value
}

func callClusterInternal(ctx context.Context, method, path string, payload any, out any) error {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	target := strings.TrimRight(config.Get("SVC_CLUSTER", "http://127.0.0.1:9001"), "/") + path
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("集群服务不可用: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var envelope struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return fmt.Errorf("解析集群服务响应失败: %w", err)
	}
	if resp.StatusCode >= 300 || envelope.Code != 0 {
		message := strings.TrimSpace(envelope.Message)
		if message == "" {
			message = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return fmt.Errorf("%s", message)
	}
	if out != nil && len(envelope.Data) > 0 {
		if err := json.Unmarshal(envelope.Data, out); err != nil {
			return fmt.Errorf("解析集群服务数据失败: %w", err)
		}
	}
	return nil
}

func fetchClusterMetadata(ctx context.Context, cluster string) (map[string]any, error) {
	var out map[string]any
	if err := callClusterInternal(ctx, http.MethodGet, "/internal/clusters/"+url.PathEscape(cluster), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func updateClusterFleetRegistration(ctx context.Context, cluster, workspace, status, fleetClusterName, errText string) error {
	if err := callClusterInternal(ctx, http.MethodPost, "/internal/clusters/"+url.PathEscape(cluster)+"/fleet-registration", map[string]any{
		"workspace": workspace, "status": status, "fleetClusterName": fleetClusterName, "error": errText,
	}, nil); err != nil {
		logger.Printf("[fleet] 更新集群 %s Fleet 注册状态失败: %v", cluster, err)
		return err
	}
	return nil
}

func auditFleet(actor, action, cluster, detail, result string) {
	go func() {
		payload, _ := json.Marshal(map[string]any{
			"actor": actor, "action": action, "resource": "fleet", "cluster": cluster,
			"detail": detail, "result": result,
		})
		target := strings.TrimRight(config.Get("SVC_SECURITY", "http://127.0.0.1:9006"), "/") + "/internal/audit"
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(payload))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
		resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
		if err != nil {
			logger.Printf("[fleet] 写入 Fleet 审计失败: %v", err)
			return
		}
		_ = resp.Body.Close()
	}()
}

func authorizeFleetClusterOwner(ctx context.Context, actor, cluster string) error {
	payload, _ := json.Marshal(map[string]any{
		"actor": actor, "method": http.MethodPost,
		"path": "/api/cluster/clusters/1/fleetWorkspace", "cluster": cluster,
	})
	target := strings.TrimRight(config.Get("SVC_SECURITY", "http://127.0.0.1:9006"), "/") + "/internal/rbac/authorize"
	reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("权限服务不可用: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	var parsed struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Allowed bool   `json:"allowed"`
			Reason  string `json:"reason"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || resp.StatusCode >= 300 || parsed.Code != 0 {
		return fmt.Errorf("权限评估失败")
	}
	if !parsed.Data.Allowed {
		reason := parsed.Data.Reason
		if reason == "" {
			reason = "只有 cluster-owner 可以注册集群到 Fleet"
		}
		return fmt.Errorf("%s", reason)
	}
	return nil
}

func fleetInstalled(ctx context.Context, clients *kubeclient.Clients) bool {
	installed, _ := fleetInstalledWithError(ctx, clients)
	return installed
}

func fleetInstalledWithError(ctx context.Context, clients *kubeclient.Clients) (bool, error) {
	if clients == nil || clients.Kube == nil {
		return false, fmt.Errorf("Kubernetes 客户端不可用")
	}
	resources, err := clients.Kube.Discovery().ServerResourcesForGroupVersion(fleetGroup + "/" + fleetAPIVersion)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return resources != nil, nil
}

func listFleetWorkspaceNames(ctx context.Context, clients *kubeclient.Clients) ([]string, error) {
	namespaces, err := clients.Kube.CoreV1().Namespaces().List(ctx, metav1.ListOptions{LabelSelector: fleetWorkspaceLabel + "=true"})
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	names := make([]string, 0, len(namespaces.Items)+1)
	for i := range namespaces.Items {
		name := namespaces.Items[i].Name
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	if !seen[fleetLocalNamespace] {
		if _, err := clients.Kube.CoreV1().Namespaces().Get(ctx, fleetLocalNamespace, metav1.GetOptions{}); err == nil {
			names = append(names, fleetLocalNamespace)
		}
	}
	return names, nil
}

type fleetClusterRef struct {
	workspace string
	name      string
	clusterID string
	cluster   string
}

func findFleetClusterRegistrations(ctx context.Context, clients *kubeclient.Clients, clusterID, clusterName string) ([]fleetClusterRef, error) {
	workspaces, err := listFleetWorkspaceNames(ctx, clients)
	if err != nil {
		return nil, err
	}
	refs := make([]fleetClusterRef, 0)
	for _, workspace := range workspaces {
		list, listErr := clients.Dynamic.Resource(gvrFleetClusters).Namespace(workspace).List(ctx, metav1.ListOptions{})
		if listErr != nil {
			if apierrors.IsNotFound(listErr) {
				continue
			}
			return nil, listErr
		}
		for i := range list.Items {
			item := &list.Items[i]
			labels := item.GetLabels()
			spec, _ := item.Object["spec"].(map[string]any)
			clientID := strings.TrimSpace(mapString(spec, "clientID", ""))
			if clusterID != "" && (clientID == clusterID || labels[fleetClusterIDLabel] == clusterID) {
				refs = append(refs, fleetClusterRef{workspace: workspace, name: item.GetName(), clusterID: clientID, cluster: labels[fleetClusterNameLabel]})
				continue
			}
			if clusterName != "" && (labels[fleetClusterNameLabel] == clusterName || item.GetName() == clusterName) {
				refs = append(refs, fleetClusterRef{workspace: workspace, name: item.GetName(), clusterID: clientID, cluster: labels[fleetClusterNameLabel]})
			}
		}
	}
	return refs, nil
}

func fleetTargetSecretName(clusterID, clusterName string) string {
	key := strings.TrimSpace(clusterID)
	if key == "" {
		key = strings.TrimSpace(clusterName)
	}
	return "kcloude-fleet-target-" + fleetGitRepoSecretHash(key)
}

func buildAgentKubeconfig(apiServer, caData, token string) (string, error) {
	apiServer = strings.TrimRight(strings.TrimSpace(apiServer), "/")
	if apiServer == "" {
		return "", fmt.Errorf("Agent 未上报 API Server 地址，无法生成 kubeconfig")
	}
	caBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(caData))
	if err != nil || len(caBytes) == 0 {
		return "", fmt.Errorf("Agent 未上报有效的 CA 数据，无法生成 kubeconfig")
	}
	cfg := clientcmdapi.Config{
		Clusters: map[string]*clientcmdapi.Cluster{
			"cluster": {Server: apiServer, CertificateAuthorityData: caBytes},
		},
		AuthInfos: map[string]*clientcmdapi.AuthInfo{
			"user": {Token: token},
		},
		Contexts: map[string]*clientcmdapi.Context{
			"context": {Cluster: "cluster", AuthInfo: "user"},
		},
		CurrentContext: "context",
	}
	raw, err := clientcmd.Write(cfg)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func ensureFleetTargetServiceAccount(ctx context.Context, targetCluster string) (string, time.Time, error) {
	clients, err := kubeclient.ClientsForCluster(ctx, targetCluster)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("连接目标集群失败: %w", err)
	}
	if _, err := clients.Kube.CoreV1().Namespaces().Get(ctx, fleetTargetNamespace, metav1.GetOptions{}); apierrors.IsNotFound(err) {
		if _, createErr := clients.Kube.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: fleetTargetNamespace}}, metav1.CreateOptions{}); createErr != nil && !apierrors.IsAlreadyExists(createErr) {
			return "", time.Time{}, fmt.Errorf("创建 %s 命名空间失败: %w", fleetTargetNamespace, createErr)
		}
	} else if err != nil {
		return "", time.Time{}, fmt.Errorf("读取 %s 命名空间失败: %w", fleetTargetNamespace, err)
	}
	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: fleetTargetServiceAccount, Namespace: fleetTargetNamespace}}
	if _, err := clients.Kube.CoreV1().ServiceAccounts(fleetTargetNamespace).Get(ctx, fleetTargetServiceAccount, metav1.GetOptions{}); apierrors.IsNotFound(err) {
		if _, err := clients.Kube.CoreV1().ServiceAccounts(fleetTargetNamespace).Create(ctx, sa, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
			return "", time.Time{}, fmt.Errorf("创建 Fleet 目标 ServiceAccount 失败: %w", err)
		}
	} else if err != nil {
		return "", time.Time{}, fmt.Errorf("读取 Fleet 目标 ServiceAccount 失败: %w", err)
	}
	crb := &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: fleetTargetServiceAccount},
		RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "cluster-admin"},
		Subjects:   []rbacv1.Subject{{Kind: "ServiceAccount", Name: fleetTargetServiceAccount, Namespace: fleetTargetNamespace}},
	}
	if _, err := clients.Kube.RbacV1().ClusterRoleBindings().Get(ctx, fleetTargetServiceAccount, metav1.GetOptions{}); apierrors.IsNotFound(err) {
		if _, err := clients.Kube.RbacV1().ClusterRoleBindings().Create(ctx, crb, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
			return "", time.Time{}, fmt.Errorf("创建 Fleet 目标 ClusterRoleBinding 失败: %w", err)
		}
	} else if err != nil {
		return "", time.Time{}, fmt.Errorf("读取 Fleet 目标 ClusterRoleBinding 失败: %w", err)
	}
	ttl := int64(fleetTokenTTL().Seconds())
	tokenRequest, err := clients.Kube.CoreV1().ServiceAccounts(fleetTargetNamespace).CreateToken(ctx, fleetTargetServiceAccount, &authenticationv1.TokenRequest{
		Spec: authenticationv1.TokenRequestSpec{ExpirationSeconds: &ttl},
	}, metav1.CreateOptions{})
	if err != nil {
		return "", time.Time{}, fmt.Errorf("创建 Fleet 目标 TokenRequest 失败: %w", err)
	}
	return tokenRequest.Status.Token, tokenRequest.Status.ExpirationTimestamp.Time, nil
}

func fleetClusterSpecFromBody(body map[string]any, clusterID, secretName, workspace string) map[string]any {
	spec := map[string]any{
		"clientID":                  clusterID,
		"kubeConfigSecret":          secretName,
		"kubeConfigSecretNamespace": workspace,
	}
	for _, key := range []string{"agentEnvVars", "agentNamespace", "privateRepoURL", "templateValues", "agentTolerations", "agentAffinity", "agentResources", "hostNetwork", "redeployAgentGeneration"} {
		if value, exists := body[key]; exists && value != nil {
			spec[key] = value
		}
	}
	return spec
}

func registerFleetClusterInternal(ctx context.Context, clients *kubeclient.Clients, settings map[string]any, targetCluster, workspace, fleetName string, body map[string]any, allowExisting bool) (map[string]any, error) {
	targetCluster = strings.TrimSpace(targetCluster)
	workspace = strings.TrimSpace(workspace)
	if targetCluster == "" || workspace == "" {
		return nil, fmt.Errorf("目标集群和 Workspace 不能为空")
	}
	if !fleetInstalled(ctx, clients) {
		return nil, fmt.Errorf("Fleet 尚未安装，无法注册集群")
	}
	managementCluster := mapString(settings, "managementCluster", "")
	if targetCluster == managementCluster {
		return map[string]any{
			"registered": true, "skipped": true, "workspace": fleetLocalNamespace,
			"fleetClusterName": "local", "reason": "管理集群由 Fleet bootstrap 自动注册",
		}, nil
	}
	if workspace == fleetLocalNamespace {
		return nil, fmt.Errorf("fleet-local 由 Fleet bootstrap 自动注册，不能手工绑定目标集群")
	}
	if fleetName == "" {
		fleetName = targetCluster
	}
	if problems := validation.IsDNS1123Subdomain(fleetName); len(problems) > 0 {
		return nil, fmt.Errorf("Fleet Cluster 名称无效: %s", strings.Join(problems, "; "))
	}
	metadata, err := fetchClusterMetadata(ctx, targetCluster)
	if err != nil {
		return nil, fmt.Errorf("读取目标集群 %s 元数据失败: %w", targetCluster, err)
	}
	clusterID := strings.TrimSpace(mapString(metadata, "clusterId", ""))
	if clusterID == "" {
		clusterID = targetCluster
	}
	refs, err := findFleetClusterRegistrations(ctx, clients, clusterID, targetCluster)
	if err != nil {
		return nil, err
	}
	for _, ref := range refs {
		if allowExisting && ref.workspace == workspace && ref.name == fleetName {
			existing, getErr := clients.Dynamic.Resource(gvrFleetClusters).Namespace(workspace).Get(ctx, fleetName, metav1.GetOptions{})
			if getErr == nil {
				return map[string]any{"registered": true, "workspace": workspace, "fleetClusterName": fleetName, "resource": fleetResourceView("Cluster", existing)}, nil
			}
		}
		return nil, fmt.Errorf("集群 %s 已注册到 Fleet Workspace %s（%s），不能重复注册", targetCluster, ref.workspace, ref.name)
	}
	ns, err := clients.Kube.CoreV1().Namespaces().Get(ctx, workspace, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("Workspace %s 不存在或不可访问: %w", workspace, err)
	}
	if ns.Labels[fleetWorkspaceLabel] != "true" {
		return nil, fmt.Errorf("Namespace %s 不是 Kcloude 管理的 Fleet Workspace", workspace)
	}
	secretName := fleetTargetSecretName(clusterID, targetCluster)
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name: secretName, Namespace: workspace,
			Labels: map[string]string{
				fleetManagedLabel: "true", fleetTargetLabel: "true",
				fleetClusterIDLabel: clusterID, fleetClusterNameLabel: targetCluster,
			},
			Annotations: map[string]string{
				"kcloude.io/fleet-cluster": fleetName, "kcloude.io/fleet-workspace": workspace,
			},
		},
		Type: corev1.SecretTypeOpaque,
	}
	importMode := strings.TrimSpace(mapString(metadata, "importMode", ""))
	if importMode == "agent" {
		token, expiresAt, tokenErr := ensureFleetTargetServiceAccount(ctx, targetCluster)
		if tokenErr != nil {
			return nil, tokenErr
		}
		kubeconfig, buildErr := buildAgentKubeconfig(mapString(metadata, "apiServer", ""), mapString(metadata, "caData", ""), token)
		if buildErr != nil {
			return nil, buildErr
		}
		secret.Data = map[string][]byte{fleetRepoSecretKey: []byte(kubeconfig)}
		secret.Annotations[fleetTokenExpiresKey] = expiresAt.UTC().Format(time.RFC3339)
		secret.Annotations[fleetTokenTTLKey] = fmt.Sprint(int64(fleetTokenTTL().Seconds()))
		secret.Annotations[fleetTokenRenewBeforeKey] = fmt.Sprint(int64(fleetTokenRenewBefore().Seconds()))
	} else {
		kubeconfig, _, kubeErr := kubeclient.FetchClusterKubeconfig(ctx, targetCluster)
		if kubeErr != nil {
			return nil, fmt.Errorf("读取目标集群 %s kubeconfig 失败: %w", targetCluster, kubeErr)
		}
		secret.Data = map[string][]byte{fleetRepoSecretKey: []byte(kubeconfig)}
	}
	if existing, getErr := clients.Kube.CoreV1().Secrets(workspace).Get(ctx, secretName, metav1.GetOptions{}); getErr == nil {
		existing.Data = secret.Data
		existing.Labels = secret.Labels
		existing.Annotations = secret.Annotations
		if _, err := clients.Kube.CoreV1().Secrets(workspace).Update(ctx, existing, metav1.UpdateOptions{}); err != nil {
			return nil, fmt.Errorf("更新 Fleet 目标凭据 Secret 失败: %w", err)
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
				fleetManagedLabel: "true", fleetClusterIDLabel: clusterID,
				fleetClusterNameLabel: targetCluster, fleetClusterDisplayLabel: targetCluster,
			},
		},
		"spec": fleetClusterSpecFromBody(body, clusterID, secretName, workspace),
	}}
	created, err := clients.Dynamic.Resource(gvrFleetClusters).Namespace(workspace).Create(ctx, object, metav1.CreateOptions{})
	if err != nil {
		if apierrors.IsAlreadyExists(err) {
			return nil, fmt.Errorf("Fleet Cluster %s/%s 已存在", workspace, fleetName)
		}
		return nil, fmt.Errorf("注册 Fleet 目标集群失败: %w", err)
	}
	return map[string]any{"registered": true, "workspace": workspace, "fleetClusterName": fleetName, "resource": fleetResourceView("Cluster", created)}, nil
}

func moveFleetClusterInternal(ctx context.Context, clients *kubeclient.Clients, settings map[string]any, targetCluster, fromWorkspace, toWorkspace string) (map[string]any, error) {
	if !fleetInstalled(ctx, clients) {
		return nil, fmt.Errorf("Fleet 尚未安装")
	}
	if targetCluster == mapString(settings, "managementCluster", "") {
		return nil, fmt.Errorf("管理集群固定归属 fleet-local，不能迁移")
	}
	if toWorkspace == fleetLocalNamespace {
		return nil, fmt.Errorf("fleet-local 由 Fleet bootstrap 自动管理，不能迁移到该 Workspace")
	}
	metadata, err := fetchClusterMetadata(ctx, targetCluster)
	if err != nil {
		return nil, fmt.Errorf("读取目标集群元数据失败: %w", err)
	}
	clusterID := strings.TrimSpace(mapString(metadata, "clusterId", ""))
	refs, err := findFleetClusterRegistrations(ctx, clients, clusterID, targetCluster)
	if err != nil {
		return nil, err
	}
	var source *fleetClusterRef
	for i := range refs {
		if refs[i].workspace == fromWorkspace {
			source = &refs[i]
			break
		}
	}
	if source == nil {
		return nil, fmt.Errorf("集群 %s 未在 Workspace %s 注册", targetCluster, fromWorkspace)
	}
	oldCR, err := clients.Dynamic.Resource(gvrFleetClusters).Namespace(fromWorkspace).Get(ctx, source.name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	oldSpec, _ := oldCR.Object["spec"].(map[string]any)
	oldSecretName := mapString(oldSpec, "kubeConfigSecret", "")
	oldSecret, err := clients.Kube.CoreV1().Secrets(fromWorkspace).Get(ctx, oldSecretName, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取旧 Fleet 目标 Secret 失败: %w", err)
	}
	newSecret := oldSecret.DeepCopy()
	newSecret.Namespace = toWorkspace
	newSecret.ResourceVersion = ""
	newSecret.UID = ""
	newSecret.CreationTimestamp = metav1.Time{}
	newSecret.Annotations = cloneStringMap(oldSecret.Annotations)
	newSecret.Annotations["kcloude.io/fleet-workspace"] = toWorkspace
	if _, err := clients.Kube.CoreV1().Secrets(toWorkspace).Create(ctx, newSecret, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
		return nil, fmt.Errorf("创建新 Workspace 的 Fleet 目标 Secret 失败: %w", err)
	}
	newCR := oldCR.DeepCopy()
	newCR.SetNamespace(toWorkspace)
	newCR.SetResourceVersion("")
	newCR.SetUID("")
	newCR.SetCreationTimestamp(metav1.Time{})
	if spec, ok := newCR.Object["spec"].(map[string]any); ok {
		spec["kubeConfigSecretNamespace"] = toWorkspace
	}
	if _, err := clients.Dynamic.Resource(gvrFleetClusters).Namespace(toWorkspace).Create(ctx, newCR, metav1.CreateOptions{}); err != nil {
		_ = clients.Kube.CoreV1().Secrets(toWorkspace).Delete(ctx, newSecret.Name, metav1.DeleteOptions{})
		return nil, fmt.Errorf("创建新 Workspace 的 Fleet Cluster 失败: %w", err)
	}
	_ = clients.Dynamic.Resource(gvrFleetClusters).Namespace(fromWorkspace).Delete(ctx, source.name, metav1.DeleteOptions{})
	_ = clients.Kube.CoreV1().Secrets(fromWorkspace).Delete(ctx, oldSecretName, metav1.DeleteOptions{})
	return map[string]any{"moved": true, "workspace": toWorkspace, "fleetClusterName": source.name}, nil
}

func cloneStringMap(source map[string]string) map[string]string {
	out := map[string]string{}
	for key, value := range source {
		out[key] = value
	}
	return out
}

func renewFleetTargetTokens(ctx context.Context) {
	settings, err := loadFleetSettings(ctx)
	if err != nil {
		return
	}
	clients, err := kubeclient.ClientsForCluster(ctx, mapString(settings, "managementCluster", ""))
	if err != nil {
		return
	}
	if !fleetInstalled(ctx, clients) {
		return
	}
	workspaces, err := listFleetWorkspaceNames(ctx, clients)
	if err != nil {
		return
	}
	now := time.Now().UTC()
	for _, workspace := range workspaces {
		if workspace == fleetLocalNamespace {
			continue
		}
		secrets, listErr := clients.Kube.CoreV1().Secrets(workspace).List(ctx, metav1.ListOptions{LabelSelector: fleetTargetLabel + "=true"})
		if listErr != nil {
			continue
		}
		for i := range secrets.Items {
			secret := &secrets.Items[i]
			expiresRaw := strings.TrimSpace(secret.Annotations[fleetTokenExpiresKey])
			if expiresRaw == "" {
				continue
			}
			expiresAt, parseErr := time.Parse(time.RFC3339, expiresRaw)
			if parseErr != nil {
				continue
			}
			renewBefore := fleetTokenRenewBefore()
			if raw := strings.TrimSpace(secret.Annotations[fleetTokenRenewBeforeKey]); raw != "" {
				if seconds, convErr := time.ParseDuration(raw + "s"); convErr == nil && seconds > 0 {
					renewBefore = seconds
				}
			}
			if now.Add(renewBefore).Before(expiresAt) {
				continue
			}
			clusterName := strings.TrimSpace(secret.Labels[fleetClusterNameLabel])
			if clusterName == "" {
				clusterName = strings.TrimSpace(secret.Annotations["kcloude.io/fleet-cluster"])
			}
			if clusterName == "" {
				continue
			}
			metadata, metaErr := fetchClusterMetadata(ctx, clusterName)
			if metaErr != nil {
				continue
			}
			if strings.TrimSpace(mapString(metadata, "importMode", "")) != "agent" {
				continue
			}
			token, newExpiry, tokenErr := ensureFleetTargetServiceAccount(ctx, clusterName)
			if tokenErr != nil {
				auditFleet("system", "fleet.token.renew", clusterName, workspace+"/"+secret.Name, "失败: "+tokenErr.Error())
				continue
			}
			kubeconfig, buildErr := buildAgentKubeconfig(mapString(metadata, "apiServer", ""), mapString(metadata, "caData", ""), token)
			if buildErr != nil {
				auditFleet("system", "fleet.token.renew", clusterName, workspace+"/"+secret.Name, "失败: "+buildErr.Error())
				continue
			}
			secret.Data = map[string][]byte{fleetRepoSecretKey: []byte(kubeconfig)}
			if secret.Annotations == nil {
				secret.Annotations = map[string]string{}
			}
			secret.Annotations[fleetTokenExpiresKey] = newExpiry.UTC().Format(time.RFC3339)
			if _, updateErr := clients.Kube.CoreV1().Secrets(workspace).Update(ctx, secret, metav1.UpdateOptions{}); updateErr != nil {
				auditFleet("system", "fleet.token.renew", clusterName, workspace+"/"+secret.Name, "失败: "+updateErr.Error())
				continue
			}
			auditFleet("system", "fleet.token.renew", clusterName, workspace+"/"+secret.Name, "成功")
		}
	}
}

func startFleetTokenRenewLoop() {
	go func() {
		ticker := time.NewTicker(fleetTokenRenewInterval())
		defer ticker.Stop()
		for range ticker.C {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			renewFleetTargetTokens(ctx)
			cancel()
		}
	}()
}

func cleanupFleetCluster(ctx context.Context, conn *sql.DB, cluster string) (int64, error) {
	deleted, _ := cleanupFleetClusterInternal(ctx, conn, cluster)
	return deleted, nil
}

func cleanupFleetClusterInternal(ctx context.Context, conn *sql.DB, cluster string) (int64, error) {
	settings, err := loadFleetSettings(ctx)
	if err != nil {
		recordFleetCleanupTask(ctx, conn, cluster, "", "", "", "", err.Error())
		return 0, err
	}
	clients, err := kubeclient.ClientsForCluster(ctx, mapString(settings, "managementCluster", ""))
	if err != nil {
		recordFleetCleanupTask(ctx, conn, cluster, "", "", "", "", err.Error())
		return 0, err
	}
	installed, installErr := fleetInstalledWithError(ctx, clients)
	if installErr != nil {
		recordFleetCleanupTask(ctx, conn, cluster, "", "", "", "", installErr.Error())
		return 0, installErr
	}
	if !installed {
		return 0, nil
	}
	clusterID := ""
	if metadata, metaErr := fetchClusterMetadata(ctx, cluster); metaErr == nil {
		clusterID = strings.TrimSpace(mapString(metadata, "clusterId", ""))
	}
	workspaces, err := listFleetWorkspaceNames(ctx, clients)
	if err != nil {
		recordFleetCleanupTask(ctx, conn, cluster, clusterID, "", "", "", err.Error())
		return 0, err
	}
	deleted := int64(0)
	for _, workspace := range workspaces {
		if workspace == fleetLocalNamespace {
			continue
		}
		list, listErr := clients.Dynamic.Resource(gvrFleetClusters).Namespace(workspace).List(ctx, metav1.ListOptions{})
		if listErr != nil {
			recordFleetCleanupTask(ctx, conn, cluster, clusterID, workspace, "", "", listErr.Error())
			continue
		}
		for i := range list.Items {
			item := &list.Items[i]
			labels := item.GetLabels()
			spec, _ := item.Object["spec"].(map[string]any)
			clientID := strings.TrimSpace(mapString(spec, "clientID", ""))
			matched := labels[fleetClusterNameLabel] == cluster || item.GetName() == cluster ||
				(clusterID != "" && (labels[fleetClusterIDLabel] == clusterID || clientID == clusterID))
			if !matched {
				continue
			}
			secretName := strings.TrimSpace(mapString(spec, "kubeConfigSecret", ""))
			if delErr := clients.Dynamic.Resource(gvrFleetClusters).Namespace(workspace).Delete(ctx, item.GetName(), metav1.DeleteOptions{}); delErr != nil && !apierrors.IsNotFound(delErr) {
				recordFleetCleanupTask(ctx, conn, cluster, clusterID, workspace, item.GetName(), secretName, delErr.Error())
				continue
			}
			if secretName != "" {
				if secret, getErr := clients.Kube.CoreV1().Secrets(workspace).Get(ctx, secretName, metav1.GetOptions{}); getErr == nil &&
					secret.Labels[fleetManagedLabel] == "true" && secret.Annotations["kcloude.io/fleet-cluster"] == item.GetName() {
					if delErr := clients.Kube.CoreV1().Secrets(workspace).Delete(ctx, secretName, metav1.DeleteOptions{}); delErr != nil && !apierrors.IsNotFound(delErr) {
						recordFleetCleanupTask(ctx, conn, cluster, clusterID, workspace, item.GetName(), secretName, delErr.Error())
						continue
					}
				}
			}
			deleted++
		}
		secrets, secretErr := clients.Kube.CoreV1().Secrets(workspace).List(ctx, metav1.ListOptions{LabelSelector: fleetManagedLabel + "=true"})
		if secretErr != nil {
			recordFleetCleanupTask(ctx, conn, cluster, clusterID, workspace, "", "", secretErr.Error())
			continue
		}
		for i := range secrets.Items {
			secret := &secrets.Items[i]
			matched := secret.Annotations["kcloude.io/fleet-cluster"] == cluster ||
				secret.Labels[fleetClusterNameLabel] == cluster ||
				(clusterID != "" && secret.Labels[fleetClusterIDLabel] == clusterID)
			if !matched {
				continue
			}
			if delErr := clients.Kube.CoreV1().Secrets(workspace).Delete(ctx, secret.Name, metav1.DeleteOptions{}); delErr != nil && !apierrors.IsNotFound(delErr) {
				recordFleetCleanupTask(ctx, conn, cluster, clusterID, workspace, "", secret.Name, delErr.Error())
				continue
			}
			deleted++
		}
	}
	auditFleet("system", "fleet.cleanup", cluster, "deleted="+fmt.Sprint(deleted), "成功")
	return deleted, nil
}

func recordFleetCleanupTask(ctx context.Context, conn *sql.DB, cluster, clusterID, workspace, fleetCluster, secretName, lastError string) {
	if conn == nil {
		return
	}
	name := "fleet-cleanup-" + fleetGitRepoSecretHash(cluster+"|"+workspace+"|"+fleetCluster)
	now := crud.Now()
	record := map[string]any{
		"name": name, "cluster": cluster, "clusterId": clusterID, "workspace": workspace,
		"fleetCluster": fleetCluster, "secretName": secretName, "status": "Pending",
		"attempts": 1, "lastError": lastError, "createdAt": now, "updatedAt": now,
	}
	raw, _ := json.Marshal(record)
	_, _ = conn.ExecContext(ctx,
		"INSERT INTO `fleet_cleanup_tasks` (name, data) VALUES (?, ?) ON DUPLICATE KEY UPDATE data = JSON_SET(VALUES(data), '$.attempts', COALESCE(JSON_EXTRACT(data, '$.attempts'), 0) + 1)",
		name, raw,
	)
}

func reconcileFleetCleanupTasks(ctx context.Context, conn *sql.DB) {
	if conn == nil {
		return
	}
	rows, err := conn.QueryContext(ctx, "SELECT id, data FROM `fleet_cleanup_tasks` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.status')) = 'Pending' ORDER BY id")
	if err != nil {
		return
	}
	type task struct {
		id   uint64
		data map[string]any
	}
	tasks := make([]task, 0)
	for rows.Next() {
		var id uint64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			continue
		}
		data := map[string]any{}
		if json.Unmarshal(raw, &data) == nil {
			tasks = append(tasks, task{id: id, data: data})
		}
	}
	_ = rows.Close()
	for _, item := range tasks {
		cluster := mapString(item.data, "cluster", "")
		if cluster == "" {
			continue
		}
		settings, err := loadFleetSettings(ctx)
		if err != nil {
			continue
		}
		clients, err := kubeclient.ClientsForCluster(ctx, mapString(settings, "managementCluster", ""))
		if err != nil {
			continue
		}
		if installed, installErr := fleetInstalledWithError(ctx, clients); installErr != nil || !installed {
			continue
		}
		workspace := mapString(item.data, "workspace", "")
		fleetCluster := mapString(item.data, "fleetCluster", "")
		secretName := mapString(item.data, "secretName", "")
		if workspace == "" || fleetCluster == "" {
			if _, err := cleanupFleetClusterInternal(ctx, conn, cluster); err == nil {
				_, _ = conn.ExecContext(ctx, "DELETE FROM `fleet_cleanup_tasks` WHERE id = ?", item.id)
			} else {
				item.data["attempts"] = int64Value(item.data["attempts"]) + 1
				item.data["lastError"] = err.Error()
				item.data["updatedAt"] = crud.Now()
				raw, _ := json.Marshal(item.data)
				_, _ = conn.ExecContext(ctx, "UPDATE `fleet_cleanup_tasks` SET data = ? WHERE id = ?", raw, item.id)
			}
			continue
		}
		done := true
		if workspace != "" && fleetCluster != "" {
			if err := clients.Dynamic.Resource(gvrFleetClusters).Namespace(workspace).Delete(ctx, fleetCluster, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
				done = false
			}
		}
		if workspace != "" && secretName != "" {
			if err := clients.Kube.CoreV1().Secrets(workspace).Delete(ctx, secretName, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
				done = false
			}
		}
		if done {
			_, _ = conn.ExecContext(ctx, "DELETE FROM `fleet_cleanup_tasks` WHERE id = ?", item.id)
		} else {
			item.data["attempts"] = int64Value(item.data["attempts"]) + 1
			item.data["updatedAt"] = crud.Now()
			raw, _ := json.Marshal(item.data)
			_, _ = conn.ExecContext(ctx, "UPDATE `fleet_cleanup_tasks` SET data = ? WHERE id = ?", raw, item.id)
		}
	}
}

func startFleetCleanupReconcileLoop(conn *sql.DB) {
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			reconcileFleetCleanupTasks(ctx, conn)
			cancel()
		}
	}()
}

func registerFleetClusterInternalRoutes(h *server.Hertz) {
	h.POST("/internal/fleet/register-cluster", func(ctx context.Context, c *app.RequestContext) {
		body, err := decodeFleetBody(c)
		if err != nil {
			failFleetRequest(c, err)
			return
		}
		settings, err := loadFleetSettings(ctx)
		if err != nil {
			failFleetRequest(c, err)
			return
		}
		clients, err := kubeclient.ClientsForCluster(ctx, mapString(settings, "managementCluster", ""))
		if err != nil {
			failFleetRequest(c, fmt.Errorf("连接 Fleet 管理集群失败: %w", err))
			return
		}
		result, err := registerFleetClusterInternal(ctx, clients, settings, mapString(body, "cluster", ""), mapString(body, "workspace", ""), mapString(body, "name", ""), body, true)
		if err != nil {
			failFleetRequest(c, err)
			return
		}
		response.OK(c, result)
	})
	h.POST("/internal/fleet/move-cluster", func(ctx context.Context, c *app.RequestContext) {
		body, err := decodeFleetBody(c)
		if err != nil {
			failFleetRequest(c, err)
			return
		}
		settings, err := loadFleetSettings(ctx)
		if err != nil {
			failFleetRequest(c, err)
			return
		}
		clients, err := kubeclient.ClientsForCluster(ctx, mapString(settings, "managementCluster", ""))
		if err != nil {
			failFleetRequest(c, fmt.Errorf("连接 Fleet 管理集群失败: %w", err))
			return
		}
		result, err := moveFleetClusterInternal(ctx, clients, settings, mapString(body, "cluster", ""), mapString(body, "fromWorkspace", ""), mapString(body, "toWorkspace", ""))
		if err != nil {
			failFleetRequest(c, err)
			return
		}
		response.OK(c, result)
	})
}
