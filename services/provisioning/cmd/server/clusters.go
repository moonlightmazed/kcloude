package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

var snapshotNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

var dnsLabelPattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
var envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func setCondition(conditions []any, conditionType, status, reason, message string) []any {
	now := nowRFC()
	out := make([]any, 0, len(conditions)+1)
	found := false
	for _, item := range conditions {
		cond := asMap(item)
		if text(cond["type"]) == conditionType {
			found = true
			if text(cond["status"]) != status {
				cond["lastTransitionTime"] = now
			}
			cond["status"] = status
			cond["reason"] = reason
			cond["message"] = message
			cond["lastUpdateTime"] = now
			out = append(out, cond)
			continue
		}
		out = append(out, cond)
	}
	if !found {
		out = append(out, map[string]any{
			"type": conditionType, "status": status, "reason": reason, "message": message,
			"lastUpdateTime": now, "lastTransitionTime": now,
		})
	}
	return out
}

func conditionStatus(conditions []any, conditionType string) string {
	for _, item := range conditions {
		cond := asMap(item)
		if text(cond["type"]) == conditionType {
			return text(cond["status"])
		}
	}
	return ""
}

func clusterConditions(cluster map[string]any) []any {
	return asList(cluster["conditions"])
}

func clusterView(record map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range record {
		if k == "joinTokenEnc" || k == "tokenEnc" || k == "registrationTokenEnc" || k == "kubeconfigEnc" {
			continue
		}
		out[k] = v
	}
	if isHostedCluster(record) {
		provider := text(record["provider"])
		spec := map[string]any{
			"name": text(record["name"]), "description": text(record["description"]),
			"labels": mapMap(record, "labels"), "annotations": mapMap(record, "annotations"),
			"provider": provider, "cloudCredentialName": text(record["cloudCredentialName"]),
			"fleetWorkspaceName": text(record["fleetWorkspaceName"]),
			"kubernetesVersion":  text(record["kubernetesVersion"]),
			"imported":           mapBool(record, "imported", false),
			"nodePools":          asList(record["nodePools"]),
		}
		spec[provider+"Config"] = mapMap(record, "config")
		out["spec"] = spec
		status := map[string]any{
			"phase": text(record["status"]), "status": text(record["status"]),
			"conditions": clusterConditions(record), "observedGeneration": mapInt(record, "observedGeneration", 0),
			"generation":        mapInt(record, "generation", 1),
			"kubernetesVersion": text(record["kubernetesVersion"]), "currentVersion": text(record["currentVersion"]),
			"endpoint": text(record["endpoint"]), "apiServer": text(record["apiServer"]),
			"nodePools": asList(record["nodePoolStatus"]), "nodeCount": mapInt(record, "nodeCount", 0),
			"operation": mapMap(record, "operation"), "imported": mapBool(record, "imported", false),
			"lastRefreshAt": text(record["lastRefreshAt"]), "lastRefreshError": text(record["lastRefreshError"]),
			"backendUpdateSynced":  mapBool(record, "backendUpdateSynced", false),
			"frontendUpdateSynced": mapBool(record, "frontendUpdateSynced", false),
			"acceptance":           "unverified",
		}
		if deleteErr := text(record["deleteError"]); deleteErr != "" {
			status["deleteError"] = deleteErr
		}
		if lastUpdateErr := text(record["lastUpdateError"]); lastUpdateErr != "" {
			status["lastUpdateError"] = lastUpdateErr
		}
		out["status"] = status
		out["acceptance"] = "unverified"
		return out
	}
	spec := map[string]any{}
	for _, key := range []string{
		"name", "description", "labels", "annotations", "kubernetesVersion", "cloudCredentialName",
		"fleetWorkspaceName", "defaultPodSecurityAdmissionConfigurationTemplateName",
		"enableNetworkPolicy", "agentEnvVars", "agentDeploymentCustomization", "paused", "rkeConfig",
	} {
		if v, ok := record[key]; ok {
			spec[key] = v
		}
	}
	out["spec"] = spec
	status := map[string]any{
		"phase": text(record["status"]), "status": text(record["status"]),
		"conditions": clusterConditions(record), "nodes": mapInt(record, "nodes", 0),
		"readyNodes":         mapInt(record, "readyNodes", 0),
		"observedGeneration": mapInt(record, "observedGeneration", 0),
		"kubernetesVersion":  text(record["kubernetesVersion"]),
	}
	if upgrade, ok := record["upgrade"]; ok {
		status["upgrade"] = upgrade
	}
	out["status"] = status
	return out
}

func validateAbsoluteDir(field, value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	if !strings.HasPrefix(value, "/") || value == "/" || strings.Contains(value, "..") || strings.ContainsAny(value, "\x00\r\n") {
		return fmt.Errorf("%s 必须是非根目录的绝对路径", field)
	}
	return nil
}

