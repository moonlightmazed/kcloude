package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

func loadFleetSettings(ctx context.Context) (map[string]any, error) {
	if fleetDB == nil {
		return nil, fmt.Errorf("Fleet 数据库不可用")
	}
	var raw []byte
	if err := fleetDB.QueryRowContext(ctx, "SELECT data FROM `fleet_settings` WHERE name = 'default' LIMIT 1").Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("尚未配置 Fleet 管理集群")
		}
		return nil, err
	}
	settings := map[string]any{}
	if err := json.Unmarshal(raw, &settings); err != nil {
		return nil, fmt.Errorf("Fleet 设置数据损坏")
	}
	if override := strings.TrimSpace(config.Get("FLEET_MANAGEMENT_CLUSTER", "")); override != "" {
		settings["managementCluster"] = override
	}
	if mapString(settings, "managementCluster", "") == "" {
		return nil, fmt.Errorf("Fleet 设置缺少 managementCluster")
	}
	return settings, nil
}

func fleetClientsForCluster(ctx context.Context, cluster string) (*kubeclient.Clients, error) {
	return kubeclient.ClientsForClusterFromContext(ctx, cluster)
}

func fleetRequestContext(ctx context.Context, c *app.RequestContext) context.Context {
	return middleware.WithIdentityGroups(
		ctx,
		string(c.GetHeader(middleware.HeaderAuthUser)),
		middleware.RolesFromRequest(c),
		middleware.GroupsFromRequest(c),
	)
}

func managementFleetClients(ctx context.Context, c *app.RequestContext) (*kubeclient.Clients, map[string]any, error) {
	settings, err := loadFleetSettings(ctx)
	if err != nil {
		return nil, nil, err
	}
	ctx = fleetRequestContext(ctx, c)
	clients, err := fleetClientsForCluster(ctx, mapString(settings, "managementCluster", ""))
	if err != nil {
		return nil, nil, fmt.Errorf("连接 Fleet 管理集群失败: %w", err)
	}
	return clients, settings, nil
}

// Fleet Workspace 名称和 label 是平台级元数据，和 Rancher management API
// 一样由平台只读身份返回；Workspace 内的 Fleet 资源 CRUD 仍使用用户 impersonation。
func managementFleetWorkspaceListClients(ctx context.Context) (*kubeclient.Clients, error) {
	settings, err := loadFleetSettings(ctx)
	if err != nil {
		return nil, err
	}
	clients, err := kubeclient.ClientsForCluster(ctx, mapString(settings, "managementCluster", ""))
	if err != nil {
		return nil, fmt.Errorf("连接 Fleet 管理集群失败: %w", err)
	}
	return clients, nil
}

func decodeFleetBody(c *app.RequestContext) (map[string]any, error) {
	raw, err := c.Body()
	if err != nil {
		return nil, fmt.Errorf("读取请求体失败")
	}
	if len(raw) == 0 {
		return map[string]any{}, nil
	}
	body := map[string]any{}
	if err := json.Unmarshal(raw, &body); err != nil || body == nil {
		return nil, fmt.Errorf("请求体必须是 JSON 对象")
	}
	return body, nil
}

