package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/response"
)

var hostedReconcileMu sync.Mutex

var hostedProviderFactory = newHostedCloudProvider

type hostedNormalized struct {
	Name                string
	Provider            string
	Version             string
	CloudCredentialName string
	FleetWorkspace      string
	Imported            bool
	Description         string
	Labels              map[string]any
	Annotations         map[string]any
	Config              map[string]any
	NodePools           []map[string]any
}

func hostedCredentialProvider(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "aks":
		return "azure"
	case "eks":
		return "amazonec2"
	case "gke":
		return "gce"
	default:
		return ""
	}
}

func detectHostedProvider(body map[string]any) string {
	found := ""
	for _, provider := range []string{"aks", "eks", "gke"} {
		if raw, ok := body[provider+"Config"]; ok && raw != nil {
			if len(asMap(raw)) == 0 && !mapBool(body, provider+"ConfigPresent", false) {
				continue
			}
			if found != "" {
				return ""
			}
			found = provider
		}
	}
	return found
}

func hostedConfigKeyCount(body map[string]any) int {
	count := 0
	for _, provider := range []string{"aks", "eks", "gke"} {
		if raw, ok := body[provider+"Config"]; ok && raw != nil {
			count++
		}
	}
	return count
}

func isHostedCluster(record map[string]any) bool {
	return mapBool(record, "hosted", false)
}

func copyMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func hostedDefaultVersion(provider string) string {
	switch provider {
	case "aks":
		return "1.29.5"
	case "eks":
		return "1.29"
	case "gke":
		return "1.29.5-gke.1000"
	default:
		return ""
	}
}

func hostedVersionFromConfig(provider string, cfg map[string]any, body map[string]any) string {
	if version := strings.TrimSpace(text(body["kubernetesVersion"])); version != "" {
		return version
	}
	switch provider {
	case "aks":
		return mapString(cfg, "kubernetesVersion", hostedDefaultVersion(provider))
	case "eks":
		return cfgString(cfg, "kubernetesVersion", "version")
	case "gke":
		return cfgString(cfg, "masterVersion", "kubernetesVersion", "nodeVersion")
	}
	return ""
}

func setHostedConfigVersion(provider string, cfg map[string]any, version string) {
	if version == "" {
		return
	}
	switch provider {
	case "aks":
		cfg["kubernetesVersion"] = version
	case "eks":
		cfg["kubernetesVersion"] = version
		if _, ok := cfg["version"]; ok {
			cfg["version"] = version
		}
	case "gke":
		cfg["masterVersion"] = version
		if strings.TrimSpace(text(cfg["nodeVersion"])) == "" {
			cfg["nodeVersion"] = version
		}
	}
}

func normalizeHostedNodePools(provider string, cfg map[string]any, clusterName string) ([]map[string]any, error) {
	unified := make([]map[string]any, 0)
	seen := map[string]bool{}
	switch provider {
	case "aks":
		list := asList(cfg["nodePools"])
		if len(list) == 0 {
			list = []any{map[string]any{"name": "agentpool", "count": 1, "mode": "System", "vmSize": "Standard_DS2_v2"}}
		}
		normalized := make([]any, 0, len(list))
		for index, item := range list {
			raw := copyMap(asMap(item))
			poolName := strings.TrimSpace(text(raw["name"]))
			if poolName == "" {
				poolName = fmt.Sprintf("pool%d", index+1)
			}
			if !dnsLabelPattern.MatchString(poolName) {
				return nil, errUnprocessable("AKS 节点池名称必须为合法 DNS 名称: %q", poolName)
			}
			if seen[poolName] {
				return nil, errUnprocessable("AKS 节点池名称重复: %s", poolName)
			}
			seen[poolName] = true
			count := mapInt(raw, "count", 1)
			if count < 0 {
				return nil, errUnprocessable("AKS 节点池 %s 的 count 不能为负数", poolName)
			}
			auto := mapBool(raw, "enableAutoScaling", mapBool(raw, "autoScaling", false))
			minCount := mapInt(raw, "minCount", count)
			maxCount := mapInt(raw, "maxCount", max(1, count))
			if auto && (minCount < 0 || maxCount < minCount) {
				return nil, errUnprocessable("AKS 节点池 %s 的自动伸缩范围无效", poolName)
			}
			raw["name"] = poolName
			raw["count"] = count
			raw["enableAutoScaling"] = auto
			if auto {
				raw["minCount"] = minCount
				raw["maxCount"] = maxCount
			}
			if text(raw["vmSize"]) == "" {
				raw["vmSize"] = "Standard_DS2_v2"
			}
			normalized = append(normalized, raw)
			unified = append(unified, map[string]any{
				"name": poolName, "count": count, "min": minCount, "max": maxCount,
				"autoScaling": auto, "raw": raw,
			})
		}
		cfg["nodePools"] = normalized
	case "eks":
		list := asList(cfg["nodeGroups"])
		if len(list) == 0 {
			list = []any{map[string]any{"name": "ng-1", "instanceType": "t3.medium", "desiredSize": 1, "minSize": 1, "maxSize": 1}}
		}
		normalized := make([]any, 0, len(list))
		for index, item := range list {
			raw := copyMap(asMap(item))
			groupName := strings.TrimSpace(text(raw["name"]))
			if groupName == "" {
				groupName = fmt.Sprintf("ng-%d", index+1)
			}
			if !dnsLabelPattern.MatchString(groupName) {
				return nil, errUnprocessable("EKS 节点组名称必须为合法 DNS 名称: %q", groupName)
			}
			if seen[groupName] {
				return nil, errUnprocessable("EKS 节点组名称重复: %s", groupName)
			}
			seen[groupName] = true
			desired := mapInt(raw, "desiredSize", mapInt(raw, "count", 1))
			minSize := mapInt(raw, "minSize", mapInt(raw, "min", desired))
			maxSize := mapInt(raw, "maxSize", mapInt(raw, "max", desired))
			if desired < 0 || minSize < 0 || maxSize < minSize || desired < minSize || desired > maxSize {
				return nil, errUnprocessable("EKS 节点组 %s 的节点数量范围无效", groupName)
			}
			if text(raw["instanceType"]) == "" {
				raw["instanceType"] = "t3.medium"
			}
			raw["name"] = groupName
			raw["desiredSize"] = desired
			raw["minSize"] = minSize
			raw["maxSize"] = maxSize
			normalized = append(normalized, raw)
			unified = append(unified, map[string]any{
				"name": groupName, "count": desired, "min": minSize, "max": maxSize,
				"autoScaling": maxSize > minSize, "raw": raw,
			})
		}
		cfg["nodeGroups"] = normalized
	case "gke":
		list := asList(cfg["nodePools"])
		if len(list) == 0 {
			list = []any{map[string]any{"name": "default-pool", "initialNodeCount": 1, "config": map[string]any{"machineType": "e2-medium"}}}
		}
		normalized := make([]any, 0, len(list))
		for index, item := range list {
			raw := copyMap(asMap(item))
			poolName := strings.TrimSpace(text(raw["name"]))
			if poolName == "" {
				poolName = fmt.Sprintf("pool-%d", index+1)
			}
			if !dnsLabelPattern.MatchString(poolName) {
				return nil, errUnprocessable("GKE 节点池名称必须为合法 DNS 名称: %q", poolName)
			}
			if seen[poolName] {
				return nil, errUnprocessable("GKE 节点池名称重复: %s", poolName)
			}
			seen[poolName] = true
			count := mapInt(raw, "initialNodeCount", mapInt(raw, "count", 1))
			if count < 0 {
				return nil, errUnprocessable("GKE 节点池 %s 的 initialNodeCount 不能为负数", poolName)
			}
			autoMap := mapMap(raw, "autoscaling")
			auto := mapBool(raw, "autoScaling", mapBool(autoMap, "enabled", false))
			minCount := mapInt(raw, "minNodeCount", mapInt(autoMap, "minNodeCount", count))
			maxCount := mapInt(raw, "maxNodeCount", mapInt(autoMap, "maxNodeCount", max(1, count)))
			if auto && (minCount < 0 || maxCount < minCount) {
				return nil, errUnprocessable("GKE 节点池 %s 的自动伸缩范围无效", poolName)
			}
			configMap := copyMap(mapMap(raw, "config"))
			if text(configMap["machineType"]) == "" {
				configMap["machineType"] = mapString(raw, "machineType", "e2-medium")
			}
			raw["name"] = poolName
			raw["initialNodeCount"] = count
			raw["config"] = configMap
			raw["autoscaling"] = map[string]any{"enabled": auto, "minNodeCount": minCount, "maxNodeCount": maxCount}
			normalized = append(normalized, raw)
			unified = append(unified, map[string]any{
				"name": poolName, "count": count, "min": minCount, "max": maxCount,
				"autoScaling": auto, "raw": raw,
			})
		}
		cfg["nodePools"] = normalized
	default:
		return nil, errUnprocessable("不支持的托管集群驱动: %s", provider)
	}
	return unified, nil
}

