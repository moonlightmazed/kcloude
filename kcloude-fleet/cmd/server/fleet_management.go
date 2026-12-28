package main

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"kcloude/kcloude-common/cache"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/middleware"
)

const (
	fleetChartVersion         = "106.0.0+up0.12.0"
	fleetChartBaseURL         = "https://charts.rancher.io/assets"
	fleetSystemNamespace      = "cattle-fleet-system"
	fleetLocalNamespace       = "fleet-local"
	fleetDefaultNamespace     = "fleet-default"
	fleetLocalAgentNamespace  = "cattle-fleet-local-system"
	fleetGroup                = "fleet.cattle.io"
	fleetAPIVersion           = "v1alpha1"
	fleetInstallTimeout       = 12 * time.Minute
	fleetRequiredCRDResources = "gitrepos,bundles,bundledeployments,clustergroups,clusters"
)

var (
	fleetDB      *sql.DB
	fleetJobMu   sync.Mutex
	fleetJobLock = map[uint64]bool{}

	gvrFleetClusters          = schema.GroupVersionResource{Group: fleetGroup, Version: fleetAPIVersion, Resource: "clusters"}
	gvrFleetClusterGroups     = schema.GroupVersionResource{Group: fleetGroup, Version: fleetAPIVersion, Resource: "clustergroups"}
	gvrFleetGitRepos          = schema.GroupVersionResource{Group: fleetGroup, Version: fleetAPIVersion, Resource: "gitrepos"}
	gvrFleetBundles           = schema.GroupVersionResource{Group: fleetGroup, Version: fleetAPIVersion, Resource: "bundles"}
	gvrFleetBundleDeployments = schema.GroupVersionResource{Group: fleetGroup, Version: fleetAPIVersion, Resource: "bundledeployments"}
)

type fleetChartSpec struct {
	Name    string
	Version string
	URL     string
}

func fleetChartSpecs() []fleetChartSpec {
	version := fleetChartVersion
	baseURL := strings.TrimRight(strings.TrimSpace(config.Get("FLEET_CHART_BASE_URL", fleetChartBaseURL)), "/")
	if baseURL == "" {
		baseURL = fleetChartBaseURL
	}
	return []fleetChartSpec{
		{
			Name:    "fleet-crd",
			Version: version,
			URL:     fmt.Sprintf("%s/fleet-crd/fleet-crd-%s.tgz", baseURL, version),
		},
		{
			Name:    "fleet",
			Version: version,
			URL:     fmt.Sprintf("%s/fleet/fleet-%s.tgz", baseURL, version),
		},
	}
}

func fleetChartValues() map[string]any {
	return map[string]any{
		"bootstrap": map[string]any{
			"enabled":        true,
			"namespace":      fleetLocalNamespace,
			"agentNamespace": fleetLocalAgentNamespace,
		},
		"gitops": map[string]any{"enabled": true},
	}
}

func fleetChartValuesForCluster(ctx context.Context, cluster string) (map[string]any, error) {
	values := fleetChartValues()
	metadata, err := fetchClusterMetadata(ctx, cluster)
	if err != nil {
		return nil, fmt.Errorf("读取管理集群元数据失败: %w", err)
	}
	apiServer := strings.TrimRight(strings.TrimSpace(mapString(metadata, "apiServer", "")), "/")
	if apiServer == "" {
		return nil, fmt.Errorf("管理集群 %s 缺少 API Server 地址，无法配置 Fleet 集群注册", cluster)
	}
	values["apiServerURL"] = apiServer
	if caData := strings.TrimSpace(mapString(metadata, "caData", "")); caData != "" {
		decoded, err := base64.StdEncoding.DecodeString(caData)
		if err != nil {
			return nil, fmt.Errorf("管理集群 CA 数据无效: %w", err)
		}
		values["apiServerCA"] = string(decoded)
	}
	return values, nil
}