func validateDataDirectories(rke map[string]any) error {
	if dirs := mapMap(rke, "dataDirectories"); len(dirs) > 0 {
		for key, value := range dirs {
			if err := validateAbsoluteDir("dataDirectories."+key, text(value)); err != nil {
				return err
			}
		}
	}
	if err := validateAbsoluteDir("systemAgentDataDirectory", text(rke["systemAgentDataDirectory"])); err != nil {
		return err
	}
	global := mapMap(rke, "machineGlobalConfig")
	for _, key := range []string{"data-dir", "kubelet-arg-data-dir", "system-agent-data-directory", "data-directory"} {
		if value := text(global[key]); value != "" {
			if err := validateAbsoluteDir("machineGlobalConfig."+key, value); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateEnvVars(raw any) error {
	list := asList(raw)
	seen := map[string]bool{}
	for _, item := range list {
		env := asMap(item)
		name := strings.TrimSpace(text(env["name"]))
		if !envNamePattern.MatchString(name) {
			return fmt.Errorf("agentEnvVars 名称不合法: %q", name)
		}
		if seen[name] {
			return fmt.Errorf("agentEnvVars 名称重复: %s", name)
		}
		seen[name] = true
		if _, ok := env["value"]; !ok {
			if _, hasRef := env["valueFrom"]; !hasRef {
				return fmt.Errorf("agentEnvVars %s 缺少 value 或 valueFrom", name)
			}
		}
	}
	return nil
}

func validatePDBValue(value any) error {
	switch typed := value.(type) {
	case float64:
		if typed < 0 || typed != float64(int(typed)) {
			return errors.New("podDisruptionBudget 数值必须是非负整数")
		}
	case int:
		if typed < 0 {
			return errors.New("podDisruptionBudget 数值必须是非负整数")
		}
	case string:
		v := strings.TrimSpace(typed)
		if strings.HasSuffix(v, "%") {
			number := strings.TrimSuffix(v, "%")
			if !isDigits(number) {
				return errors.New("podDisruptionBudget 百分比格式无效")
			}
			n := asInt(number, 0)
			if n < 1 || n > 100 {
				return errors.New("podDisruptionBudget 百分比必须在 1-100 之间")
			}
			return nil
		}
		if !isDigits(v) {
			return errors.New("podDisruptionBudget 必须是整数或百分比")
		}
	default:
		return errors.New("podDisruptionBudget 值类型无效")
	}
	return nil
}

func validateAgentCustomization(body map[string]any) error {
	customization := mapMap(body, "agentDeploymentCustomization")
	if len(customization) == 0 {
		return nil
	}
	if priority := strings.TrimSpace(text(customization["priorityClassName"])); priority != "" {
		if !dnsLabelPattern.MatchString(priority) {
			return fmt.Errorf("priorityClassName 必须是合法的 DNS 名称")
		}
	}
	if pdb, ok := customization["podDisruptionBudget"]; ok && pdb != nil {
		switch typed := pdb.(type) {
		case string:
			if strings.TrimSpace(typed) != "" && len(typed) > 1024 {
				return fmt.Errorf("podDisruptionBudget 过长")
			}
		case map[string]any:
			if len(typed) == 0 {
				return fmt.Errorf("podDisruptionBudget 不能为空")
			}
			for _, key := range []string{"minAvailable", "maxUnavailable"} {
				if value, exists := typed[key]; exists && value != nil {
					if err := validatePDBValue(value); err != nil {
						return err
					}
				}
			}
			for key := range typed {
				if key != "minAvailable" && key != "maxUnavailable" {
					return fmt.Errorf("podDisruptionBudget 不支持字段 %s", key)
				}
			}
		default:
			return fmt.Errorf("podDisruptionBudget 类型无效")
		}
	}
	if raw := mapMap(body, "rkeConfig"); raw != nil {
		if err := validateAbsoluteDir("systemAgentDataDirectory", text(raw["systemAgentDataDirectory"])); err != nil {
			return err
		}
	}
	return nil
}

func validateUpgradeStrategy(raw any) map[string]any {
	strategy := map[string]any{}
	if m, ok := raw.(map[string]any); ok {
		for k, v := range m {
			strategy[k] = v
		}
	}
	if _, ok := strategy["controlPlaneConcurrency"]; !ok {
		strategy["controlPlaneConcurrency"] = "10%"
	}
	if _, ok := strategy["workerConcurrency"]; !ok {
		strategy["workerConcurrency"] = "10%"
	}
	if _, ok := strategy["controlPlaneDrainOptions"]; !ok {
		strategy["controlPlaneDrainOptions"] = map[string]any{"enabled": true, "timeout": "5m"}
	}
	if _, ok := strategy["workerDrainOptions"]; !ok {
		strategy["workerDrainOptions"] = map[string]any{"enabled": true, "timeout": "5m"}
	}
	return strategy
}

func (a *provisioningApp) validatePSATemplate(ctx context.Context, name string) error {
	if strings.TrimSpace(name) == "" {
		return nil
	}
	var out map[string]any
	if err := callServiceInternal(ctx, "SVC_CLUSTER", "http://127.0.0.1:9001", http.MethodGet, "/internal/psa-templates/"+url.PathEscape(name), nil, &out); err != nil {
		return errUnprocessable("PSA 模板 %s 不存在", name)
	}
	return nil
}

func (a *provisioningApp) normalizeClusterSpec(ctx context.Context, c *app.RequestContext, body map[string]any) (map[string]any, error) {
	name := strings.TrimSpace(text(body["name"]))
	if !dnsLabelPattern.MatchString(name) {
		return nil, errUnprocessable("集群名称必须为 1-63 位小写字母、数字或连字符")
	}
	rke := mapMap(body, "rkeConfig")
	if len(rke) == 0 {
		rke = map[string]any{}
	}
	version := strings.TrimSpace(text(body["kubernetesVersion"]))
	if version == "" {
		version = strings.TrimSpace(text(mapMap(rke, "kubernetesVersion")))
	}
	if version == "" {
		distro := "k3s"
		if configured := a.setting(ctx, "rke2-default-version", ""); configured != "" {
			version = configured
			distro = "rke2"
		} else {
			version = recommendedVersion(builtinKDMVersions(distro))
		}
		_ = distro
	}
	distro := distroForVersion(version)
	if !a.feature(ctx, "provisioningv2", true) {
		return nil, errPrecondition("Feature provisioningv2 未启用，无法创建供给集群")
	}
	if distro == "rke2" && !a.feature(ctx, "rke2", true) {
		return nil, errPrecondition("Feature rke2 未启用，无法创建 RKE2 集群")
	}
	kdm := a.kdmVersionsPayload(ctx, distro, false)
	versions := asList(kdm["versions"])
	versionValid := false
	for _, item := range versions {
		if text(asMap(item)["version"]) == version {
			versionValid = true
			break
		}
	}
	if !versionValid {
		return nil, errUnprocessable("kubernetesVersion %s 不在 %s KDM 版本列表中", version, distro)
	}
	if err := validateDataDirectories(rke); err != nil {
		return nil, errUnprocessable("%s", err.Error())
	}
	if err := validateAgentCustomization(body); err != nil {
		return nil, errUnprocessable("%s", err.Error())
	}
	if err := validateEnvVars(body["agentEnvVars"]); err != nil {
		return nil, errUnprocessable("%s", err.Error())
	}
	psaName := text(body["defaultPodSecurityAdmissionConfigurationTemplateName"])
	if err := a.validatePSATemplate(ctx, psaName); err != nil {
		return nil, err
	}
	cloudCredential := strings.TrimSpace(text(body["cloudCredentialName"]))
	if cloudCredential != "" {
		_, cred, err := a.credentialRecordByRef(ctx, cloudCredential)
		if err != nil {
			return nil, errUnprocessable("云凭据 %s 不存在或不可访问", cloudCredential)
		}
		if err := requireAdminOrCreator(c, cred); err != nil {
			return nil, errUnprocessable("无权访问云凭据 %s", cloudCredential)
		}
	}
	pools := make([]any, 0)
	seenPools := map[string]bool{}
	for _, item := range mapList(rke, "machinePools") {
		pool := asMap(item)
		poolName := strings.TrimSpace(text(pool["name"]))
		if !dnsLabelPattern.MatchString(poolName) {
			return nil, errUnprocessable("机器池名称必须为合法 DNS 名称: %q", poolName)
		}
		if seenPools[poolName] {
			return nil, errUnprocessable("机器池名称重复: %s", poolName)
		}
		seenPools[poolName] = true
		quantity := mapInt(pool, "quantity", 0)
		if quantity < 1 || quantity > 1000 {
			return nil, errUnprocessable("机器池 %s 的 quantity 必须在 1-1000 之间", poolName)
		}
		provider := strings.ToLower(strings.TrimSpace(text(pool["provider"])))
		configName := strings.TrimSpace(text(pool["machineConfigName"]))
		if configName == "" {
			configName = strings.TrimSpace(text(pool["machineConfig"]))
		}
		if provider == "" && configName != "" {
			if _, cfg, err := a.findMachineConfigByAnyProvider(ctx, configName); err == nil {
				provider = text(cfg["provider"])
			}
		}
		if provider == "" {
			return nil, errUnprocessable("机器池 %s 缺少 provider", poolName)
		}
		if configName != "" {
			if _, cfg, err := a.findMachineConfig(ctx, provider, configName); err != nil {
				return nil, errUnprocessable("机器池 %s 引用的机器配置 %s/%s 不存在", poolName, provider, configName)
			} else if err := requireAdminOrCreator(c, cfg); err != nil {
				return nil, errUnprocessable("无权访问机器配置 %s/%s", provider, configName)
			}
		}
		poolCredential := strings.TrimSpace(text(pool["cloudCredentialName"]))
		if poolCredential == "" {
			poolCredential = cloudCredential
		}
		if poolCredential != "" {
			_, cred, err := a.credentialRecordByRef(ctx, poolCredential)
			if err != nil {
				return nil, errUnprocessable("机器池 %s 的云凭据 %s 不存在", poolName, poolCredential)
			}
			if err := requireAdminOrCreator(c, cred); err != nil {
				return nil, errUnprocessable("无权访问机器池 %s 的云凭据 %s", poolName, poolCredential)
			}
			pool["cloudCredentialName"] = poolCredential
		}
		pool["name"] = poolName
		pool["provider"] = provider
		pool["quantity"] = quantity
		if configName != "" {
			pool["machineConfigName"] = configName
		}
		pools = append(pools, pool)
	}
	rke["machinePools"] = pools
	rke["upgradeStrategy"] = validateUpgradeStrategy(rke["upgradeStrategy"])
	if _, ok := rke["machineGlobalConfig"]; !ok || rke["machineGlobalConfig"] == nil {
		rke["machineGlobalConfig"] = map[string]any{}
	}
	if _, ok := rke["machineSelectorConfig"]; !ok || rke["machineSelectorConfig"] == nil {
		rke["machineSelectorConfig"] = []any{}
	}
	if etcd := mapMap(rke, "etcd"); len(etcd) > 0 {
		if retention := mapInt(etcd, "snapshotRetention", 0); retention < 0 {
			return nil, errUnprocessable("etcd.snapshotRetention 不能为负数")
		}
	}
	labels := mapStringMap(body["labels"])
	annotations := mapStringMap(body["annotations"])
	fleetWorkspace := strings.TrimSpace(text(body["fleetWorkspaceName"]))
	if fleetWorkspace == "" {
		fleetWorkspace = a.setting(ctx, "fleet-default-workspace-name", "fleet-default")
	}
	if !dnsLabelPattern.MatchString(fleetWorkspace) {
		return nil, errUnprocessable("fleetWorkspaceName 必须是合法 DNS 名称")
	}
	normalized := map[string]any{
		"name": name, "description": text(body["description"]), "labels": labels, "annotations": annotations,
		"kubernetesVersion": version, "distro": distro, "cloudCredentialName": cloudCredential,
		"fleetWorkspaceName": fleetWorkspace,
		"defaultPodSecurityAdmissionConfigurationTemplateName": psaName,
		"enableNetworkPolicy":          mapBool(body, "enableNetworkPolicy", true),
		"agentEnvVars":                 mapListOrEmpty(body["agentEnvVars"]),
		"agentDeploymentCustomization": mapMap(body, "agentDeploymentCustomization"),
		"paused":                       mapBool(body, "paused", false), "rkeConfig": rke,
		"upgradeStrategy": rke["upgradeStrategy"],
	}
	return normalized, nil
}

func mapStringMap(raw any) map[string]any {
	out := map[string]any{}
	for k, v := range asMap(raw) {
		out[k] = text(v)
	}
	return out
}

func mapListOrEmpty(raw any) []any {
	list := asList(raw)
	if list == nil {
		return []any{}
	}
	return list
}

func (a *provisioningApp) findMachineConfigByAnyProvider(ctx context.Context, name string) (uint64, map[string]any, error) {
	rows, err := a.listRows(ctx, "provisioning_machine_configs", "name = ?", name)
	if err != nil {
		return 0, nil, err
	}
	if len(rows) == 0 {
		return 0, nil, errNotFound("机器配置不存在")
	}
	return asUint64(rows[0]["_id"]), rows[0], nil
}

func (a *provisioningApp) clusterSpecChanged(current, next map[string]any) bool {
	currentSpec := clusterView(current)["spec"]
	nextSpec := clusterView(next)["spec"]
	curRaw, _ := json.Marshal(currentSpec)
	nextRaw, _ := json.Marshal(nextSpec)
	return string(curRaw) != string(nextRaw)
}

func (a *provisioningApp) createClusterInternal(ctx context.Context, c *app.RequestContext, body map[string]any, fromTemplate bool, members []any) (map[string]any, error) {
	if !fromTemplate && !requestIsAdmin(c) {
		if mapBool(map[string]any{"value": a.setting(ctx, "cluster-template-enforcement", "false")}, "value", false) {
			return nil, errUnprocessable("平台已开启强制集群模板，请通过集群模板创建集群")
		}
	}
	spec, err := a.normalizeClusterSpec(ctx, c, body)
	if err != nil {
		return nil, err
	}
	name := text(spec["name"])
	if _, _, err := a.loadByName(ctx, "provisioning_clusters", name); err == nil {
		return nil, errConflict("供给集群 %s 已存在", name)
	}
	clusterID, err := newClusterID()
	if err != nil {
		return nil, err
	}
	joinToken, err := generateSecret("K10")
	if err != nil {
		return nil, err
	}
	joinTokenEnc, err := encryptValue(joinToken)
	if err != nil {
		return nil, err
	}
	actor := requestActor(c)
	if actor == "" {
		actor = "system"
	}
	now := nowRFC()
	conditions := []any{}
	conditions = setCondition(conditions, "Provisioned", "False", "Provisioning", "等待节点加入")
	conditions = setCondition(conditions, "Updated", "True", "Reconciled", "配置已写入")
	conditions = setCondition(conditions, "Ready", "False", "Provisioning", "集群正在供给")
	conditions = setCondition(conditions, "Waiting", "True", "WaitingForNodes", "等待节点注册")
	record := map[string]any{}
	for k, v := range spec {
		record[k] = v
	}
	record["clusterId"] = clusterID
	record["creator"] = actor
	record["owners"] = []any{actor}
	record["joinTokenEnc"] = joinTokenEnc
	record["status"] = "Provisioning"
	record["generation"] = 1
	record["observedGeneration"] = 0
	record["nodes"] = 0
	record["readyNodes"] = 0
	restoreSnapshot := strings.TrimSpace(text(body["snapshotName"]))
	if restoreSnapshot == "" {
		restoreSnapshot = strings.TrimSpace(text(body["restoreSnapshot"]))
	}
	if restoreSnapshot == "" {
		restoreSnapshot = strings.TrimSpace(text(mapMap(mapMap(body, "rkeConfig"), "etcd")["snapshotRestore"]))
	}
	if restoreSnapshot == "" {
		restoreSnapshot = strings.TrimSpace(text(mapMap(body, "etcdSnapshotRestore")["snapshotName"]))
	}
	if restoreSnapshot != "" {
		if !snapshotNamePattern.MatchString(restoreSnapshot) {
			return nil, errUnprocessable("snapshotName 格式不合法")
		}
		record["restoreGeneration"] = 1
		record["etcdSnapshotRestore"] = map[string]any{
			"generation": 1, "snapshotName": restoreSnapshot, "restoreRKE2NodeConfig": true,
			"status": "Pending", "requestedAt": now, "requestedBy": actor, "fromClusterCreate": true,
		}
		conditions = setCondition(conditions, "ETCD", "False", "Restoring", "等待节点从快照恢复并加入集群")
		record["conditions"] = conditions
	}
	record["conditions"] = conditions
	record["createdAt"] = now
	record["updatedAt"] = now
	if templateName := text(body["_templateName"]); templateName != "" {
		record["templateName"] = templateName
		record["templateRevision"] = mapInt(body, "_templateRevision", 1)
	}
	id, err := a.insert(ctx, "provisioning_clusters", name, record)
	if err != nil {
		return nil, err
	}
	record["_id"] = id
	provider := "custom"
	rke := mapMap(record, "rkeConfig")
	if pools := mapList(rke, "machinePools"); len(pools) > 0 {
		if p := text(asMap(pools[0])["provider"]); p != "" {
			provider = p
		}
	}
	clusterPayload := map[string]any{
		"name": name, "clusterId": clusterID, "description": text(record["description"]),
		"labels": record["labels"], "annotations": record["annotations"],
		"provider": provider, "region": "", "env": "开发", "fleetWorkspaceName": text(record["fleetWorkspaceName"]),
		"kubernetesVersion": text(record["kubernetesVersion"]), "owner": actor,
		"status": "Provisioning", "syncStatus": "Pending", "importMode": "provisioned",
		"conditions": conditions, "nodes": 0, "readyNodes": 0,
		"enableNetworkPolicy":          mapBool(record, "enableNetworkPolicy", true),
		"agentEnvVars":                 mapListOrEmpty(record["agentEnvVars"]),
		"agentDeploymentCustomization": mapMap(record, "agentDeploymentCustomization"),
		"defaultPodSecurityAdmissionConfigurationTemplateName": text(record["defaultPodSecurityAdmissionConfigurationTemplateName"]),
	}
	if _, err := a.createClusterRecord(ctx, clusterPayload); err != nil {
		_ = a.deleteRow(ctx, "provisioning_clusters", id)
		return nil, fmt.Errorf("创建平台集群记录失败: %w", err)
	}
	if manifest, err := a.fetchAgentManifest(ctx, name); err == nil {
		if enc, encErr := encryptValue(manifest); encErr == nil {
			record["agentManifestEnc"] = enc
			_ = a.saveCluster(ctx, id, name, record)
		}
	} else {
		a.logCluster(ctx, name, "warning", "获取 Agent manifest 失败: "+err.Error(), 1)
	}
	if err := a.ensureClusterOwner(ctx, name, actor); err != nil {
		a.logCluster(ctx, name, "warning", "初始化 cluster-owner 绑定失败: "+err.Error(), 1)
	}
	if err := a.applyTemplateMembers(ctx, c, name, members, id, record); err != nil {
		a.logCluster(ctx, name, "warning", "创建模板成员绑定失败: "+err.Error(), 1)
	}
	a.logCluster(ctx, name, "info", fmt.Sprintf("集群已创建（%s %s）", text(record["distro"]), text(record["kubernetesVersion"])), 1)
	if len(mapList(rke, "machinePools")) > 0 {
		if err := a.reconcileMachinePools(ctx, id, record); err != nil {
			a.logCluster(ctx, name, "warning", "初始化机器池失败: "+err.Error(), 1)
		}
	}
	_ = a.reconcileCluster(ctx, id)
	// reload after reconcile
	if latest, err := a.loadByID(ctx, "provisioning_clusters", id); err == nil {
		record = latest
	}
	view := clusterView(record)
	if len(mapList(mapMap(record, "rkeConfig"), "machinePools")) == 0 {
		if registration, err := a.ensureRegistration(ctx, record); err == nil {
			view["registration"] = registration
		}
	}
	a.writeAudit(ctx, c, "创建供给集群", "provisioning/clusters", name, name)
	return view, nil
}

func (a *provisioningApp) applyTemplateMembers(ctx context.Context, c *app.RequestContext, clusterName string, members []any, clusterID uint64, cluster map[string]any) error {
	if len(members) == 0 {
		return nil
	}
	owners := asStringList(cluster["owners"])
	changed := false
	for _, item := range members {
		member := asMap(item)
		roleTemplate := text(member["roleTemplateName"])
		if roleTemplate == "" {
			switch text(member["permission"]) {
			case "owner":
				roleTemplate = "cluster-owner"
			case "member":
				roleTemplate = "cluster-member"
			default:
				roleTemplate = "read-only"
			}
		}
		userName := text(member["userName"])
		group := text(member["groupPrincipalName"])
		resourceType := strings.ToLower(text(member["resourceType"]))
		if resourceType == "project" {
			projectID := asUint64(member["projectId"])
			if projectID > 0 {
				payload := map[string]any{
					"projectId": projectID, "roleTemplateName": roleTemplate,
					"userName": userName, "groupPrincipalName": group, "status": "Active",
				}
				_ = callServiceInternal(ctx, "SVC_SECURITY", "http://127.0.0.1:9006", http.MethodPost, "/api/security/project-role-template-bindings", payload, nil)
			}
			continue
		}
		if err := a.ensureClusterMember(ctx, clusterName, roleTemplate, userName, group); err != nil {
			return err
		}
		if roleTemplate == "cluster-owner" && userName != "" {
			found := false
			for _, owner := range owners {
				if owner == userName {
					found = true
				}
			}
			if !found {
				owners = append(owners, userName)
				changed = true
			}
		}
	}
	if changed {
		cluster["owners"] = owners
		cluster["updatedAt"] = nowRFC()
		_ = a.saveCluster(ctx, clusterID, clusterName, cluster)
	}
	return nil
}

func (a *provisioningApp) listClusters(ctx context.Context, c *app.RequestContext) {
	rows, err := a.listRows(ctx, "provisioning_clusters", "")
	if err != nil {
		writeError(c, err)
		return
	}
	allowed, restricted := middleware.ClusterScopeFromRequest(c)
	statusFilter := strings.TrimSpace(string(c.Query("status")))
	versionFilter := strings.TrimSpace(string(c.Query("kubernetesVersion")))
	keyword := strings.ToLower(strings.TrimSpace(string(c.Query("keyword"))))
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		name := text(row["name"])
		if restricted && !allowed[name] {
			continue
		}
		if statusFilter != "" && text(row["status"]) != statusFilter {
			continue
		}
		if versionFilter != "" && text(row["kubernetesVersion"]) != versionFilter {
			continue
		}
		if keyword != "" && !strings.Contains(strings.ToLower(name), keyword) && !strings.Contains(strings.ToLower(text(row["description"])), keyword) {
			continue
		}
		items = append(items, clusterView(row))
	}
	sortClusterRows(items)
	response.List(c, items, int64(len(items)), 1, max(1, len(items)))
}

func sortClusterRows(rows []map[string]any) {
	for i := 1; i < len(rows); i++ {
		for j := i; j > 0 && text(rows[j]["name"]) < text(rows[j-1]["name"]); j-- {
			rows[j], rows[j-1] = rows[j-1], rows[j]
		}
	}
}

func (a *provisioningApp) createCluster(ctx context.Context, c *app.RequestContext) {
	body, err := decodeBody(c)
	if err != nil {
		writeError(c, err)
		return
	}
	if hostedConfigKeyCount(body) > 0 {
		cluster, hostedErr := a.createHostedCluster(ctx, c, body)
		if hostedErr != nil {
			writeError(c, hostedErr)
			return
		}
		response.Created(c, cluster)
		return
	}
	cluster, err := a.createClusterInternal(ctx, c, body, false, nil)
	if err != nil {
		writeError(c, err)
		return
	}
	response.Created(c, cluster)
}

func (a *provisioningApp) getCluster(ctx context.Context, c *app.RequestContext) {
	_, record, err := a.findProvisionedCluster(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	if !clusterAllowedForRequest(c, text(record["name"])) {
		writeError(c, errForbidden("当前账号无权访问集群 %s", text(record["name"])))
		return
	}
	response.OK(c, clusterView(record))
}

func (a *provisioningApp) updateCluster(ctx context.Context, c *app.RequestContext) {
	id, record, err := a.findProvisionedCluster(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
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
	body, err := decodeBody(c)
	if err != nil {
		writeError(c, err)
		return
	}
	if isHostedCluster(record) {
		if err := a.applyHostedUpdate(ctx, c, id, record, body); err != nil {
			writeError(c, err)
			return
		}
		if latest, loadErr := a.loadByID(ctx, "provisioning_clusters", id); loadErr == nil {
			record = latest
		}
		response.OK(c, clusterView(record))
		return
	}
	if name := strings.TrimSpace(text(body["name"])); name != "" && name != text(record["name"]) {
		writeError(c, errUnprocessable("集群名称创建后不可修改"))
		return
	}
	merged := map[string]any{}
	for _, key := range []string{"name", "description", "labels", "annotations", "kubernetesVersion", "cloudCredentialName", "fleetWorkspaceName", "defaultPodSecurityAdmissionConfigurationTemplateName", "enableNetworkPolicy", "agentEnvVars", "agentDeploymentCustomization", "paused", "rkeConfig"} {
		if v, ok := record[key]; ok {
			merged[key] = v
		}
	}
	for key, v := range body {
		if key == "_id" || key == "spec" || key == "status" || key == "clusterId" {
			continue
		}
		if key == "rkeConfig" {
			nextRKE := asMap(v)
			merged["rkeConfig"] = nextRKE
			continue
		}
		merged[key] = v
	}
	merged["name"] = text(record["name"])
	spec, err := a.normalizeClusterSpec(ctx, c, merged)
	if err != nil {
		writeError(c, err)
		return
	}
	oldVersion := text(record["kubernetesVersion"])
	newVersion := text(spec["kubernetesVersion"])
	changed := false
	oldSpec := clusterView(record)["spec"]
	oldRaw, _ := json.Marshal(oldSpec)
	newRaw, _ := json.Marshal(clusterView(map[string]any{
		"name": record["name"], "description": spec["description"], "labels": spec["labels"], "annotations": spec["annotations"],
		"kubernetesVersion": spec["kubernetesVersion"], "cloudCredentialName": spec["cloudCredentialName"],
		"fleetWorkspaceName": spec["fleetWorkspaceName"], "defaultPodSecurityAdmissionConfigurationTemplateName": spec["defaultPodSecurityAdmissionConfigurationTemplateName"],
		"enableNetworkPolicy": spec["enableNetworkPolicy"], "agentEnvVars": spec["agentEnvVars"],
		"agentDeploymentCustomization": spec["agentDeploymentCustomization"], "paused": spec["paused"], "rkeConfig": spec["rkeConfig"],
	})["spec"])
	changed = string(oldRaw) != string(newRaw)
	for k, v := range spec {
		record[k] = v
	}
	if changed {
		record["generation"] = mapInt(record, "generation", 1) + 1
		record["updatedAt"] = nowRFC()
		record["status"] = "Provisioning"
		if oldVersion != newVersion {
			record["upgrade"] = map[string]any{
				"fromVersion": oldVersion, "toVersion": newVersion, "status": "Pending",
				"startedAt": nowRFC(), "generation": mapInt(record, "generation", 1),
			}
			record["conditions"] = setCondition(clusterConditions(record), "Upgraded", "False", "UpgradePending", "等待升级节点")
			a.logCluster(ctx, text(record["name"]), "info", fmt.Sprintf("请求升级 %s -> %s", oldVersion, newVersion), mapInt(record, "generation", 1))
		}
	}
	if err := a.saveCluster(ctx, id, text(record["name"]), record); err != nil {
		writeError(c, err)
		return
	}
	record["_id"] = id
	// 同步到 cluster 服务
	_, _ = a.updateClusterRecord(ctx, text(record["name"]), map[string]any{
		"description": record["description"], "labels": record["labels"], "annotations": record["annotations"],
		"kubernetesVersion": record["kubernetesVersion"], "fleetWorkspaceName": record["fleetWorkspaceName"],
		"conditions": record["conditions"], "status": record["status"], "paused": record["paused"],
		"enableNetworkPolicy": record["enableNetworkPolicy"], "agentEnvVars": record["agentEnvVars"],
		"agentDeploymentCustomization":                         record["agentDeploymentCustomization"],
		"defaultPodSecurityAdmissionConfigurationTemplateName": record["defaultPodSecurityAdmissionConfigurationTemplateName"],
	})
	if err := a.reconcileCluster(ctx, id); err != nil {
		a.logCluster(ctx, text(record["name"]), "warning", "协调失败: "+err.Error(), mapInt(record, "generation", 1))
	}
	if latest, err := a.loadByID(ctx, "provisioning_clusters", id); err == nil {
		record = latest
	}
	a.writeAudit(ctx, c, "更新供给集群", "provisioning/clusters", text(record["name"]), text(record["name"]))
	response.OK(c, clusterView(record))
}

func (a *provisioningApp) pauseCluster(ctx context.Context, c *app.RequestContext) {
	a.setClusterPaused(ctx, c, true)
}

func (a *provisioningApp) resumeCluster(ctx context.Context, c *app.RequestContext) {
	a.setClusterPaused(ctx, c, false)
}

func (a *provisioningApp) setClusterPaused(ctx context.Context, c *app.RequestContext, paused bool) {
	id, record, err := a.findProvisionedCluster(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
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
	record["paused"] = paused
	if paused {
		record["status"] = "Paused"
		record["conditions"] = setCondition(clusterConditions(record), "Provisioned", conditionStatus(clusterConditions(record), "Provisioned"), "Paused", "集群已暂停协调")
	} else {
		record["status"] = "Provisioning"
		record["conditions"] = setCondition(clusterConditions(record), "Provisioned", "False", "Provisioning", "集群已恢复协调")
	}
	record["updatedAt"] = nowRFC()
	if err := a.saveCluster(ctx, id, text(record["name"]), record); err != nil {
		writeError(c, err)
		return
	}
	record["_id"] = id
	action := "恢复供给集群"
	if paused {
		action = "暂停供给集群"
	}
	a.logCluster(ctx, text(record["name"]), "info", action, mapInt(record, "generation", 1))
	_, _ = a.updateClusterRecord(ctx, text(record["name"]), map[string]any{"status": record["status"], "paused": paused, "conditions": record["conditions"]})
	if !paused {
		_ = a.reconcileCluster(ctx, id)
	}
	if latest, err := a.loadByID(ctx, "provisioning_clusters", id); err == nil {
		record = latest
	}
	a.writeAudit(ctx, c, action, "provisioning/clusters", text(record["name"]), text(record["name"]))
	response.OK(c, clusterView(record))
}

func (a *provisioningApp) syncCluster(ctx context.Context, c *app.RequestContext) {
	id, record, err := a.findProvisionedCluster(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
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
	if isHostedCluster(record) {
		view, err := a.refreshHostedClusterState(ctx, id, true)
		if err != nil {
			writeError(c, err)
			return
		}
		response.OK(c, view)
		return
	}
	annotations := mapMap(record, "annotations")
	annotations["provisioning.cattle.io/sync"] = "true"
	record["annotations"] = annotations
	record["updatedAt"] = nowRFC()
	if err := a.saveCluster(ctx, id, text(record["name"]), record); err != nil {
		writeError(c, err)
		return
	}
	a.logCluster(ctx, text(record["name"]), "info", "收到强制同步请求", mapInt(record, "generation", 1))
	if err := a.reconcileCluster(ctx, id); err != nil {
		writeError(c, err)
		return
	}
	if latest, err := a.loadByID(ctx, "provisioning_clusters", id); err == nil {
		record = latest
	}
	response.OK(c, clusterView(record))
}

func (a *provisioningApp) clusterLogs(ctx context.Context, c *app.RequestContext) {
	_, record, err := a.findProvisionedCluster(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	if err := requireClusterOwner(ctx, a, c, record); err != nil {
		writeError(c, err)
		return
	}
	rows, err := a.listClusterRows(ctx, "provisioning_cluster_logs", text(record["name"]))
	if err != nil {
		writeError(c, err)
		return
	}
	if strings.EqualFold(strings.TrimSpace(string(c.Query("format"))), "json") {
		response.List(c, rows, int64(len(rows)), 1, max(1, len(rows)))
		return
	}
	var b strings.Builder
	for _, row := range rows {
		payload, _ := json.Marshal(map[string]any{
			"timestamp": row["timestamp"], "level": row["level"],
			"message": row["message"], "generation": row["generation"],
		})
		b.WriteString("data: " + string(payload) + "\n\n")
	}
	c.Response.Header.Set("Content-Type", "text/event-stream")
	c.Response.Header.Set("Cache-Control", "no-cache")
	c.Response.Header.Set("X-Accel-Buffering", "no")
	c.String(http.StatusOK, b.String())
}

func (a *provisioningApp) exportClusterYAML(ctx context.Context, c *app.RequestContext) {
	_, record, err := a.findProvisionedCluster(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	if !clusterAllowedForRequest(c, text(record["name"])) {
		writeError(c, errForbidden("当前账号无权访问集群 %s", text(record["name"])))
		return
	}
	export := map[string]any{
		"apiVersion": "provisioning.cattle.io/v1", "kind": "Cluster",
		"metadata": map[string]any{
			"name": text(record["name"]), "labels": mapMap(record, "labels"), "annotations": mapMap(record, "annotations"),
		},
		"spec": clusterView(record)["spec"],
	}
	machineConfigs := []any{}
	seen := map[string]bool{}
	rke := mapMap(record, "rkeConfig")
	for _, item := range mapList(rke, "machinePools") {
		pool := asMap(item)
		provider := text(pool["provider"])
		configName := text(pool["machineConfigName"])
		if configName == "" || provider == "" || seen[provider+"/"+configName] {
			continue
		}
		seen[provider+"/"+configName] = true
		if _, cfg, err := a.findMachineConfig(ctx, provider, configName); err == nil {
			machineConfigs = append(machineConfigs, map[string]any{
				"apiVersion": "rke-machine-config.cattle.io/v1", "kind": "MachineConfig",
				"provider": provider, "name": configName, "fields": mapMap(cfg, "fields"),
			})
		}
	}
	if len(machineConfigs) > 0 {
		export["machineConfigs"] = machineConfigs
	}
	yamlText := toYAML(export, 0)
	response.OK(c, map[string]any{"yaml": yamlText, "cluster": clusterView(record), "machineConfigs": machineConfigs})
}

func parseClusterYAML(raw []byte) (map[string]any, error) {
	decoder := utilyaml.NewYAMLOrJSONDecoder(strings.NewReader(string(raw)), 4096)
	doc := map[string]any{}
	if err := decoder.Decode(&doc); err != nil {
		return nil, fmt.Errorf("解析 YAML 失败: %w", err)
	}
	if len(doc) == 0 {
		return nil, errors.New("YAML 内容为空")
	}
	out := map[string]any{}
	if metadata := asMap(doc["metadata"]); len(metadata) > 0 {
		if name := text(metadata["name"]); name != "" {
			out["name"] = name
		}
		if labels, ok := metadata["labels"]; ok {
			out["labels"] = labels
		}
		if annotations, ok := metadata["annotations"]; ok {
			out["annotations"] = annotations
		}
	}
	if spec := asMap(doc["spec"]); len(spec) > 0 {
		for k, v := range spec {
			out[k] = v
		}
	}
	for _, key := range []string{"name", "description", "labels", "annotations", "kubernetesVersion", "cloudCredentialName", "fleetWorkspaceName", "defaultPodSecurityAdmissionConfigurationTemplateName", "enableNetworkPolicy", "agentEnvVars", "agentDeploymentCustomization", "paused", "rkeConfig"} {
		if v, ok := doc[key]; ok && v != nil {
			out[key] = v
		}
	}
	if configs := asList(doc["machineConfigs"]); len(configs) > 0 {
		out["_machineConfigs"] = configs
	}
	return out, nil
}

func (a *provisioningApp) importMachineConfigs(ctx context.Context, c *app.RequestContext, raw any) error {
	for _, item := range asList(raw) {
		entry := asMap(item)
		provider := strings.ToLower(strings.TrimSpace(text(entry["provider"])))
		name := strings.TrimSpace(text(entry["name"]))
		if provider == "" || name == "" {
			return errUnprocessable("machineConfigs 条目缺少 provider 或 name")
		}
		if _, _, err := a.findMachineConfig(ctx, provider, name); err == nil {
			continue
		}
		fields := mapMap(entry, "fields")
		if len(fields) == 0 {
			fields = machineConfigFieldsFromBody(entry)
		}
		if err := a.validateMachineConfigFields(ctx, provider, fields); err != nil {
			return err
		}
		actor := requestActor(c)
		if actor == "" {
			actor = "system"
		}
		record := map[string]any{
			"provider": provider, "name": name, "creator": actor, "fields": fields,
			"createdAt": nowRFC(), "updatedAt": nowRFC(),
		}
		if _, err := a.insert(ctx, "provisioning_machine_configs", name, record); err != nil {
			return err
		}
	}
	return nil
}

func (a *provisioningApp) decodeYAMLBody(c *app.RequestContext) (map[string]any, error) {
	raw, err := c.Body()
	if err != nil || len(raw) == 0 {
		return nil, errBadRequest("缺少 YAML 内容")
	}
	body := map[string]any{}
	if json.Unmarshal(raw, &body) == nil && body != nil {
		if yamlText, ok := body["yaml"].(string); ok && strings.TrimSpace(yamlText) != "" {
			parsed, err := parseClusterYAML([]byte(yamlText))
			if err != nil {
				return nil, errBadRequest("%s", err.Error())
			}
			for k, v := range body {
				if k != "yaml" && k != "_machineConfigs" {
					if _, exists := parsed[k]; !exists {
						parsed[k] = v
					}
				}
			}
			if configs, ok := body["machineConfigs"]; ok {
				parsed["_machineConfigs"] = configs
			}
			return parsed, nil
		}
		if _, hasName := body["name"]; hasName {
			return body, nil
		}
	}
	parsed, err := parseClusterYAML(raw)
	if err != nil {
		return nil, errBadRequest("%s", err.Error())
	}
	return parsed, nil
}

func (a *provisioningApp) importClusterYAML(ctx context.Context, c *app.RequestContext) {
	body, err := a.decodeYAMLBody(c)
	if err != nil {
		writeError(c, err)
		return
	}
	if rawConfigs, ok := body["_machineConfigs"]; ok {
		if err := a.importMachineConfigs(ctx, c, rawConfigs); err != nil {
			writeError(c, err)
			return
		}
		delete(body, "_machineConfigs")
	}
	cluster, err := a.createClusterInternal(ctx, c, body, false, nil)
	if err != nil {
		writeError(c, err)
		return
	}
	response.Created(c, cluster)
}

func (a *provisioningApp) importExistingClusterYAML(ctx context.Context, c *app.RequestContext) {
	_, record, err := a.findProvisionedCluster(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	if err := requireClusterOwner(ctx, a, c, record); err != nil {
		writeError(c, err)
		return
	}
	body, err := a.decodeYAMLBody(c)
	if err != nil {
		writeError(c, err)
		return
	}
	if rawConfigs, ok := body["_machineConfigs"]; ok {
		if err := a.importMachineConfigs(ctx, c, rawConfigs); err != nil {
			writeError(c, err)
			return
		}
	}
	body["name"] = text(record["name"])
	if err := a.applyClusterUpdate(ctx, c, record, body); err != nil {
		writeError(c, err)
		return
	}
	response.OK(c, clusterView(record))
}

func (a *provisioningApp) applyClusterUpdate(ctx context.Context, c *app.RequestContext, record map[string]any, body map[string]any) error {
	id := asUint64(record["_id"])
	if id == 0 {
		if loadedID, _, err := a.loadByName(ctx, "provisioning_clusters", text(record["name"])); err == nil {
			id = loadedID
			record["_id"] = id
		}
	}
	merged := map[string]any{}
	for _, key := range []string{"name", "description", "labels", "annotations", "kubernetesVersion", "cloudCredentialName", "fleetWorkspaceName", "defaultPodSecurityAdmissionConfigurationTemplateName", "enableNetworkPolicy", "agentEnvVars", "agentDeploymentCustomization", "paused", "rkeConfig"} {
		if v, ok := record[key]; ok {
			merged[key] = v
		}
	}
	for key, v := range body {
		if key == "_id" || key == "spec" || key == "status" || key == "clusterId" || key == "_machineConfigs" {
			continue
		}
		merged[key] = v
	}
	merged["name"] = text(record["name"])
	spec, err := a.normalizeClusterSpec(ctx, c, merged)
	if err != nil {
		return err
	}
	oldVersion := text(record["kubernetesVersion"])
	newVersion := text(spec["kubernetesVersion"])
	for k, v := range spec {
		record[k] = v
	}
	record["generation"] = mapInt(record, "generation", 1) + 1
	record["updatedAt"] = nowRFC()
	if oldVersion != newVersion {
		record["upgrade"] = map[string]any{
			"fromVersion": oldVersion, "toVersion": newVersion, "status": "Pending",
			"startedAt": nowRFC(), "generation": mapInt(record, "generation", 1),
		}
		record["conditions"] = setCondition(clusterConditions(record), "Upgraded", "False", "UpgradePending", "等待升级节点")
	}
	if err := a.saveCluster(ctx, id, text(record["name"]), record); err != nil {
		return err
	}
	record["_id"] = id
	_, _ = a.updateClusterRecord(ctx, text(record["name"]), map[string]any{
		"description": record["description"], "labels": record["labels"], "annotations": record["annotations"],
		"kubernetesVersion": record["kubernetesVersion"], "fleetWorkspaceName": record["fleetWorkspaceName"],
		"conditions": record["conditions"], "status": record["status"], "paused": record["paused"],
		"enableNetworkPolicy": record["enableNetworkPolicy"], "agentEnvVars": record["agentEnvVars"],
		"agentDeploymentCustomization":                         record["agentDeploymentCustomization"],
		"defaultPodSecurityAdmissionConfigurationTemplateName": record["defaultPodSecurityAdmissionConfigurationTemplateName"],
	})
	return a.reconcileCluster(ctx, id)
}

func (a *provisioningApp) deleteCluster(ctx context.Context, c *app.RequestContext) {
	id, record, err := a.findProvisionedCluster(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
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
	if isHostedCluster(record) {
		body, bodyErr := decodeBody(c)
		if bodyErr != nil {
			writeError(c, bodyErr)
			return
		}
		result, err := a.deleteHostedCluster(ctx, c, id, record, body)
		if err != nil {
			writeError(c, err)
			return
		}
		response.OK(c, result)
		return
	}
	if err := a.deleteClusterInternal(ctx, id, record, c); err != nil {
		writeError(c, err)
		return
	}
	a.writeAudit(ctx, c, "删除供给集群", "provisioning/clusters", text(record["name"]), text(record["name"]))
	response.OK(c, map[string]any{"deleted": true, "cluster": text(record["name"])})
}

func deletionSteps(machines []map[string]any) []map[string]any {
	steps := make([]map[string]any, 0, len(machines)*2)
	for _, machine := range machines {
		name := text(machine["name"])
		provider := text(machine["provider"])
		if mapBool(machine, "drainBeforeDelete", true) {
			steps = append(steps, map[string]any{"action": "drain", "name": name, "machine": machine})
		}
		if mapBool(machine, "managed", true) && provider != "" && provider != "custom" && provider != "unmanaged" {
			steps = append(steps, map[string]any{"action": "cloudDelete", "name": name, "provider": provider, "machine": machine})
		}
		steps = append(steps, map[string]any{"action": "deleteMachine", "name": name, "machine": machine})
	}
	return steps
}

func (a *provisioningApp) deleteClusterInternal(ctx context.Context, id uint64, record map[string]any, c *app.RequestContext) error {
	name := text(record["name"])
	record["status"] = "Removing"
	record["updatedAt"] = nowRFC()
	record["conditions"] = setCondition(clusterConditions(record), "Provisioned", "False", "Removing", "正在删除集群")
	_ = a.saveCluster(ctx, id, name, record)
	a.logCluster(ctx, name, "info", "开始删除集群：drain -> 删除机器 -> 清理云资源", mapInt(record, "generation", 1))
	machines, _ := a.listClusterRows(ctx, "provisioning_machines", name)
	warnings := make([]string, 0)
	for _, step := range deletionSteps(machines) {
		machine := asMap(step["machine"])
		nodeName := text(machine["nodeName"])
		if nodeName == "" {
			nodeName = text(machine["name"])
		}
		switch text(step["action"]) {
		case "drain":
			if err := a.clusterNodeAction(ctx, name, nodeName, "drain", map[string]any{}); err != nil {
				warnings = append(warnings, fmt.Sprintf("drain %s: %v", nodeName, err))
			}
		case "cloudDelete":
			a.logCluster(ctx, name, "info", fmt.Sprintf("调用云驱动 %s 删除机器 %s（已实现、未真实验收）", text(step["provider"]), text(machine["name"])), mapInt(record, "generation", 1))
		case "deleteMachine":
			_ = a.deleteRow(ctx, "provisioning_machines", asUint64(machine["_id"]))
		}
	}
	plans, _ := a.listClusterRows(ctx, "provisioning_node_plans", name)
	for _, plan := range plans {
		_ = a.deleteRow(ctx, "provisioning_node_plans", asUint64(plan["_id"]))
	}
	snapshots, _ := a.listClusterRows(ctx, "provisioning_etcd_snapshots", name)
	for _, snapshot := range snapshots {
		_ = a.deleteRow(ctx, "provisioning_etcd_snapshots", asUint64(snapshot["_id"]))
	}
	tokens, _ := a.listRows(ctx, "provisioning_registration_tokens", "JSON_UNQUOTE(JSON_EXTRACT(data, '$.clusterName')) = ?", name)
	for _, token := range tokens {
		_ = a.deleteRow(ctx, "provisioning_registration_tokens", asUint64(token["_id"]))
	}
	if err := a.deleteClusterRecord(ctx, name); err != nil {
		warnings = append(warnings, "删除平台集群记录失败: "+err.Error())
	}
	for _, warning := range warnings {
		a.logCluster(ctx, name, "warning", warning, mapInt(record, "generation", 1))
	}
	if err := a.deleteRow(ctx, "provisioning_clusters", id); err != nil {
		return err
	}
	return nil
}

func (a *provisioningApp) ensureRegistration(ctx context.Context, record map[string]any) (map[string]any, error) {
	clusterName := text(record["name"])
	clusterID := text(record["clusterId"])
	tokens, err := a.listRows(ctx, "provisioning_registration_tokens", "JSON_UNQUOTE(JSON_EXTRACT(data, '$.clusterName')) = ?", clusterName)
	if err == nil {
		for _, token := range tokens {
			if text(token["status"]) != "Active" {
				continue
			}
			if expiresAt := text(token["expiresAt"]); expiresAt != "" {
				if t, err := time.Parse(time.RFC3339, expiresAt); err == nil && time.Now().UTC().After(t) {
					continue
				}
			}
			if raw, err := decryptValue(text(token["tokenEnc"])); err == nil {
				commands := a.registrationCommands(ctx, record, raw)
				commands["tokenExpiresAt"] = token["expiresAt"]
				commands["tokenId"] = token["_id"]
				return commands, nil
			}
		}
	}
	raw, err := generateSecret("npt_")
	if err != nil {
		return nil, err
	}
	enc, err := encryptValue(raw)
	if err != nil {
		return nil, err
	}
	expiresAt := time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339)
	tokenRecord := map[string]any{
		"clusterId": clusterID, "clusterName": clusterName, "tokenHash": hashToken(raw),
		"tokenEnc": enc, "createdBy": requestActorDefault(record), "expiresAt": expiresAt,
		"status": "Active", "createdAt": nowRFC(),
	}
	id, err := a.insert(ctx, "provisioning_registration_tokens", hashToken(raw), tokenRecord)
	if err != nil {
		return nil, err
	}
	tokenRecord["_id"] = id
	commands := a.registrationCommands(ctx, record, raw)
	commands["tokenExpiresAt"] = expiresAt
	commands["tokenId"] = id
	return commands, nil
}

func requestActorDefault(record map[string]any) string {
	if creator := text(record["creator"]); creator != "" {
		return creator
	}
	return "system"
}

func (a *provisioningApp) clusterRegistration(ctx context.Context, c *app.RequestContext) {
	_, record, err := a.findProvisionedCluster(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	if err := requireClusterOwner(ctx, a, c, record); err != nil {
		writeError(c, err)
		return
	}
	commands, err := a.ensureRegistration(ctx, record)
	if err != nil {
		writeError(c, err)
		return
	}
	response.OK(c, commands)
}

func (a *provisioningApp) resetClusterRegistration(ctx context.Context, c *app.RequestContext) {
	_, record, err := a.findProvisionedCluster(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	if err := requireClusterOwner(ctx, a, c, record); err != nil {
		writeError(c, err)
		return
	}
	tokens, _ := a.listRows(ctx, "provisioning_registration_tokens", "JSON_UNQUOTE(JSON_EXTRACT(data, '$.clusterName')) = ?", text(record["name"]))
	for _, token := range tokens {
		token["status"] = "Revoked"
		token["revokedAt"] = nowRFC()
		_ = a.update(ctx, "provisioning_registration_tokens", asUint64(token["_id"]), text(token["tokenHash"]), token)
	}
	commands, err := a.ensureRegistration(ctx, record)
	if err != nil {
		writeError(c, err)
		return
	}
	a.logCluster(ctx, text(record["name"]), "info", "注册 Token 已重置", mapInt(record, "generation", 1))
	response.OK(c, commands)
}

func (a *provisioningApp) bootstrapScriptHandler(ctx context.Context, c *app.RequestContext) {
	role := string(c.Query("role"))
	if role == "" {
		role = "server"
	}
	insecure := strings.EqualFold(string(c.Query("insecure")), "true")
	c.Response.Header.Set("Content-Type", "text/x-shellscript; charset=utf-8")
	c.String(http.StatusOK, bootstrapScript(role, insecure))
}

func (a *provisioningApp) windowsBootstrapHandler(ctx context.Context, c *app.RequestContext) {
	c.Response.Header.Set("Content-Type", "text/plain; charset=utf-8")
	c.String(http.StatusOK, windowsBootstrapScript())
}

var _ = config.Get
var _ = sql.ErrNoRows