func fleetErrorStatus(err error) int {
	switch {
	case apierrors.IsForbidden(err):
		return http.StatusForbidden
	case apierrors.IsUnauthorized(err):
		return http.StatusUnauthorized
	case apierrors.IsNotFound(err):
		return http.StatusNotFound
	case apierrors.IsAlreadyExists(err), apierrors.IsConflict(err):
		return http.StatusConflict
	case apierrors.IsBadRequest(err), apierrors.IsInvalid(err):
		return http.StatusBadRequest
	}
	message := err.Error()
	if strings.Contains(message, "尚未配置") || strings.Contains(message, "尚未安装") || strings.Contains(message, "未上报") {
		return http.StatusPreconditionFailed
	}
	if strings.Contains(message, "已注册") || strings.Contains(message, "已存在") {
		return http.StatusConflict
	}
	if strings.Contains(message, "只有") || strings.Contains(message, "权限") {
		return http.StatusForbidden
	}
	if strings.Contains(message, "不能为空") || strings.Contains(message, "缺少") ||
		strings.Contains(message, "无效") || strings.Contains(message, "必须") ||
		strings.Contains(message, "超出") || strings.Contains(message, "不支持") ||
		strings.Contains(message, "不能") || strings.Contains(message, "不是") {
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

func failFleetRequest(c *app.RequestContext, err error) {
	response.Fail(c, fleetErrorStatus(err), err.Error())
}

func fleetWorkspaceParam(c *app.RequestContext, body map[string]any) string {
	workspace := strings.TrimSpace(string(c.Query("workspace")))
	if workspace == "" && body != nil {
		workspace = mapString(body, "workspace", "")
	}
	return workspace
}

func requireFleetWorkspace(c *app.RequestContext, body map[string]any) (string, error) {
	workspace := fleetWorkspaceParam(c, body)
	if workspace == "" {
		return "", fmt.Errorf("缺少 workspace 参数")
	}
	return workspace, nil
}

func listFleetCollection(c *app.RequestContext, rows []map[string]any) {
	response.List(c, rows, int64(len(rows)), 1, len(rows))
}

func fleetWorkspacesHandler(ctx context.Context, c *app.RequestContext) {
	clients, err := managementFleetWorkspaceListClients(ctx)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	rows, err := fleetWorkspaceRows(fleetRequestContext(ctx, c), clients)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	rows = visibleFleetWorkspaces(rows, middleware.HasAdminRole(middleware.RolesFromRequest(c)))
	listFleetCollection(c, rows)
}

func fleetCreateWorkspaceHandler(ctx context.Context, c *app.RequestContext) {
	body, err := decodeFleetBody(c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	clients, _, err := managementFleetClients(ctx, c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	row, err := createFleetWorkspace(fleetRequestContext(ctx, c), clients, mapString(body, "name", ""), mapString(body, "description", ""))
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	triggerFleetWorkspaceRBACSync()
	response.Created(c, row)
}

func triggerFleetWorkspaceRBACSync() {
	target := strings.TrimRight(config.Get("SVC_SECURITY", "http://127.0.0.1:9006"), "/") + "/internal/rbac/fleet-workspace-sync"
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader([]byte("{}")))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		logger.Printf("[fleet] 触发 Fleet Workspace RBAC 同步失败: %v", err)
		return
	}
	_ = resp.Body.Close()
}

func fleetDeleteWorkspaceHandler(ctx context.Context, c *app.RequestContext) {
	clients, _, err := managementFleetClients(ctx, c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	name := strings.TrimSpace(string(c.Param("name")))
	if err := deleteFleetWorkspace(fleetRequestContext(ctx, c), clients, name); err != nil {
		failFleetRequest(c, err)
		return
	}
	response.OK(c, map[string]any{"name": name, "deleted": true})
}

func fleetListGitReposHandler(ctx context.Context, c *app.RequestContext) {
	workspace, err := requireFleetWorkspace(c, nil)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	clients, _, err := managementFleetClients(ctx, c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	list, err := clients.Dynamic.Resource(gvrFleetGitRepos).Namespace(workspace).List(fleetRequestContext(ctx, c), metav1.ListOptions{})
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	rows := make([]map[string]any, 0, len(list.Items))
	for i := range list.Items {
		rows = append(rows, fleetResourceView("GitRepo", &list.Items[i]))
	}
	listFleetCollection(c, rows)
}

func fleetCreateGitRepoHandler(ctx context.Context, c *app.RequestContext) {
	body, err := decodeFleetBody(c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	workspace, err := requireFleetWorkspace(c, body)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	body["workspace"] = workspace
	if err := validateGitRepoRequest(body); err != nil {
		failFleetRequest(c, err)
		return
	}
	name := mapString(body, "name", "")
	if errors := validation.IsDNS1123Subdomain(name); len(errors) > 0 {
		failFleetRequest(c, fmt.Errorf("GitRepo 名称无效: %s", strings.Join(errors, "; ")))
		return
	}
	clients, _, err := managementFleetClients(ctx, c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	requestCtx := fleetRequestContext(ctx, c)
	if err := validateFleetGitRepoSecrets(requestCtx, clients, workspace, body); err != nil {
		failFleetRequest(c, err)
		return
	}
	secretName, err := ensureFleetGitRepoSecret(requestCtx, clients, workspace, name, body)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	spec := gitRepoSpecFromRequest(nil, body, secretName)
	object := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": fleetGroup + "/" + fleetAPIVersion,
		"kind":       "GitRepo",
		"metadata": map[string]any{
			"name":      name,
			"namespace": workspace,
			"labels":    map[string]any{fleetManagedLabel: "true"},
		},
		"spec": spec,
	}}
	created, err := clients.Dynamic.Resource(gvrFleetGitRepos).Namespace(workspace).Create(requestCtx, object, metav1.CreateOptions{})
	if err != nil {
		deleteFleetGitRepoSecret(requestCtx, clients, workspace, name, secretName)
		failFleetRequest(c, err)
		return
	}
	response.Created(c, fleetResourceView("GitRepo", created))
}

func fleetUpdateGitRepoHandler(ctx context.Context, c *app.RequestContext) {
	namespace := strings.TrimSpace(string(c.Param("namespace")))
	name := strings.TrimSpace(string(c.Param("name")))
	body, err := decodeFleetBody(c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	body["workspace"] = namespace
	if err := validateGitRepoRequest(body); err != nil {
		failFleetRequest(c, err)
		return
	}
	clients, _, err := managementFleetClients(ctx, c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	requestCtx := fleetRequestContext(ctx, c)
	current, err := clients.Dynamic.Resource(gvrFleetGitRepos).Namespace(namespace).Get(requestCtx, name, metav1.GetOptions{})
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	if err := validateFleetGitRepoSecrets(requestCtx, clients, namespace, body); err != nil {
		failFleetRequest(c, err)
		return
	}
	existingSpec, _ := current.Object["spec"].(map[string]any)
	existingSecretName := mapString(existingSpec, "clientSecretName", "")
	secretName := existingSecretName
	if raw, exists := body["clientSecretName"]; exists {
		secretName = strings.TrimSpace(fmt.Sprint(raw))
		if raw == nil {
			secretName = ""
		}
	}
	password, _ := body["password"].(string)
	privateKey, _ := body["sshPrivateKey"].(string)
	username, _ := body["username"].(string)
	if strings.TrimSpace(password) != "" || strings.TrimSpace(privateKey) != "" || strings.TrimSpace(username) != "" {
		secretName, err = ensureFleetGitRepoSecret(requestCtx, clients, namespace, name, body)
		if err != nil {
			failFleetRequest(c, err)
			return
		}
	}
	current.Object["spec"] = gitRepoSpecFromRequest(existingSpec, body, secretName)
	updated, err := clients.Dynamic.Resource(gvrFleetGitRepos).Namespace(namespace).Update(requestCtx, current, metav1.UpdateOptions{})
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	if secretName == "" && existingSecretName != "" {
		deleteFleetGitRepoSecret(requestCtx, clients, namespace, name, existingSecretName)
	}
	response.OK(c, fleetResourceView("GitRepo", updated))
}

func fleetDeleteGitRepoHandler(ctx context.Context, c *app.RequestContext) {
	namespace := strings.TrimSpace(string(c.Param("namespace")))
	name := strings.TrimSpace(string(c.Param("name")))
	clients, _, err := managementFleetClients(ctx, c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	requestCtx := fleetRequestContext(ctx, c)
	current, err := clients.Dynamic.Resource(gvrFleetGitRepos).Namespace(namespace).Get(requestCtx, name, metav1.GetOptions{})
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	secretName := mapString(mapMap(current.Object, "spec"), "clientSecretName", "")
	if err := clients.Dynamic.Resource(gvrFleetGitRepos).Namespace(namespace).Delete(requestCtx, name, metav1.DeleteOptions{}); err != nil {
		failFleetRequest(c, err)
		return
	}
	deleteFleetGitRepoSecret(requestCtx, clients, namespace, name, secretName)
	response.OK(c, map[string]any{"namespace": namespace, "name": name, "deleted": true})
}

func fleetSyncGitRepoHandler(ctx context.Context, c *app.RequestContext) {
	namespace := strings.TrimSpace(string(c.Param("namespace")))
	name := strings.TrimSpace(string(c.Param("name")))
	clients, _, err := managementFleetClients(ctx, c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	row, err := fleetSyncGitRepo(fleetRequestContext(ctx, c), clients, namespace, name)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	response.OK(c, map[string]any{"message": "GitRepo 强制同步已触发", "resource": row})
}

func fleetPauseGitRepoHandler(paused bool) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		namespace := strings.TrimSpace(string(c.Param("namespace")))
		name := strings.TrimSpace(string(c.Param("name")))
		clients, _, err := managementFleetClients(ctx, c)
		if err != nil {
			failFleetRequest(c, err)
			return
		}
		row, err := fleetPauseGitRepo(fleetRequestContext(ctx, c), clients, namespace, name, paused)
		if err != nil {
			failFleetRequest(c, err)
			return
		}
		message := "GitRepo 已恢复同步"
		if paused {
			message = "GitRepo 已暂停同步"
		}
		response.OK(c, map[string]any{"message": message, "resource": row})
	}
}

func fleetListBundlesHandler(ctx context.Context, c *app.RequestContext) {
	workspace, err := requireFleetWorkspace(c, nil)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	clients, _, err := managementFleetClients(ctx, c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	list, err := clients.Dynamic.Resource(gvrFleetBundles).Namespace(workspace).List(fleetRequestContext(ctx, c), metav1.ListOptions{})
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	rows := make([]map[string]any, 0, len(list.Items))
	for i := range list.Items {
		rows = append(rows, fleetResourceView("Bundle", &list.Items[i]))
	}
	listFleetCollection(c, rows)
}

func fleetListBundleDeploymentsHandler(ctx context.Context, c *app.RequestContext) {
	workspace, err := requireFleetWorkspace(c, nil)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	clients, _, err := managementFleetClients(ctx, c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	rows, err := listFleetBundleDeployments(fleetRequestContext(ctx, c), clients, workspace)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	listFleetCollection(c, rows)
}

func fleetCorrectDriftHandler(ctx context.Context, c *app.RequestContext) {
	namespace := strings.TrimSpace(string(c.Param("namespace")))
	name := strings.TrimSpace(string(c.Param("name")))
	body, err := decodeFleetBody(c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	enabled, ok := crud.Bool(body, "enabled")
	if !ok {
		failFleetRequest(c, fmt.Errorf("缺少布尔字段 enabled"))
		return
	}
	var force, keepFailHistory *bool
	if raw, exists := body["force"]; exists && raw != nil {
		value, ok := crud.Bool(body, "force")
		if !ok {
			failFleetRequest(c, fmt.Errorf("force 必须是布尔值"))
			return
		}
		force = &value
	}
	if raw, exists := body["keepFailHistory"]; exists && raw != nil {
		value, ok := crud.Bool(body, "keepFailHistory")
		if !ok {
			failFleetRequest(c, fmt.Errorf("keepFailHistory 必须是布尔值"))
			return
		}
		keepFailHistory = &value
	}
	clients, _, err := managementFleetClients(ctx, c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	result, err := fleetCorrectBundleDeploymentDriftOptions(fleetRequestContext(ctx, c), clients, namespace, name, enabled, force, keepFailHistory)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	response.OK(c, result)
}

func fleetGitRepoLogsHandler(ctx context.Context, c *app.RequestContext) {
	namespace := strings.TrimSpace(string(c.Param("namespace")))
	name := strings.TrimSpace(string(c.Param("name")))
	clients, _, err := managementFleetClients(ctx, c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	result, err := fleetGitRepoLogs(fleetRequestContext(ctx, c), clients, namespace, name)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	response.OK(c, result)
}

func fleetGitRepoResourcesHandler(ctx context.Context, c *app.RequestContext) {
	namespace := strings.TrimSpace(string(c.Param("namespace")))
	name := strings.TrimSpace(string(c.Param("name")))
	clients, _, err := managementFleetClients(ctx, c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	result, err := fleetGitRepoResources(fleetRequestContext(ctx, c), clients, namespace, name)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	response.OK(c, result)
}

func fleetBundleDeploymentResourcesHandler(ctx context.Context, c *app.RequestContext) {
	namespace := strings.TrimSpace(string(c.Param("namespace")))
	name := strings.TrimSpace(string(c.Param("name")))
	clients, _, err := managementFleetClients(ctx, c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	result, err := fleetBundleDeploymentResources(fleetRequestContext(ctx, c), clients, namespace, name)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	response.OK(c, result)
}

func fleetForceSyncBundleDeploymentHandler(ctx context.Context, c *app.RequestContext) {
	namespace := strings.TrimSpace(string(c.Param("namespace")))
	name := strings.TrimSpace(string(c.Param("name")))
	clients, _, err := managementFleetClients(ctx, c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	result, err := fleetForceSyncBundleDeployment(fleetRequestContext(ctx, c), clients, namespace, name)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	response.OK(c, result)
}

func fleetListClustersHandler(ctx context.Context, c *app.RequestContext) {
	workspace, err := requireFleetWorkspace(c, nil)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	clients, _, err := managementFleetClients(ctx, c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	list, err := clients.Dynamic.Resource(gvrFleetClusters).Namespace(workspace).List(fleetRequestContext(ctx, c), metav1.ListOptions{})
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	rows := make([]map[string]any, 0, len(list.Items))
	for i := range list.Items {
		rows = append(rows, fleetResourceView("Cluster", &list.Items[i]))
	}
	listFleetCollection(c, rows)
}

func fleetRegisterClusterHandler(ctx context.Context, c *app.RequestContext) {
	body, err := decodeFleetBody(c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	for key := range body {
		if !fleetClusterAllowedFields[key] {
			failFleetRequest(c, fmt.Errorf("不支持的 Fleet Cluster 字段: %s", key))
			return
		}
	}
	workspace, err := requireFleetWorkspace(c, body)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	cluster := mapString(body, "cluster", "")
	if cluster == "" {
		failFleetRequest(c, fmt.Errorf("缺少 cluster 参数"))
		return
	}
	requestCtx := fleetRequestContext(ctx, c)
	actor := middleware.ActorFromContext(requestCtx)
	if err := authorizeFleetClusterOwner(requestCtx, actor, cluster); err != nil {
		failFleetRequest(c, err)
		return
	}
	clients, settings, err := managementFleetClients(ctx, c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	row, err := registerFleetClusterInternal(
		requestCtx,
		clients,
		settings,
		cluster,
		workspace,
		mapString(body, "name", ""),
		body,
		false,
	)
	if err != nil {
		auditFleet(actor, "fleet.cluster.register", cluster, workspace, "失败: "+err.Error())
		failFleetRequest(c, err)
		return
	}
	fleetName := mapString(row, "fleetClusterName", mapString(body, "name", cluster))
	_ = updateClusterFleetRegistration(requestCtx, cluster, workspace, "Registered", fleetName, "")
	auditFleet(actor, "fleet.cluster.register", cluster, workspace+"/"+fleetName, "成功")
	response.Created(c, row)
}

func fleetDeleteClusterHandler(ctx context.Context, c *app.RequestContext) {
	namespace := strings.TrimSpace(string(c.Param("namespace")))
	name := strings.TrimSpace(string(c.Param("name")))
	clients, _, err := managementFleetClients(ctx, c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	result, err := deleteFleetCluster(fleetRequestContext(ctx, c), clients, namespace, name)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	response.OK(c, result)
}

func fleetListClusterGroupsHandler(ctx context.Context, c *app.RequestContext) {
	workspace, err := requireFleetWorkspace(c, nil)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	clients, _, err := managementFleetClients(ctx, c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	list, err := clients.Dynamic.Resource(gvrFleetClusterGroups).Namespace(workspace).List(fleetRequestContext(ctx, c), metav1.ListOptions{})
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	rows := make([]map[string]any, 0, len(list.Items))
	for i := range list.Items {
		rows = append(rows, fleetResourceView("ClusterGroup", &list.Items[i]))
	}
	listFleetCollection(c, rows)
}

func clusterGroupSelector(body map[string]any) (map[string]any, error) {
	if selector, ok := body["selector"].(map[string]any); ok {
		if !selectorHasValue(selector) {
			return nil, fmt.Errorf("ClusterGroup selector 不能为空")
		}
		return selector, nil
	}
	if matchLabels, ok := body["matchLabels"].(map[string]any); ok && len(matchLabels) > 0 {
		return map[string]any{"matchLabels": matchLabels}, nil
	}
	return nil, fmt.Errorf("ClusterGroup 必须提供 selector 或 matchLabels")
}

func fleetCreateClusterGroupHandler(ctx context.Context, c *app.RequestContext) {
	body, err := decodeFleetBody(c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	workspace, err := requireFleetWorkspace(c, body)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	name := mapString(body, "name", "")
	if errors := validation.IsDNS1123Subdomain(name); len(errors) > 0 {
		failFleetRequest(c, fmt.Errorf("ClusterGroup 名称无效: %s", strings.Join(errors, "; ")))
		return
	}
	selector, err := clusterGroupSelector(body)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	clients, _, err := managementFleetClients(ctx, c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	object := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": fleetGroup + "/" + fleetAPIVersion,
		"kind":       "ClusterGroup",
		"metadata": map[string]any{
			"name":      name,
			"namespace": workspace,
			"labels":    map[string]any{fleetManagedLabel: "true"},
		},
		"spec": map[string]any{"selector": selector},
	}}
	created, err := clients.Dynamic.Resource(gvrFleetClusterGroups).Namespace(workspace).Create(fleetRequestContext(ctx, c), object, metav1.CreateOptions{})
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	response.Created(c, fleetResourceView("ClusterGroup", created))
}

func fleetUpdateClusterGroupHandler(ctx context.Context, c *app.RequestContext) {
	namespace := strings.TrimSpace(string(c.Param("namespace")))
	name := strings.TrimSpace(string(c.Param("name")))
	body, err := decodeFleetBody(c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	selector, err := clusterGroupSelector(body)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	clients, _, err := managementFleetClients(ctx, c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	current, err := clients.Dynamic.Resource(gvrFleetClusterGroups).Namespace(namespace).Get(fleetRequestContext(ctx, c), name, metav1.GetOptions{})
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	current.Object["spec"] = map[string]any{"selector": selector}
	updated, err := clients.Dynamic.Resource(gvrFleetClusterGroups).Namespace(namespace).Update(fleetRequestContext(ctx, c), current, metav1.UpdateOptions{})
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	response.OK(c, fleetResourceView("ClusterGroup", updated))
}

func fleetDeleteClusterGroupHandler(ctx context.Context, c *app.RequestContext) {
	namespace := strings.TrimSpace(string(c.Param("namespace")))
	name := strings.TrimSpace(string(c.Param("name")))
	clients, _, err := managementFleetClients(ctx, c)
	if err != nil {
		failFleetRequest(c, err)
		return
	}
	if err := clients.Dynamic.Resource(gvrFleetClusterGroups).Namespace(namespace).Delete(fleetRequestContext(ctx, c), name, metav1.DeleteOptions{}); err != nil {
		failFleetRequest(c, err)
		return
	}
	response.OK(c, map[string]any{"namespace": namespace, "name": name, "deleted": true})
}

func registerFleetRoutes(h *server.Hertz) {
	h.GET("/api/fleet/workspaces", fleetWorkspacesHandler)
	h.POST("/api/fleet/workspaces", fleetCreateWorkspaceHandler)
	h.DELETE("/api/fleet/workspaces/:name", fleetDeleteWorkspaceHandler)

	h.GET("/api/fleet/git-repos", fleetListGitReposHandler)
	h.POST("/api/fleet/git-repos", fleetCreateGitRepoHandler)
	h.PUT("/api/fleet/git-repos/:namespace/:name", fleetUpdateGitRepoHandler)
	h.DELETE("/api/fleet/git-repos/:namespace/:name", fleetDeleteGitRepoHandler)
	h.POST("/api/fleet/git-repos/:namespace/:name/sync", fleetSyncGitRepoHandler)
	h.POST("/api/fleet/git-repos/:namespace/:name/pause", fleetPauseGitRepoHandler(true))
	h.POST("/api/fleet/git-repos/:namespace/:name/resume", fleetPauseGitRepoHandler(false))
	h.GET("/api/fleet/git-repos/:namespace/:name/logs", fleetGitRepoLogsHandler)
	h.GET("/api/fleet/git-repos/:namespace/:name/resources", fleetGitRepoResourcesHandler)

	h.GET("/api/fleet/bundles", fleetListBundlesHandler)
	h.GET("/api/fleet/bundle-deployments", fleetListBundleDeploymentsHandler)
	h.GET("/api/fleet/bundle-deployments/:namespace/:name/resources", fleetBundleDeploymentResourcesHandler)
	h.POST("/api/fleet/bundle-deployments/:namespace/:name/force-sync", fleetForceSyncBundleDeploymentHandler)
	h.POST("/api/fleet/bundle-deployments/:namespace/:name/correct-drift", fleetCorrectDriftHandler)

	h.GET("/api/fleet/clusters", fleetListClustersHandler)
	h.POST("/api/fleet/clusters", fleetRegisterClusterHandler)
	h.DELETE("/api/fleet/clusters/:namespace/:name", fleetDeleteClusterHandler)

	h.GET("/api/fleet/cluster-groups", fleetListClusterGroupsHandler)
	h.POST("/api/fleet/cluster-groups", fleetCreateClusterGroupHandler)
	h.PUT("/api/fleet/cluster-groups/:namespace/:name", fleetUpdateClusterGroupHandler)
	h.DELETE("/api/fleet/cluster-groups/:namespace/:name", fleetDeleteClusterGroupHandler)
}