func hostedRegion(provider string, cfg map[string]any) string {
	switch provider {
	case "aks":
		return cfgString(cfg, "resourceLocation", "location")
	case "eks":
		return cfgString(cfg, "region")
	case "gke":
		return cfgString(cfg, "region", "zone", "location")
	}
	return ""
}

func (a *provisioningApp) validateHostedCredential(ctx context.Context, c *app.RequestContext, provider, credentialName string, requireOwnership bool) error {
	credentialName = strings.TrimSpace(credentialName)
	if credentialName == "" {
		return errUnprocessable("缺少 cloudCredentialName")
	}
	_, cred, err := a.credentialRecordByRef(ctx, credentialName)
	if err != nil {
		return errUnprocessable("云凭据 %s 不存在", credentialName)
	}
	if requireOwnership {
		if err := requireAdminOrCreator(c, cred); err != nil {
			return errUnprocessable("无权访问云凭据 %s", credentialName)
		}
	}
	expected := hostedCredentialProvider(provider)
	actual := strings.ToLower(strings.TrimSpace(text(cred["providerType"])))
	if expected == "" || actual != expected {
		return errUnprocessable("云凭据类型 %s 与托管集群驱动 %s 不匹配（需要 %s）", actual, provider, expected)
	}
	return nil
}

func (a *provisioningApp) normalizeHostedConfig(ctx context.Context, c *app.RequestContext, body map[string]any, requireOwnership bool) (*hostedNormalized, error) {
	provider := detectHostedProvider(body)
	if provider == "" {
		if hostedConfigKeyCount(body) > 1 {
			return nil, errUnprocessable("一次只能指定一种托管集群配置（aksConfig/eksConfig/gkeConfig）")
		}
		return nil, errUnprocessable("缺少托管集群配置（aksConfig/eksConfig/gkeConfig）")
	}
	name := strings.TrimSpace(text(body["name"]))
	if !dnsLabelPattern.MatchString(name) {
		return nil, errUnprocessable("集群名称必须为合法 DNS 名称")
	}
	if _, err := a.requireActiveKontainerDriver(ctx, provider); err != nil {
		return nil, err
	}
	credentialName := strings.TrimSpace(text(body["cloudCredentialName"]))
	if err := a.validateHostedCredential(ctx, c, provider, credentialName, requireOwnership); err != nil {
		return nil, err
	}
	cfg := copyMap(asMap(body[provider+"Config"]))
	switch provider {
	case "aks":
		if text(cfg["name"]) == "" {
			cfg["name"] = name
		}
		if !dnsLabelPattern.MatchString(text(cfg["name"])) {
			return nil, errUnprocessable("AKS 集群名称必须为合法 DNS 名称")
		}
		if text(cfg["resourceGroup"]) == "" {
			return nil, errUnprocessable("aksConfig.resourceGroup 不能为空")
		}
		location := cfgString(cfg, "resourceLocation", "location")
		if location == "" {
			return nil, errUnprocessable("aksConfig.resourceLocation 不能为空")
		}
		cfg["resourceLocation"] = location
		if text(cfg["dnsPrefix"]) == "" {
			cfg["dnsPrefix"] = name
		}
	case "eks":
		if text(cfg["name"]) == "" {
			cfg["name"] = name
		}
		if !dnsLabelPattern.MatchString(text(cfg["name"])) {
			return nil, errUnprocessable("EKS 集群名称必须为合法 DNS 名称")
		}
		if text(cfg["region"]) == "" {
			return nil, errUnprocessable("eksConfig.region 不能为空")
		}
	case "gke":
		if text(cfg["name"]) == "" {
			cfg["name"] = name
		}
		if !dnsLabelPattern.MatchString(text(cfg["name"])) {
			return nil, errUnprocessable("GKE 集群名称必须为合法 DNS 名称")
		}
		if text(cfg["projectName"]) == "" {
			return nil, errUnprocessable("gkeConfig.projectName 不能为空")
		}
		if cfgString(cfg, "region", "zone", "location") == "" {
			return nil, errUnprocessable("gkeConfig.region 或 zone 不能为空")
		}
	}
	version := hostedVersionFromConfig(provider, cfg, body)
	if version == "" {
		version = hostedDefaultVersion(provider)
	}
	setHostedConfigVersion(provider, cfg, version)
	pools, err := normalizeHostedNodePools(provider, cfg, name)
	if err != nil {
		return nil, err
	}
	fleetWorkspace := strings.TrimSpace(text(body["fleetWorkspaceName"]))
	if fleetWorkspace == "" {
		fleetWorkspace = a.setting(ctx, "fleet-default-workspace-name", "fleet-default")
	}
	if !dnsLabelPattern.MatchString(fleetWorkspace) {
		return nil, errUnprocessable("fleetWorkspaceName 必须是合法 DNS 名称")
	}
	return &hostedNormalized{
		Name: name, Provider: provider, Version: version, CloudCredentialName: credentialName,
		FleetWorkspace: fleetWorkspace, Imported: mapBool(body, "import", false),
		Description: text(body["description"]), Labels: mapStringMap(body["labels"]),
		Annotations: mapStringMap(body["annotations"]), Config: cfg, NodePools: pools,
	}, nil
}

func initialHostedConditions(imported bool) []any {
	reason := "Creating"
	message := "等待控制器调用云 API 创建集群"
	if imported {
		reason = "Importing"
		message = "等待控制器读取云集群并生成 kubeconfig"
	}
	conditions := []any{}
	conditions = setCondition(conditions, "Created", "False", reason, message)
	conditions = setCondition(conditions, "Updated", "False", "Pending", "等待控制器处理")
	conditions = setCondition(conditions, "Ready", "False", "Provisioning", "托管集群正在供给")
	conditions = setCondition(conditions, "Waiting", "True", "WaitingForCloud", "等待云 API 完成")
	conditions = setCondition(conditions, "BackendUpdateSynced", "False", "Pending", "等待云端更新同步")
	conditions = setCondition(conditions, "FrontendUpdateSynced", "False", "Pending", "等待平台记录同步")
	return conditions
}