func prepareFleetSetting(body map[string]any) error {
	cluster := mapString(body, "managementCluster", "")
	if cluster == "" {
		return fmt.Errorf("Fleet 管理集群不能为空")
	}
	workspace := mapString(body, "defaultWorkspace", fleetDefaultNamespace)
	if workspace == "" {
		workspace = fleetDefaultNamespace
	}
	if workspace == fleetLocalNamespace {
		return fmt.Errorf("fleet-local 是 Fleet 保留 Workspace，不能作为默认 Workspace")
	}
	version := mapString(body, "fleetVersion", fleetChartVersion)
	if version != fleetChartVersion {
		return fmt.Errorf("当前 Kcloude 仅支持与 Rancher v2.11 对齐的 Fleet chart 版本 %s", fleetChartVersion)
	}
	body["name"] = "default"
	body["managementCluster"] = cluster
	body["defaultWorkspace"] = workspace
	body["fleetVersion"] = version
	if mapString(body, "description", "") == "" {
		body["description"] = ""
	}
	if mapString(body, "installStatus", "") == "" {
		body["installStatus"] = "NotInstalled"
	}
	if mapString(body, "installMessage", "") == "" {
		body["installMessage"] = ""
	}
	body["updatedAt"] = crud.Now()
	return nil
}

func fleetSettingsResource() *crud.Resource {
	return &crud.Resource{
		Name:           "fleet-settings",
		Table:          "fleet_settings",
		NameField:      "name",
		IdentityFields: []string{"name"},
		Search:         []string{"name", "managementCluster", "defaultWorkspace", "installStatus"},
		Filter:         []string{"installStatus"},
		Sort:           []string{"name", "updatedAt"},
		BeforeCreate: func(_ context.Context, body map[string]any) error {
			if mapString(body, "name", "") == "" {
				body["name"] = "default"
			}
			if mapString(body, "name", "") != "default" {
				return fmt.Errorf("Fleet 管理设置仅允许单例 default")
			}
			body["createdAt"] = crud.Now()
			return prepareFleetSetting(body)
		},
		BeforeUpdate: func(_ context.Context, _ uint64, current, body map[string]any) error {
			merged := mergeFleetFields(current, body)
			if mapString(merged, "managementCluster", "") != mapString(current, "managementCluster", "") {
				return fmt.Errorf("managementCluster 创建后不可修改；请先卸载 Fleet 后使用相同管理集群配置")
			}
			for key, value := range merged {
				body[key] = value
			}
			return prepareFleetSetting(body)
		},
		BeforeDelete: func(_ context.Context, _ map[string]any) error {
			return fmt.Errorf("Fleet 管理设置不可删除；如需停用请先执行卸载")
		},
		Actions: map[string]crud.ActionFunc{
			"install":   fleetInstallAction,
			"status":    fleetStatusAction,
			"uninstall": fleetUninstallAction,
		},
	}
}

func mergeFleetFields(current, body map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range current {
		out[key] = value
	}
	for key, value := range body {
		out[key] = value
	}
	return out
}

func beginFleetJob(id uint64) bool {
	fleetJobMu.Lock()
	defer fleetJobMu.Unlock()
	if fleetJobLock[id] {
		return false
	}
	fleetJobLock[id] = true
	return true
}

func endFleetJob(id uint64) {
	fleetJobMu.Lock()
	defer fleetJobMu.Unlock()
	delete(fleetJobLock, id)
}

func fleetInstallAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	cluster := mapString(a.Current, "managementCluster", "")
	if cluster == "" {
		return nil, fmt.Errorf("缺少 Fleet 管理集群")
	}
	if _, err := kubeclient.ClientsForClusterFromContext(ctx, cluster); err != nil {
		return nil, fmt.Errorf("管理集群 %s 当前不可访问: %w", cluster, err)
	}
	if !beginFleetJob(a.ID) {
		return nil, fmt.Errorf("Fleet 安装或卸载任务正在进行中")
	}
	a.Current["installStatus"] = "Pending"
	a.Current["installMessage"] = "Fleet 安装任务已进入队列"
	a.Current["installStartedAt"] = crud.Now()
	delete(a.Current, "installFinishedAt")
	if _, err := a.Save(ctx); err != nil {
		endFleetJob(a.ID)
		return nil, err
	}
	identity := middleware.IdentityFromContext(ctx)
	id := a.ID
	go runFleetInstallJob(id, cluster, identity)
	return map[string]any{
		"name":              mapString(a.Current, "name", ""),
		"installStatus":     "Pending",
		"installMessage":    "Fleet 安装任务已进入队列",
		"managementCluster": cluster,
		"message":           "Fleet 安装任务已提交",
	}, nil
}

func fleetUninstallAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	cluster := mapString(a.Current, "managementCluster", "")
	if cluster == "" {
		return nil, fmt.Errorf("缺少 Fleet 管理集群")
	}
	if _, err := kubeclient.ClientsForClusterFromContext(ctx, cluster); err != nil {
		return nil, fmt.Errorf("管理集群 %s 当前不可访问: %w", cluster, err)
	}
	if !beginFleetJob(a.ID) {
		return nil, fmt.Errorf("Fleet 安装或卸载任务正在进行中")
	}
	a.Current["installStatus"] = "Pending"
	a.Current["installMessage"] = "Fleet 卸载任务已进入队列"
	a.Current["installStartedAt"] = crud.Now()
	delete(a.Current, "installFinishedAt")
	if _, err := a.Save(ctx); err != nil {
		endFleetJob(a.ID)
		return nil, err
	}
	identity := middleware.IdentityFromContext(ctx)
	id := a.ID
	go runFleetUninstallJob(id, cluster, identity)
	return map[string]any{
		"name":              mapString(a.Current, "name", ""),
		"installStatus":     "Pending",
		"installMessage":    "Fleet 卸载任务已进入队列",
		"managementCluster": cluster,
		"message":           "Fleet 卸载任务已提交",
	}, nil
}

func runFleetInstallJob(id uint64, cluster string, identity *middleware.RequestIdentity) {
	defer endFleetJob(id)
	ctx, cancel := fleetJobContext(identity)
	defer cancel()
	version := fleetChartVersion
	defaultWorkspace := fleetDefaultNamespace
	if current, err := loadFleetSettingByID(id); err == nil {
		if configured := mapString(current, "fleetVersion", ""); configured != "" {
			version = configured
		}
		if configured := mapString(current, "defaultWorkspace", ""); configured != "" {
			defaultWorkspace = configured
		}
	}
	err := installFleetCharts(ctx, cluster, version)
	if err == nil {
		clients, clientsErr := kubeclient.ClientsForClusterFromContext(ctx, cluster)
		if clientsErr != nil {
			err = clientsErr
		} else {
			err = ensureFleetNamespace(ctx, clients, defaultWorkspace, "Kcloude Fleet 默认 Workspace")
		}
		if err == nil {
			_ = callClusterInternal(ctx, http.MethodPost, "/internal/fleet/retry-pending", nil, nil)
		}
	}
	_ = updateFleetSetting(id, func(row map[string]any) {
		row["installFinishedAt"] = crud.Now()
		if err != nil {
			row["installStatus"] = "Failed"
			row["installMessage"] = err.Error()
			return
		}
		row["installStatus"] = "Succeeded"
		row["installMessage"] = "Fleet 组件安装完成"
		row["installedVersion"] = version
	})
}

func runFleetUninstallJob(id uint64, cluster string, identity *middleware.RequestIdentity) {
	defer endFleetJob(id)
	ctx, cancel := fleetJobContext(identity)
	defer cancel()
	err := uninstallFleetCharts(ctx, cluster)
	_ = updateFleetSetting(id, func(row map[string]any) {
		row["installFinishedAt"] = crud.Now()
		if err != nil {
			row["installStatus"] = "Failed"
			row["installMessage"] = err.Error()
			return
		}
		row["installStatus"] = "NotInstalled"
		row["installMessage"] = "Fleet 组件已卸载"
		row["installedVersion"] = ""
	})
}