func (a *provisioningApp) createHostedCluster(ctx context.Context, c *app.RequestContext, body map[string]any) (map[string]any, error) {
	norm, err := a.normalizeHostedConfig(ctx, c, body, true)
	if err != nil {
		return nil, err
	}
	if _, _, err := a.loadByName(ctx, "provisioning_clusters", norm.Name); err == nil {
		return nil, errConflict("集群 %s 已存在", norm.Name)
	}
	clusterID, err := newClusterID()
	if err != nil {
		return nil, err
	}
	actor := requestActor(c)
	if actor == "" {
		actor = "system"
	}
	importMode := "hosted"
	if norm.Imported {
		importMode = "kubeconfig"
	}
	conditions := initialHostedConditions(norm.Imported)
	platformPayload := map[string]any{
		"name": norm.Name, "clusterId": clusterID, "description": norm.Description,
		"labels": norm.Labels, "annotations": norm.Annotations,
		"provider": norm.Provider, "driver": norm.Provider, "region": hostedRegion(norm.Provider, norm.Config),
		"env": "开发", "fleetWorkspaceName": norm.FleetWorkspace, "kubernetesVersion": norm.Version,
		"owner": actor, "status": "Provisioning", "syncStatus": "Pending", "agentStatus": "Waiting",
		"importMode": importMode, "conditions": conditions,
	}
	if _, err := a.createClusterRecord(ctx, platformPayload); err != nil {
		return nil, err
	}
	now := nowRFC()
	operationType := "create"
	if norm.Imported {
		operationType = "import"
	}
	record := map[string]any{
		"name": norm.Name, "clusterId": clusterID, "hosted": true, "provider": norm.Provider,
		"description": norm.Description, "labels": norm.Labels, "annotations": norm.Annotations,
		"creator": actor, "owners": []any{actor}, "cloudCredentialName": norm.CloudCredentialName,
		"fleetWorkspaceName": norm.FleetWorkspace, "imported": norm.Imported, "importMode": importMode,
		"config": norm.Config, "nodePools": toAnySlice(norm.NodePools), "kubernetesVersion": norm.Version,
		"currentVersion": "", "endpoint": "", "apiServer": "", "nodePoolStatus": []any{}, "nodeCount": 0,
		"status": "Provisioning", "generation": 1, "observedGeneration": 0, "conditions": conditions,
		"operation": map[string]any{
			"type": operationType, "status": "Pending", "attempts": 0, "maxAttempts": 3,
			"generation": 1, "message": "", "startedAt": "", "completedAt": "", "nextRetryAt": "",
		},
		"refreshing": false, "refreshStartedAt": "", "lastRefreshAt": "", "lastRefreshError": "",
		"kubeconfigStored": false, "backendUpdateSynced": false, "frontendUpdateSynced": false,
		"acceptance": "unverified", "createdAt": now, "updatedAt": now,
	}
	id, err := a.insert(ctx, "provisioning_clusters", norm.Name, record)
	if err != nil {
		_ = a.deleteClusterRecord(ctx, norm.Name)
		return nil, err
	}
	record["_id"] = id
	if err := a.ensureClusterOwner(ctx, norm.Name, actor); err != nil {
		a.logCluster(ctx, norm.Name, "warning", "初始化 cluster-owner 绑定失败: "+err.Error(), 1)
	}
	a.logCluster(ctx, norm.Name, "info", fmt.Sprintf("托管集群 %s 已创建（%s），等待控制器处理 %s 意图", norm.Name, norm.Provider, operationType), 1)
	a.writeAudit(ctx, c, "创建托管集群", "provisioning/clusters", norm.Name, norm.Provider)
	go a.reconcileHostedCluster(context.Background(), id)
	return clusterView(record), nil
}

func toAnySlice(list []map[string]any) []any {
	out := make([]any, 0, len(list))
	for _, item := range list {
		out = append(out, item)
	}
	return out
}

func hostedRefreshInterval(ctx context.Context, a *provisioningApp, provider string) time.Duration {
	key := strings.ToLower(provider) + "-refresh"
	raw := strings.TrimSpace(a.setting(ctx, key, "300"))
	seconds := 300
	if parsed, err := strconvAtoi(raw); err == nil {
		seconds = parsed
	}
	if seconds <= 0 {
		return 0
	}
	return time.Duration(seconds) * time.Second
}

func strconvAtoi(raw string) (int, error) {
	value := 0
	if raw == "" {
		return 0, errors.New("empty")
	}
	for _, ch := range raw {
		if ch < '0' || ch > '9' {
			return 0, errors.New("invalid")
		}
		value = value*10 + int(ch-'0')
	}
	return value, nil
}

func hostedRetryBase() time.Duration {
	raw := strings.TrimSpace(os.Getenv("PROVISIONING_RETRY_BASE"))
	if raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			return d
		}
	}
	return 2 * time.Second
}

func hostedDue(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return true
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return true
	}
	return !time.Now().UTC().Before(t)
}

func hostedNextRetry(delay time.Duration) string {
	return time.Now().UTC().Add(delay).Format(time.RFC3339)
}

func (a *provisioningApp) decryptHostedCredential(ctx context.Context, record map[string]any) (map[string]any, error) {
	name := text(record["cloudCredentialName"])
	if name == "" {
		return nil, errors.New("集群缺少 cloudCredentialName")
	}
	_, cred, err := a.credentialRecordByRef(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("读取云凭据 %s 失败: %w", name, err)
	}
	enc := text(cred["encryptedData"])
	if enc == "" {
		return nil, fmt.Errorf("云凭据 %s 缺少密文", name)
	}
	return decryptCredentialData(enc)
}

func hostedDesired(record map[string]any) hostedCloudDesired {
	return hostedCloudDesired{
		Version: text(record["kubernetesVersion"]), NodePools: toMapSlice(asList(record["nodePools"])),
		Config: mapMap(record, "config"),
	}
}