func fleetJobContext(identity *middleware.RequestIdentity) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.Background(), fleetInstallTimeout)
	if identity != nil {
		ctx = middleware.WithIdentityGroups(ctx, identity.Actor, identity.Roles, identity.Groups)
	}
	return ctx, cancel
}

func fleetStatusAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	cluster := mapString(a.Current, "managementCluster", "")
	if cluster == "" {
		return nil, fmt.Errorf("缺少 Fleet 管理集群")
	}
	installation, err := queryFleetInstallation(ctx, cluster)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"settings":     a.Current,
		"installation": installation,
	}, nil
}

func queryFleetInstallation(ctx context.Context, cluster string) (map[string]any, error) {
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, fmt.Errorf("连接 Fleet 管理集群失败: %w", err)
	}
	required := strings.Split(fleetRequiredCRDResources, ",")
	crdServed := map[string]bool{}
	for _, resource := range required {
		crdServed[resource] = false
	}
	allCRDs := false
	if resources, discoverErr := clients.Kube.Discovery().ServerResourcesForGroupVersion(fleetGroup + "/" + fleetAPIVersion); discoverErr == nil && resources != nil {
		for _, resource := range resources.APIResources {
			if _, ok := crdServed[resource.Name]; ok {
				crdServed[resource.Name] = true
			}
		}
		allCRDs = true
		for _, present := range crdServed {
			if !present {
				allCRDs = false
				break
			}
		}
	}
	deployments, _ := clients.Kube.AppsV1().Deployments(fleetSystemNamespace).List(ctx, metav1.ListOptions{})
	deploymentRows := make([]map[string]any, 0, len(deployments.Items))
	allDeploymentsReady := len(deployments.Items) > 0
	for _, deployment := range deployments.Items {
		desired := int32(1)
		if deployment.Spec.Replicas != nil {
			desired = *deployment.Spec.Replicas
		}
		ready := desired > 0 && deployment.Status.ReadyReplicas >= desired
		if !ready {
			allDeploymentsReady = false
		}
		deploymentRows = append(deploymentRows, map[string]any{
			"name":          deployment.Name,
			"ready":         ready,
			"readyReplicas": deployment.Status.ReadyReplicas,
			"replicas":      desired,
		})
	}
	sort.Slice(deploymentRows, func(i, j int) bool {
		return fmt.Sprint(deploymentRows[i]["name"]) < fmt.Sprint(deploymentRows[j]["name"])
	})
	localCluster := map[string]any{"found": false, "ready": false}
	if crdServed["clusters"] {
		if object, getErr := clients.Dynamic.Resource(gvrFleetClusters).Namespace(fleetLocalNamespace).Get(ctx, "local", metav1.GetOptions{}); getErr == nil {
			localCluster = map[string]any{
				"found":     true,
				"name":      object.GetName(),
				"namespace": object.GetNamespace(),
				"ready":     fleetConditionTrue(object.Object, "Ready"),
				"state":     nestedString(object.Object, "status", "display", "state"),
			}
		}
	}
	releases := queryFleetHelmReleases(ctx, clients)
	installed := allCRDs && len(deployments.Items) > 0
	ready := installed && allDeploymentsReady && boolValue(localCluster["ready"])
	version := ""
	for _, release := range releases {
		if mapString(release, "name", "") == "fleet" {
			version = mapString(release, "chartVersion", "")
		}
	}
	message := ""
	switch {
	case !allCRDs:
		message = "Fleet CRD 尚未全部就绪"
	case !installed:
		message = "Fleet controller 尚未安装"
	case !allDeploymentsReady:
		message = "Fleet 控制面 Deployment 尚未全部 Ready"
	case !boolValue(localCluster["ready"]):
		message = "fleet-local 本地目标集群尚未 Ready"
	default:
		message = "Fleet 已安装并就绪"
	}
	return map[string]any{
		"managementCluster": cluster,
		"installed":         installed,
		"ready":             ready,
		"message":           message,
		"crds":              crdServed,
		"deployments":       deploymentRows,
		"localCluster":      localCluster,
		"helmReleases":      releases,
		"version":           version,
	}, nil
}

func queryFleetHelmReleases(ctx context.Context, clients *kubeclient.Clients) []map[string]any {
	rows := make([]map[string]any, 0)
	secrets, err := clients.Kube.CoreV1().Secrets(fleetSystemNamespace).List(ctx, metav1.ListOptions{LabelSelector: "owner=helm"})
	if err != nil {
		return rows
	}
	for i := range secrets.Items {
		secret := &secrets.Items[i]
		if string(secret.Type) != "helm.sh/release.v1" {
			continue
		}
		name := secret.Labels["name"]
		if name != "fleet" && name != "fleet-crd" {
			continue
		}
		rel, err := kubeclient.DecodeHelmRelease(secret.Data["release"])
		if err != nil {
			continue
		}
		rows = append(rows, map[string]any{
			"name":         name,
			"revision":     rel.Version,
			"chartVersion": rel.Chart.Metadata.Version,
			"status":       strings.ToLower(rel.Info.Status),
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		return mapString(rows[i], "name", "") < mapString(rows[j], "name", "")
	})
	return rows
}

func fleetConditionTrue(object map[string]any, conditionType string) bool {
	status, _ := object["status"].(map[string]any)
	conditions, _ := status["conditions"].([]any)
	for _, raw := range conditions {
		condition, _ := raw.(map[string]any)
		if mapString(condition, "type", "") == conditionType && strings.EqualFold(mapString(condition, "status", ""), "True") {
			return true
		}
	}
	return false
}

func nestedString(object map[string]any, keys ...string) string {
	var current any = object
	for _, key := range keys {
		value, ok := current.(map[string]any)
		if !ok {
			return ""
		}
		current = value[key]
	}
	if current == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(current))
}

func boolValue(value any) bool {
	result, _ := value.(bool)
	return result
}

func loadFleetSettingByID(id uint64) (map[string]any, error) {
	if fleetDB == nil {
		return nil, fmt.Errorf("Fleet 数据库不可用")
	}
	var raw []byte
	if err := fleetDB.QueryRow("SELECT data FROM `fleet_settings` WHERE id = ?", id).Scan(&raw); err != nil {
		return nil, err
	}
	data := map[string]any{}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	data["_id"] = id
	return data, nil
}

func updateFleetSetting(id uint64, mutate func(map[string]any)) error {
	if fleetDB == nil {
		return fmt.Errorf("Fleet 数据库不可用")
	}
	row, err := loadFleetSettingByID(id)
	if err != nil {
		return err
	}
	delete(row, "_id")
	mutate(row)
	raw, err := json.Marshal(row)
	if err != nil {
		return err
	}
	if _, err := fleetDB.Exec("UPDATE `fleet_settings` SET name = ?, data = ? WHERE id = ?", mapString(row, "name", "default"), raw, id); err != nil {
		return err
	}
	bumpFleetSettingsCache()
	return nil
}

func bumpFleetSettingsCache() {
	cache.New(config.Get("REDIS_ADDR", ""), config.Get("REDIS_PASSWORD", ""), 0).
		Bump(context.Background(), "kcloudde:crud:fleet_settings:ver")
}

func recoverInterruptedFleetJobs(ctx context.Context, conn *sql.DB) {
	if conn == nil {
		return
	}
	rows, err := conn.QueryContext(ctx,
		"SELECT id, data FROM `fleet_settings` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.installStatus')) IN ('Pending','Running')")
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id uint64
		var raw []byte
		if rows.Scan(&id, &raw) != nil {
			continue
		}
		data := map[string]any{}
		if json.Unmarshal(raw, &data) != nil {
			continue
		}
		data["installStatus"] = "Failed"
		data["installMessage"] = "服务重启导致 Fleet 安装/卸载任务中断，请重新操作"
		data["installFinishedAt"] = crud.Now()
		updated, _ := json.Marshal(data)
		_, _ = conn.ExecContext(ctx, "UPDATE `fleet_settings` SET data = ? WHERE id = ?", updated, id)
	}
}