func toMapSlice(list []any) []map[string]any {
	out := make([]map[string]any, 0, len(list))
	for _, item := range list {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func hostedCloudReady(state hostedCloudState) bool {
	if state.Status != "Active" {
		return false
	}
	for _, item := range state.NodePools {
		status := strings.ToLower(text(asMap(item)["status"]))
		switch status {
		case "", "succeeded", "active", "running", "ready":
		default:
			return false
		}
	}
	return true
}

func hostedPoolsMatch(state hostedCloudState, desired []map[string]any) bool {
	actual := map[string]map[string]any{}
	for _, item := range state.NodePools {
		pool := asMap(item)
		actual[text(pool["name"])] = pool
	}
	for _, item := range desired {
		pool := asMap(item)
		name := text(pool["name"])
		found := actual[name]
		if found == nil {
			return false
		}
		if mapInt(found, "count", -1) != mapInt(pool, "count", 0) {
			return false
		}
	}
	return true
}

func applyHostedCloudState(record map[string]any, state hostedCloudState) {
	if state.Version != "" {
		record["currentVersion"] = state.Version
	}
	if state.Endpoint != "" {
		record["endpoint"] = state.Endpoint
		record["apiServer"] = state.Endpoint
	}
	record["nodePoolStatus"] = toAnySlice(state.NodePools)
	record["nodeCount"] = state.NodeCount
}

func hostedPlatformConditions(record map[string]any) []any {
	return clusterConditions(record)
}

func (a *provisioningApp) syncHostedPlatformRecord(ctx context.Context, record map[string]any, kubeconfigEnc string) error {
	payload := map[string]any{
		"description": record["description"], "labels": record["labels"], "annotations": record["annotations"],
		"kubernetesVersion": record["kubernetesVersion"], "version": record["currentVersion"],
		"fleetWorkspaceName": record["fleetWorkspaceName"], "status": record["status"],
		"conditions": record["conditions"], "apiServer": record["apiServer"],
	}
	if kubeconfigEnc != "" {
		payload["kubeconfigEnc"] = kubeconfigEnc
	}
	_, err := a.updateClusterRecord(ctx, text(record["name"]), payload)
	return err
}

func (a *provisioningApp) finalizeHostedCreate(ctx context.Context, id uint64, record map[string]any, provider hostedCloudProvider, creds map[string]any, state hostedCloudState) error {
	name := text(record["name"])
	cfg := mapMap(record, "config")
	kubeconfig, err := provider.Kubeconfig(ctx, creds, cfg, name)
	if err != nil {
		return err
	}
	encrypted, err := k8s.EncryptSecret(kubeconfig)
	if err != nil {
		return fmt.Errorf("加密 kubeconfig 失败: %w", err)
	}
	now := nowRFC()
	applyHostedCloudState(record, state)
	if mapBool(record, "imported", false) && state.Version != "" {
		record["kubernetesVersion"] = state.Version
		setHostedConfigVersion(text(record["provider"]), cfg, state.Version)
		record["config"] = cfg
	}
	record["status"] = "Active"
	record["observedGeneration"] = mapInt(record, "generation", 1)
	conditions := clusterConditions(record)
	conditions = setCondition(conditions, "Created", "True", "CloudClusterReady", "云端集群已就绪")
	conditions = setCondition(conditions, "Updated", "True", "Reconciled", "期望配置已生效")
	conditions = setCondition(conditions, "Ready", "True", "ClusterReady", "托管集群已就绪")
	conditions = setCondition(conditions, "Waiting", "False", "Ready", "云 API 已完成")
	conditions = setCondition(conditions, "BackendUpdateSynced", "True", "Synced", "云端状态已同步")
	conditions = setCondition(conditions, "FrontendUpdateSynced", "True", "Synced", "平台集群记录已同步")
	record["conditions"] = conditions
	record["backendUpdateSynced"] = true
	record["frontendUpdateSynced"] = true
	record["kubeconfigStored"] = true
	record["kubeconfigUpdatedAt"] = now
	record["lastRefreshAt"] = now
	record["lastRefreshError"] = ""
	op := mapMap(record, "operation")
	op["status"] = "Completed"
	op["stage"] = "done"
	op["message"] = "云端集群已就绪"
	op["completedAt"] = now
	op["nextRetryAt"] = ""
	record["operation"] = op
	record["updatedAt"] = now
	if err := a.syncHostedPlatformRecord(ctx, record, encrypted); err != nil {
		a.logCluster(ctx, name, "warning", "回写平台集群记录失败: "+err.Error(), mapInt(record, "generation", 1))
	}
	if err := a.saveCluster(ctx, id, name, record); err != nil {
		return err
	}
	a.logCluster(ctx, name, "info", fmt.Sprintf("托管集群 %s 已就绪（%s）", name, text(record["provider"])), mapInt(record, "generation", 1))
	return nil
}

func (a *provisioningApp) hostedOperationFailure(ctx context.Context, id uint64, record map[string]any, opErr error, rollback bool) {
	name := text(record["name"])
	op := mapMap(record, "operation")
	attempts := mapInt(op, "attempts", 0) + 1
	maxAttempts := mapInt(op, "maxAttempts", 3)
	if maxAttempts <= 0 {
		maxAttempts = 3
	}
	op["attempts"] = attempts
	op["message"] = opErr.Error()
	now := nowRFC()
	record["updatedAt"] = now
	gen := mapInt(record, "generation", 1)
	opType := text(op["type"])
	if attempts < maxAttempts {
		op["status"] = "Pending"
		op["nextRetryAt"] = hostedNextRetry(hostedRetryBase() * time.Duration(attempts))
		record["operation"] = op
		conditions := clusterConditions(record)
		switch opType {
		case "create", "import":
			conditions = setCondition(conditions, "Created", "False", "CloudRetrying", "云 API 操作失败，准备重试: "+opErr.Error())
			conditions = setCondition(conditions, "Ready", "False", "Provisioning", "等待云 API 重试")
		case "update":
			conditions = setCondition(conditions, "Updated", "False", "UpdateRetrying", "云端更新失败，准备重试: "+opErr.Error())
			conditions = setCondition(conditions, "BackendUpdateSynced", "False", "UpdateRetrying", "等待云端更新重试")
			conditions = setCondition(conditions, "FrontendUpdateSynced", "False", "UpdateRetrying", "等待平台记录同步")
			conditions = setCondition(conditions, "Ready", "False", "Updating", "正在重试更新")
		case "delete":
			conditions = setCondition(conditions, "Ready", "False", "DeleteRetrying", "云端删除失败，准备重试: "+opErr.Error())
			record["deleteError"] = opErr.Error()
		}
		record["conditions"] = conditions
		_ = a.saveCluster(ctx, id, name, record)
		_ = a.syncHostedPlatformRecord(ctx, record, "")
		a.logCluster(ctx, name, "warning", fmt.Sprintf("托管集群 %s 操作 %s 失败（第 %d/%d 次），稍后重试: %v", name, opType, attempts, maxAttempts, opErr), gen)
		return
	}
	op["status"] = "Failed"
	op["completedAt"] = now
	op["nextRetryAt"] = ""
	record["operation"] = op
	conditions := clusterConditions(record)
	switch opType {
	case "create", "import":
		record["status"] = "Failed"
		conditions = setCondition(conditions, "Created", "False", "CloudOperationFailed", opErr.Error())
		conditions = setCondition(conditions, "Updated", "False", "CloudOperationFailed", opErr.Error())
		conditions = setCondition(conditions, "Ready", "False", "CloudOperationFailed", opErr.Error())
		conditions = setCondition(conditions, "Waiting", "False", "Failed", "云 API 操作失败")
	case "update":
		if rollback {
			if provider, err := hostedProviderFactory(text(record["provider"])); err == nil {
				if creds, credErr := a.decryptHostedCredential(ctx, record); credErr == nil {
					if state, getErr := provider.Get(ctx, creds, mapMap(record, "config"), name); getErr == nil {
						applyHostedCloudState(record, state)
						if state.Version != "" {
							record["kubernetesVersion"] = state.Version
							cfg := mapMap(record, "config")
							setHostedConfigVersion(text(record["provider"]), cfg, state.Version)
							record["config"] = cfg
						}
						if hostedCloudReady(state) {
							record["status"] = "Active"
							conditions = setCondition(conditions, "Ready", "True", "RolledBack", "已回滚到云端当前版本")
						} else {
							record["status"] = "Failed"
							conditions = setCondition(conditions, "Ready", "False", "UpdateFailed", opErr.Error())
						}
					} else {
						record["status"] = "Failed"
						conditions = setCondition(conditions, "Ready", "False", "UpdateFailed", opErr.Error())
					}
				} else {
					record["status"] = "Failed"
					conditions = setCondition(conditions, "Ready", "False", "UpdateFailed", opErr.Error())
				}
			} else {
				record["status"] = "Failed"
				conditions = setCondition(conditions, "Ready", "False", "UpdateFailed", opErr.Error())
			}
		} else {
			record["status"] = "Failed"
			conditions = setCondition(conditions, "Ready", "False", "UpdateFailed", opErr.Error())
		}
		conditions = setCondition(conditions, "Updated", "False", "UpdateFailed", opErr.Error())
		conditions = setCondition(conditions, "BackendUpdateSynced", "False", "UpdateFailed", opErr.Error())
		conditions = setCondition(conditions, "FrontendUpdateSynced", "False", "UpdateFailed", opErr.Error())
		record["lastUpdateError"] = opErr.Error()
	case "delete":
		record["status"] = "Failed"
		record["deleteError"] = opErr.Error()
		conditions = setCondition(conditions, "Ready", "False", "DeleteFailed", opErr.Error())
	}
	record["conditions"] = conditions
	_ = a.saveCluster(ctx, id, name, record)
	_ = a.syncHostedPlatformRecord(ctx, record, "")
	a.logCluster(ctx, name, "error", fmt.Sprintf("托管集群 %s 操作 %s 重试 %d 次后失败: %v", name, opType, maxAttempts, opErr), gen)
}

func (a *provisioningApp) executeHostedCreate(ctx context.Context, id uint64, record map[string]any, provider hostedCloudProvider, creds map[string]any, imported bool) error {
	name := text(record["name"])
	op := mapMap(record, "operation")
	stage := text(op["stage"])
	desired := hostedDesired(record)
	var state hostedCloudState
	var err error
	if imported {
		state, err = provider.Get(ctx, creds, mapMap(record, "config"), name)
		if err == nil {
			applyHostedCloudState(record, state)
			if hostedCloudReady(state) {
				return a.finalizeHostedCreate(ctx, id, record, provider, creds, state)
			}
			op["status"] = "InProgress"
			op["stage"] = "awaiting"
			op["nextRetryAt"] = hostedNextRetry(hostedRetryBase())
			op["startedAt"] = mapString(op, "startedAt", nowRFC())
			record["operation"] = op
			record["updatedAt"] = nowRFC()
			return a.saveCluster(ctx, id, name, record)
		}
		return err
	}
	if stage == "" {
		state, err = provider.Create(ctx, creds, mapMap(record, "config"), name, desired)
		if err != nil {
			return err
		}
		applyHostedCloudState(record, state)
		op["startedAt"] = nowRFC()
		if hostedCloudReady(state) {
			updated, updateErr := provider.Update(ctx, creds, mapMap(record, "config"), name, desired)
			if updateErr != nil {
				return updateErr
			}
			state = updated
			applyHostedCloudState(record, state)
			if hostedCloudReady(state) && hostedPoolsMatch(state, desired.NodePools) {
				return a.finalizeHostedCreate(ctx, id, record, provider, creds, state)
			}
		}
		op["status"] = "InProgress"
		op["stage"] = "awaiting"
		op["nextRetryAt"] = hostedNextRetry(hostedRetryBase())
		record["operation"] = op
		record["status"] = "Provisioning"
		record["updatedAt"] = nowRFC()
		record["conditions"] = setCondition(clusterConditions(record), "Waiting", "True", "WaitingForCloud", "等待云 API 完成创建")
		_ = a.saveCluster(ctx, id, name, record)
		_ = a.syncHostedPlatformRecord(ctx, record, "")
		return nil
	}
	state, err = provider.Get(ctx, creds, mapMap(record, "config"), name)
	if err != nil {
		return err
	}
	applyHostedCloudState(record, state)
	if state.Status == "Failed" {
		return errors.New("云集群状态为 Failed")
	}
	if hostedCloudReady(state) {
		updated, updateErr := provider.Update(ctx, creds, mapMap(record, "config"), name, desired)
		if updateErr != nil {
			return updateErr
		}
		state = updated
		applyHostedCloudState(record, state)
		if hostedCloudReady(state) && hostedPoolsMatch(state, desired.NodePools) {
			return a.finalizeHostedCreate(ctx, id, record, provider, creds, state)
		}
	}
	op["status"] = "InProgress"
	op["stage"] = "awaiting"
	op["nextRetryAt"] = hostedNextRetry(hostedRetryBase())
	record["operation"] = op
	record["status"] = "Provisioning"
	record["updatedAt"] = nowRFC()
	record["conditions"] = setCondition(clusterConditions(record), "Waiting", "True", "WaitingForCloud", "等待云 API 完成创建")
	return a.saveCluster(ctx, id, name, record)
}

func (a *provisioningApp) finalizeHostedUpdate(ctx context.Context, id uint64, record map[string]any, provider hostedCloudProvider, creds map[string]any, state hostedCloudState) error {
	name := text(record["name"])
	cfg := mapMap(record, "config")
	kubeconfigEnc := ""
	if provider.RenewsKubeconfig() {
		kubeconfig, err := provider.Kubeconfig(ctx, creds, cfg, name)
		if err != nil {
			return err
		}
		encrypted, err := k8s.EncryptSecret(kubeconfig)
		if err != nil {
			return err
		}
		kubeconfigEnc = encrypted
		record["kubeconfigStored"] = true
		record["kubeconfigUpdatedAt"] = nowRFC()
	}
	now := nowRFC()
	applyHostedCloudState(record, state)
	record["status"] = "Active"
	record["observedGeneration"] = mapInt(record, "generation", 1)
	conditions := clusterConditions(record)
	conditions = setCondition(conditions, "Created", "True", "CloudClusterReady", "云端集群已就绪")
	conditions = setCondition(conditions, "Updated", "True", "Reconciled", "期望配置已生效")
	conditions = setCondition(conditions, "Ready", "True", "ClusterReady", "托管集群已就绪")
	conditions = setCondition(conditions, "Waiting", "False", "Ready", "云 API 已完成")
	conditions = setCondition(conditions, "BackendUpdateSynced", "True", "Synced", "云端状态已同步")
	conditions = setCondition(conditions, "FrontendUpdateSynced", "True", "Synced", "平台集群记录已同步")
	record["conditions"] = conditions
	record["backendUpdateSynced"] = true
	record["frontendUpdateSynced"] = true
	record["lastUpdateError"] = ""
	record["lastRefreshAt"] = now
	record["lastRefreshError"] = ""
	op := mapMap(record, "operation")
	op["status"] = "Completed"
	op["stage"] = "done"
	op["message"] = "云端更新已生效"
	op["completedAt"] = now
	op["nextRetryAt"] = ""
	record["operation"] = op
	record["updatedAt"] = now
	if err := a.syncHostedPlatformRecord(ctx, record, kubeconfigEnc); err != nil {
		a.logCluster(ctx, name, "warning", "回写平台集群记录失败: "+err.Error(), mapInt(record, "generation", 1))
	}
	if err := a.saveCluster(ctx, id, name, record); err != nil {
		return err
	}
	a.logCluster(ctx, name, "info", fmt.Sprintf("托管集群 %s 更新完成（版本 %s）", name, text(record["currentVersion"])), mapInt(record, "generation", 1))
	return nil
}

func (a *provisioningApp) executeHostedUpdate(ctx context.Context, id uint64, record map[string]any, provider hostedCloudProvider, creds map[string]any) error {
	name := text(record["name"])
	op := mapMap(record, "operation")
	desired := hostedDesired(record)
	stage := text(op["stage"])
	var state hostedCloudState
	var err error
	if stage == "" {
		state, err = provider.Update(ctx, creds, mapMap(record, "config"), name, desired)
		if err != nil {
			return err
		}
		op["startedAt"] = nowRFC()
	} else {
		state, err = provider.Get(ctx, creds, mapMap(record, "config"), name)
		if err != nil {
			return err
		}
	}
	applyHostedCloudState(record, state)
	if state.Status == "Failed" {
		return errors.New("云集群状态为 Failed")
	}
	versionOK := desired.Version == "" || state.Version == desired.Version
	if hostedCloudReady(state) && versionOK && hostedPoolsMatch(state, desired.NodePools) {
		return a.finalizeHostedUpdate(ctx, id, record, provider, creds, state)
	}
	op["status"] = "InProgress"
	op["stage"] = "awaiting"
	op["nextRetryAt"] = hostedNextRetry(hostedRetryBase())
	record["operation"] = op
	record["status"] = "Updating"
	record["updatedAt"] = nowRFC()
	record["conditions"] = setCondition(clusterConditions(record), "Updated", "False", "Updating", "等待云 API 完成更新")
	return a.saveCluster(ctx, id, name, record)
}

func (a *provisioningApp) executeHostedDelete(ctx context.Context, id uint64, record map[string]any, provider hostedCloudProvider, creds map[string]any) error {
	name := text(record["name"])
	if err := provider.Delete(ctx, creds, mapMap(record, "config"), name); err != nil {
		return err
	}
	if err := a.deleteClusterRecord(ctx, name); err != nil {
		return fmt.Errorf("删除平台集群记录失败: %w", err)
	}
	if err := a.deleteRow(ctx, "provisioning_clusters", id); err != nil {
		return err
	}
	return nil
}

func (a *provisioningApp) reconcileHostedCluster(ctx context.Context, id uint64) error {
	hostedReconcileMu.Lock()
	defer hostedReconcileMu.Unlock()
	record, err := a.loadByID(ctx, "provisioning_clusters", id)
	if err != nil {
		return err
	}
	if !isHostedCluster(record) {
		return nil
	}
	if mapBool(record, "paused", false) {
		return nil
	}
	op := mapMap(record, "operation")
	if len(op) > 0 && text(op["status"]) != "Completed" {
		if text(op["status"]) == "Failed" {
			return nil
		}
		if !hostedDue(text(op["nextRetryAt"])) {
			return nil
		}
		claimed, claimErr := a.claimHostedOperation(ctx, id)
		if claimErr != nil {
			return claimErr
		}
		if !claimed {
			return nil
		}
		defer a.releaseHostedOperationClaim(ctx, id)
		name := text(record["name"])
		creds, credErr := a.decryptHostedCredential(ctx, record)
		if credErr != nil {
			a.hostedOperationFailure(ctx, id, record, credErr, false)
			return nil
		}
		provider, providerErr := hostedProviderFactory(text(record["provider"]))
		if providerErr != nil {
			a.hostedOperationFailure(ctx, id, record, providerErr, false)
			return nil
		}
		var opErr error
		switch text(op["type"]) {
		case "create":
			opErr = a.executeHostedCreate(ctx, id, record, provider, creds, false)
		case "import":
			opErr = a.executeHostedCreate(ctx, id, record, provider, creds, true)
		case "update":
			opErr = a.executeHostedUpdate(ctx, id, record, provider, creds)
		case "delete":
			opErr = a.executeHostedDelete(ctx, id, record, provider, creds)
		default:
			opErr = fmt.Errorf("不支持的托管集群操作: %s", text(op["type"]))
		}
		if opErr != nil {
			rollback := text(op["type"]) == "update"
			a.hostedOperationFailure(ctx, id, record, opErr, rollback)
		}
		_ = name
		return nil
	}
	providerName := text(record["provider"])
	interval := hostedRefreshInterval(ctx, a, providerName)
	if interval <= 0 {
		return nil
	}
	lastRefresh := text(record["lastRefreshAt"])
	if lastRefresh != "" {
		if parsed, parseErr := time.Parse(time.RFC3339, lastRefresh); parseErr == nil && time.Since(parsed) < interval {
			return nil
		}
	}
	if text(record["status"]) == "Active" || text(record["status"]) == "Updating" {
		_, _ = a.refreshHostedClusterState(ctx, id, false)
	}
	return nil
}

func (a *provisioningApp) claimHostedOperation(ctx context.Context, id uint64) (bool, error) {
	now := time.Now().UTC()
	stale := now.Add(-2 * time.Minute).Format(time.RFC3339)
	res, err := a.db.ExecContext(ctx,
		"UPDATE `provisioning_clusters` SET data = JSON_SET(data, '$.operation.claimedBy', ?, '$.operation.claimedAt', ?) "+
			"WHERE id = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.operation.status')) IN ('Pending', 'InProgress') "+
			"AND (JSON_UNQUOTE(JSON_EXTRACT(data, '$.operation.claimedBy')) IS NULL OR JSON_UNQUOTE(JSON_EXTRACT(data, '$.operation.claimedBy')) = '' OR JSON_UNQUOTE(JSON_EXTRACT(data, '$.operation.claimedAt')) < ?)",
		hostedOperationWorkerID(), now.Format(time.RFC3339), id, stale)
	if err != nil {
		return false, err
	}
	affected, _ := res.RowsAffected()
	return affected > 0, nil
}

func (a *provisioningApp) releaseHostedOperationClaim(ctx context.Context, id uint64) {
	_, _ = a.db.ExecContext(ctx,
		"UPDATE `provisioning_clusters` SET data = JSON_SET(data, '$.operation.claimedBy', '', '$.operation.claimedAt', '') WHERE id = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.operation.claimedBy')) = ?",
		id, hostedOperationWorkerID())
}

var hostedOperationWorkerIDValue = fmt.Sprintf("provisioning-%d-%d", os.Getpid(), time.Now().UnixNano())

func hostedOperationWorkerID() string {
	return hostedOperationWorkerIDValue
}

func (a *provisioningApp) claimHostedRefresh(ctx context.Context, id uint64) (bool, error) {
	now := time.Now().UTC()
	stale := now.Add(-2 * time.Minute).Format(time.RFC3339)
	res, err := a.db.ExecContext(ctx,
		"UPDATE `provisioning_clusters` SET data = JSON_SET(data, '$.refreshing', true, '$.refreshStartedAt', ?) "+
			"WHERE id = ? AND (JSON_UNQUOTE(JSON_EXTRACT(data, '$.refreshing')) IS NULL OR JSON_UNQUOTE(JSON_EXTRACT(data, '$.refreshing')) IN ('false', '0', '') OR JSON_UNQUOTE(JSON_EXTRACT(data, '$.refreshStartedAt')) < ?)",
		now.Format(time.RFC3339), id, stale)
	if err != nil {
		return false, err
	}
	affected, _ := res.RowsAffected()
	return affected > 0, nil
}

func (a *provisioningApp) releaseHostedRefresh(ctx context.Context, id uint64, updates map[string]any) (map[string]any, error) {
	clusterWriteMu.Lock()
	defer clusterWriteMu.Unlock()
	record, err := a.loadByID(ctx, "provisioning_clusters", id)
	if err != nil {
		return nil, err
	}
	for key, value := range updates {
		record[key] = value
	}
	record["refreshing"] = false
	record["refreshStartedAt"] = ""
	record["updatedAt"] = nowRFC()
	if err := a.update(ctx, "provisioning_clusters", id, text(record["name"]), record); err != nil {
		return nil, err
	}
	return record, nil
}

func (a *provisioningApp) refreshHostedClusterState(ctx context.Context, id uint64, explicit bool) (map[string]any, error) {
	record, err := a.loadByID(ctx, "provisioning_clusters", id)
	if err != nil {
		return nil, err
	}
	if !isHostedCluster(record) {
		return nil, errBadRequest("仅托管集群支持 refresh")
	}
	name := text(record["name"])
	op := mapMap(record, "operation")
	if len(op) > 0 && (text(op["status"]) == "Pending" || text(op["status"]) == "InProgress") {
		return nil, errConflict("集群 %s 有未完成的云操作，请稍后再刷新", name)
	}
	claimed, err := a.claimHostedRefresh(ctx, id)
	if err != nil {
		return nil, err
	}
	if !claimed {
		return nil, errConflict("集群 %s 正在同步上游，请稍后再试", name)
	}
	creds, err := a.decryptHostedCredential(ctx, record)
	if err != nil {
		_, _ = a.releaseHostedRefresh(ctx, id, map[string]any{"lastRefreshError": err.Error()})
		return nil, errServiceUnavailable("刷新托管集群失败: %v", err)
	}
	provider, err := hostedProviderFactory(text(record["provider"]))
	if err != nil {
		_, _ = a.releaseHostedRefresh(ctx, id, map[string]any{"lastRefreshError": err.Error()})
		return nil, errServiceUnavailable("刷新托管集群失败: %v", err)
	}
	cfg := mapMap(record, "config")
	state, err := provider.Get(ctx, creds, cfg, name)
	if err != nil {
		_, _ = a.releaseHostedRefresh(ctx, id, map[string]any{"lastRefreshError": err.Error()})
		a.logCluster(ctx, name, "warning", "刷新托管集群失败: "+err.Error(), mapInt(record, "generation", 1))
		if explicit {
			return nil, errServiceUnavailable("刷新托管集群失败: %v", err)
		}
		return nil, nil
	}
	now := nowRFC()
	updates := map[string]any{
		"currentVersion": state.Version, "endpoint": state.Endpoint, "apiServer": state.Endpoint,
		"nodePoolStatus": toAnySlice(state.NodePools), "nodeCount": state.NodeCount,
		"lastRefreshAt": now, "lastRefreshError": "",
	}
	if state.Version != "" {
		updates["kubernetesVersion"] = state.Version
		setHostedConfigVersion(text(record["provider"]), cfg, state.Version)
		updates["config"] = cfg
	}
	conditions := clusterConditions(record)
	conditions = setCondition(conditions, "Created", "True", "CloudClusterExists", "云集群存在")
	conditions = setCondition(conditions, "Updated", "True", "Synced", "上游状态已同步")
	conditions = setCondition(conditions, "Waiting", "False", "Ready", "云 API 已完成")
	conditions = setCondition(conditions, "BackendUpdateSynced", "True", "Synced", "云端状态已同步")
	conditions = setCondition(conditions, "FrontendUpdateSynced", "True", "Synced", "平台集群记录已同步")
	status := text(record["status"])
	if status != "Deleting" && status != "Failed" {
		if hostedCloudReady(state) {
			status = "Active"
			conditions = setCondition(conditions, "Ready", "True", "ClusterReady", "托管集群已就绪")
		} else {
			status = "Provisioning"
			conditions = setCondition(conditions, "Ready", "False", "Provisioning", "云端集群尚未就绪")
		}
	}
	updates["status"] = status
	updates["conditions"] = conditions
	updates["observedGeneration"] = mapInt(record, "generation", 1)
	kubeconfigEnc := ""
	if provider.RenewsKubeconfig() || !mapBool(record, "kubeconfigStored", false) {
		kubeconfig, kubeErr := provider.Kubeconfig(ctx, creds, cfg, name)
		if kubeErr != nil {
			_, _ = a.releaseHostedRefresh(ctx, id, map[string]any{"lastRefreshError": kubeErr.Error()})
			a.logCluster(ctx, name, "warning", "续期托管集群 kubeconfig 失败: "+kubeErr.Error(), mapInt(record, "generation", 1))
			if explicit {
				return nil, errServiceUnavailable("续期 kubeconfig 失败: %v", kubeErr)
			}
			return nil, nil
		}
		encrypted, encErr := k8s.EncryptSecret(kubeconfig)
		if encErr != nil {
			_, _ = a.releaseHostedRefresh(ctx, id, map[string]any{"lastRefreshError": encErr.Error()})
			return nil, errServiceUnavailable("加密 kubeconfig 失败: %v", encErr)
		}
		kubeconfigEnc = encrypted
		updates["kubeconfigStored"] = true
		updates["kubeconfigUpdatedAt"] = now
	}
	preview := copyMap(record)
	for key, value := range updates {
		preview[key] = value
	}
	if err := a.syncHostedPlatformRecord(ctx, preview, kubeconfigEnc); err != nil {
		a.logCluster(ctx, name, "warning", "回写平台集群记录失败: "+err.Error(), mapInt(record, "generation", 1))
	}
	updated, err := a.releaseHostedRefresh(ctx, id, updates)
	if err != nil {
		return nil, err
	}
	a.logCluster(ctx, name, "info", "已同步托管集群上游状态", mapInt(record, "generation", 1))
	return clusterView(updated), nil
}

func (a *provisioningApp) refreshHostedCluster(ctx context.Context, c *app.RequestContext) {
	id, record, err := a.findProvisionedCluster(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	if !isHostedCluster(record) {
		writeError(c, errBadRequest("仅托管集群支持 refresh"))
		return
	}
	if !clusterAllowedForRequest(c, text(record["name"])) {
		writeError(c, errForbidden("当前账号无权访问集群 %s", text(record["name"])))
		return
	}
	if err := requireClusterOwner(ctx, a, c, record); err != nil {
		writeError(c, err)
		return
	}
	view, err := a.refreshHostedClusterState(ctx, id, true)
	if err != nil {
		writeError(c, err)
		return
	}
	a.writeAudit(ctx, c, "刷新托管集群", "provisioning/clusters", text(record["name"]), text(record["provider"]))
	response.OK(c, view)
}

func (a *provisioningApp) applyHostedUpdate(ctx context.Context, c *app.RequestContext, id uint64, record map[string]any, body map[string]any) error {
	name := text(record["name"])
	op := mapMap(record, "operation")
	if text(record["status"]) == "Deleting" || text(op["type"]) == "delete" {
		return errConflict("集群 %s 正在删除，不能更新", name)
	}
	if len(op) > 0 && (text(op["status"]) == "Pending" || text(op["status"]) == "InProgress") {
		return errConflict("集群 %s 有未完成的云操作，请稍后再更新", name)
	}
	provider := text(record["provider"])
	cfg := copyMap(mapMap(record, "config"))
	if rawCfg, ok := body[provider+"Config"].(map[string]any); ok {
		for key, value := range rawCfg {
			cfg[key] = value
		}
	}
	if rawPools, ok := body["nodePools"]; ok {
		existing := map[string]map[string]any{}
		switch provider {
		case "aks", "gke":
			for _, item := range asList(cfg["nodePools"]) {
				pool := copyMap(asMap(item))
				existing[text(pool["name"])] = pool
			}
		case "eks":
			for _, item := range asList(cfg["nodeGroups"]) {
				pool := copyMap(asMap(item))
				existing[text(pool["name"])] = pool
			}
		}
		merged := make([]any, 0)
		for _, item := range asList(rawPools) {
			entry := copyMap(asMap(item))
			poolName := text(entry["name"])
			raw := copyMap(existing[poolName])
			raw["name"] = poolName
			count := mapInt(entry, "count", mapInt(entry, "desiredSize", mapInt(entry, "initialNodeCount", mapInt(raw, "count", mapInt(raw, "desiredSize", mapInt(raw, "initialNodeCount", 1))))))
			minCount := mapInt(entry, "min", mapInt(entry, "minCount", mapInt(entry, "minSize", mapInt(raw, "minCount", mapInt(raw, "minSize", count)))))
			maxCount := mapInt(entry, "max", mapInt(entry, "maxCount", mapInt(entry, "maxSize", mapInt(raw, "maxCount", mapInt(raw, "maxSize", count)))))
			switch provider {
			case "aks":
				raw["count"] = count
				raw["minCount"] = minCount
				raw["maxCount"] = maxCount
				if _, has := entry["autoScaling"]; has {
					raw["enableAutoScaling"] = mapBool(entry, "autoScaling", false)
				} else if _, has := entry["enableAutoScaling"]; has {
					raw["enableAutoScaling"] = mapBool(entry, "enableAutoScaling", false)
				} else {
					raw["enableAutoScaling"] = mapBool(raw, "enableAutoScaling", false)
				}
			case "eks":
				raw["desiredSize"] = count
				raw["minSize"] = minCount
				raw["maxSize"] = maxCount
			case "gke":
				raw["initialNodeCount"] = count
				auto := mapMap(raw, "autoscaling")
				enabled := mapBool(raw, "autoScaling", mapBool(auto, "enabled", false))
				if _, has := entry["autoScaling"]; has {
					enabled = mapBool(entry, "autoScaling", false)
				}
				raw["autoscaling"] = map[string]any{"enabled": enabled, "minNodeCount": minCount, "maxNodeCount": maxCount}
			}
			merged = append(merged, raw)
		}
		if provider == "eks" {
			cfg["nodeGroups"] = merged
		} else {
			cfg["nodePools"] = merged
		}
	}
	mergedBody := map[string]any{
		"name": name, "description": mapString(body, "description", text(record["description"])),
		"labels": body["labels"], "annotations": body["annotations"],
		"cloudCredentialName": record["cloudCredentialName"], "fleetWorkspaceName": record["fleetWorkspaceName"],
		"kubernetesVersion": mapString(body, "kubernetesVersion", text(record["kubernetesVersion"])),
		provider + "Config": cfg, "import": mapBool(record, "imported", false),
	}
	if _, ok := mergedBody["labels"]; !ok || mergedBody["labels"] == nil {
		mergedBody["labels"] = record["labels"]
	}
	if _, ok := mergedBody["annotations"]; !ok || mergedBody["annotations"] == nil {
		mergedBody["annotations"] = record["annotations"]
	}
	norm, err := a.normalizeHostedConfig(ctx, c, mergedBody, false)
	if err != nil {
		return err
	}
	changed := text(record["kubernetesVersion"]) != norm.Version ||
		string(mustJSON(record["config"])) != string(mustJSON(norm.Config)) ||
		string(mustJSON(record["nodePools"])) != string(mustJSON(toAnySlice(norm.NodePools))) ||
		string(mustJSON(record["labels"])) != string(mustJSON(norm.Labels)) ||
		string(mustJSON(record["annotations"])) != string(mustJSON(norm.Annotations)) ||
		text(record["description"]) != norm.Description
	if !changed {
		return nil
	}
	gen := mapInt(record, "generation", 1) + 1
	record["description"] = norm.Description
	record["labels"] = norm.Labels
	record["annotations"] = norm.Annotations
	record["config"] = norm.Config
	record["nodePools"] = toAnySlice(norm.NodePools)
	record["kubernetesVersion"] = norm.Version
	record["generation"] = gen
	record["status"] = "Updating"
	record["backendUpdateSynced"] = false
	record["frontendUpdateSynced"] = false
	record["lastUpdateError"] = ""
	record["operation"] = map[string]any{
		"type": "update", "status": "Pending", "attempts": 0, "maxAttempts": 3,
		"generation": gen, "message": "", "startedAt": "", "completedAt": "", "nextRetryAt": "",
	}
	conditions := clusterConditions(record)
	conditions = setCondition(conditions, "Updated", "False", "UpdatePending", "等待控制器下发云端更新")
	conditions = setCondition(conditions, "Ready", "False", "Updating", "托管集群正在更新")
	conditions = setCondition(conditions, "BackendUpdateSynced", "False", "UpdatePending", "等待云端更新同步")
	conditions = setCondition(conditions, "FrontendUpdateSynced", "False", "UpdatePending", "等待平台记录同步")
	record["conditions"] = conditions
	record["updatedAt"] = nowRFC()
	if err := a.saveCluster(ctx, id, name, record); err != nil {
		return err
	}
	_ = a.syncHostedPlatformRecord(ctx, record, "")
	a.logCluster(ctx, name, "info", fmt.Sprintf("请求更新托管集群（generation=%d）", gen), gen)
	a.writeAudit(ctx, c, "更新托管集群", "provisioning/clusters", name, text(record["provider"]))
	go a.reconcileHostedCluster(context.Background(), id)
	return nil
}

func mustJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func (a *provisioningApp) deleteHostedCluster(ctx context.Context, c *app.RequestContext, id uint64, record map[string]any, body map[string]any) (map[string]any, error) {
	name := text(record["name"])
	op := mapMap(record, "operation")
	if text(op["type"]) == "delete" && (text(op["status"]) == "Pending" || text(op["status"]) == "InProgress") {
		return nil, errConflict("集群 %s 正在删除中", name)
	}
	deleteFromCloud := mapBool(body, "deleteFromCloud", true)
	if !deleteFromCloud {
		if err := a.deleteClusterRecord(ctx, name); err != nil {
			return nil, errServiceUnavailable("移出平台集群记录失败: %v", err)
		}
		if err := a.deleteRow(ctx, "provisioning_clusters", id); err != nil {
			return nil, err
		}
		a.writeAudit(ctx, c, "移出托管集群（保留云端）", "provisioning/clusters", name, text(record["provider"]))
		return map[string]any{"deleted": true, "cluster": name, "deleteFromCloud": false}, nil
	}
	gen := mapInt(record, "generation", 1) + 1
	record["generation"] = gen
	record["status"] = "Deleting"
	record["deleteError"] = ""
	record["operation"] = map[string]any{
		"type": "delete", "status": "Pending", "attempts": 0, "maxAttempts": 3,
		"generation": gen, "deleteFromCloud": true, "message": "",
		"startedAt": "", "completedAt": "", "nextRetryAt": "",
	}
	record["conditions"] = setCondition(clusterConditions(record), "Ready", "False", "Deleting", "正在删除托管集群")
	record["updatedAt"] = nowRFC()
	if err := a.saveCluster(ctx, id, name, record); err != nil {
		return nil, err
	}
	_ = a.syncHostedPlatformRecord(ctx, record, "")
	a.logCluster(ctx, name, "info", fmt.Sprintf("请求删除托管集群（generation=%d，删除云端集群）", gen), gen)
	a.writeAudit(ctx, c, "删除托管集群", "provisioning/clusters", name, text(record["provider"]))
	go a.reconcileHostedCluster(context.Background(), id)
	return map[string]any{"deleting": true, "cluster": clusterView(record), "deleteFromCloud": true}, nil
}
