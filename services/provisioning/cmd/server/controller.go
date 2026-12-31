package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/response"
)

var reconcileMu sync.Mutex
var clusterWriteMu sync.Mutex

func (a *provisioningApp) saveCluster(ctx context.Context, id uint64, name string, record map[string]any) error {
	clusterWriteMu.Lock()
	defer clusterWriteMu.Unlock()
	return a.update(ctx, "provisioning_clusters", id, name, record)
}

func (a *provisioningApp) saveReconciledCluster(ctx context.Context, id uint64, name string, cluster map[string]any) error {
	clusterWriteMu.Lock()
	defer clusterWriteMu.Unlock()
	target := cluster
	if latest, err := a.loadByID(ctx, "provisioning_clusters", id); err == nil && latest != nil {
		for _, key := range []string{
			"conditions", "observedGeneration", "nodes", "readyNodes", "status", "updatedAt",
			"upgrade", "etcdSnapshotCreate", "etcdSnapshotRestore", "rotateCertificates",
			"rotateEncryptionKeys", "kubernetesVersion", "apiServerURL",
			"snapshotGeneration", "restoreGeneration", "certificateRotationGeneration",
			"encryptionKeyRotationGeneration", "lastScheduledSnapshotMinute",
		} {
			if value, ok := cluster[key]; ok {
				latest[key] = value
			}
		}
		target = latest
	}
	return a.update(ctx, "provisioning_clusters", id, name, target)
}

func (a *provisioningApp) runControllerLoop(ctx context.Context) {
	interval := 5 * time.Second
	if raw := strings.TrimSpace(os.Getenv("PROVISIONING_RECONCILE_INTERVAL")); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d >= time.Second {
			interval = d
		}
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.reconcileAll(ctx)
		}
	}
}

func (a *provisioningApp) reconcileAll(ctx context.Context) {
	rows, err := a.listRows(ctx, "provisioning_clusters", "")
	if err != nil {
		logger.Printf("[provisioning] 读取集群列表失败: %v", err)
		return
	}
	for _, row := range rows {
		if mapBool(row, "paused", false) {
			continue
		}
		id := asUint64(row["_id"])
		if id == 0 {
			continue
		}
		if isHostedCluster(row) {
			if err := a.reconcileHostedCluster(ctx, id); err != nil {
				logger.Printf("[provisioning] 协调托管集群 %s 失败: %v", text(row["name"]), err)
			}
			continue
		}
		if text(row["status"]) == "Removing" {
			_ = a.deleteClusterInternal(ctx, id, row, nil)
			continue
		}
		if err := a.reconcileCluster(ctx, id); err != nil {
			logger.Printf("[provisioning] 协调集群 %s 失败: %v", text(row["name"]), err)
		}
	}
}

func machineActive(machine map[string]any) bool {
	switch strings.ToLower(text(machine["status"])) {
	case "active", "ready", "cordoned", "drained":
		return true
	default:
		return false
	}
}

func machineRole(pool map[string]any) string {
	role := strings.ToLower(strings.TrimSpace(text(pool["role"])))
	if role == "etcd" || role == "controlplane" || role == "control-plane" || role == "server" {
		return "server"
	}
	if role == "worker" {
		return "worker"
	}
	if mapBool(pool, "controlPlane", false) || mapBool(pool, "etcd", false) {
		return "server"
	}
	return "worker"
}

func poolMachineIndex(machine map[string]any) int {
	if index := mapInt(machine, "poolIndex", 0); index > 0 {
		return index
	}
	name := text(machine["name"])
	if idx := strings.LastIndex(name, "-"); idx >= 0 && idx < len(name)-1 {
		if parsed, err := strconv.Atoi(name[idx+1:]); err == nil {
			return parsed
		}
	}
	return 0
}

func poolConfigMatches(machine map[string]any, provider, configName, role string) bool {
	return text(machine["provider"]) == provider && text(machine["configName"]) == configName && text(machine["role"]) == role
}

func maxUnavailableCount(pool map[string]any, quantity int) int {
	if quantity <= 0 {
		return 1
	}
	raw := pool["maxUnavailable"]
	if raw == nil {
		if strategy := mapMap(pool, "rolloutStrategy"); len(strategy) > 0 {
			raw = strategy["maxUnavailable"]
		}
	}
	count := 1
	switch typed := raw.(type) {
	case float64:
		count = int(typed)
	case int:
		count = typed
	case int64:
		count = int(typed)
	case string:
		rawText := strings.TrimSpace(typed)
		if strings.HasSuffix(rawText, "%") {
			percent, err := strconv.Atoi(strings.TrimSuffix(rawText, "%"))
			if err == nil && percent > 0 {
				count = quantity * percent / 100
				if count < 1 {
					count = 1
				}
			}
		} else if parsed, err := strconv.Atoi(rawText); err == nil {
			count = parsed
		}
	}
	if count < 1 {
		count = 1
	}
	if count > quantity {
		count = quantity
	}
	return count
}

func concurrencyLimit(raw any, total int) int {
	if total <= 0 {
		return 1
	}
	count := 1
	switch typed := raw.(type) {
	case float64:
		count = int(typed)
	case int:
		count = typed
	case int64:
		count = int(typed)
	case string:
		rawText := strings.TrimSpace(typed)
		if strings.HasSuffix(rawText, "%") {
			percent, err := strconv.Atoi(strings.TrimSuffix(rawText, "%"))
			if err == nil && percent > 0 {
				count = total * percent / 100
				if count < 1 {
					count = 1
				}
			}
		} else if parsed, err := strconv.Atoi(rawText); err == nil {
			count = parsed
		}
	}
	if count < 1 {
		count = 1
	}
	if count > total {
		count = total
	}
	return count
}

func (a *provisioningApp) removePoolMachine(ctx context.Context, clusterName string, machine map[string]any, reason string) {
	name := text(machine["name"])
	if mapBool(machine, "drainBeforeDelete", true) {
		nodeName := text(machine["nodeName"])
		if nodeName == "" {
			nodeName = name
		}
		if err := a.clusterNodeAction(ctx, clusterName, nodeName, "drain", map[string]any{}); err != nil {
			a.logCluster(ctx, clusterName, "warning", fmt.Sprintf("节点 %s drain 失败: %v", nodeName, err), 1)
		}
	}
	_ = a.deleteRow(ctx, "provisioning_machines", asUint64(machine["_id"]))
	a.logCluster(ctx, clusterName, "info", fmt.Sprintf("%s，移除机器 %s", reason, name), 1)
}

func (a *provisioningApp) newPoolMachine(ctx context.Context, clusterName, poolName string, index int, pool map[string]any, provider, configName, role, name, replaces string) (map[string]any, error) {
	record := map[string]any{
		"cluster": clusterName, "name": name, "poolName": poolName, "poolIndex": index,
		"role": role, "nodeName": name, "provider": provider, "configName": configName,
		"managed": true, "drainBeforeDelete": mapBool(pool, "drainBeforeDelete", true),
		"status": "Pending", "createdAt": nowRFC(), "updatedAt": nowRFC(),
		"conditions": []any{
			map[string]any{
				"type": "CloudReady", "status": "False", "reason": "DriverPending",
				"message": fmt.Sprintf("云驱动 %s 机器创建已实现、未真实验收", provider),
			},
		},
	}
	if replaces != "" {
		record["replaces"] = replaces
	}
	if labels, ok := pool["labels"]; ok {
		record["labels"] = labels
	}
	if taints, ok := pool["taints"]; ok {
		record["taints"] = taints
	}
	id, err := a.insert(ctx, "provisioning_machines", name, record)
	if err != nil {
		return nil, err
	}
	record["_id"] = id
	return record, nil
}

func (a *provisioningApp) reconcileMachinePools(ctx context.Context, clusterID uint64, cluster map[string]any) error {
	rke := mapMap(cluster, "rkeConfig")
	pools := mapList(rke, "machinePools")
	if len(pools) == 0 {
		return nil
	}
	clusterName := text(cluster["name"])
	generation := mapInt(cluster, "generation", 1)
	existing, err := a.listClusterRows(ctx, "provisioning_machines", clusterName)
	if err != nil {
		return err
	}
	byPool := map[string][]map[string]any{}
	for _, machine := range existing {
		if !mapBool(machine, "managed", false) {
			continue
		}
		byPool[text(machine["poolName"])] = append(byPool[text(machine["poolName"])], machine)
	}
	desiredPools := map[string]bool{}
	for _, item := range pools {
		pool := asMap(item)
		poolName := text(pool["name"])
		desiredPools[poolName] = true
		quantity := mapInt(pool, "quantity", 1)
		if quantity < 0 {
			quantity = 0
		}
		provider := text(pool["provider"])
		configName := text(pool["configName"])
		if configName == "" {
			configName = text(pool["machineConfigName"])
		}
		role := machineRole(pool)
		maxUnavailable := maxUnavailableCount(pool, quantity)
		current := byPool[poolName]
		slots := map[int][]map[string]any{}
		var extra []map[string]any
		for _, machine := range current {
			index := poolMachineIndex(machine)
			if index < 1 || index > quantity {
				extra = append(extra, machine)
				continue
			}
			slots[index] = append(slots[index], machine)
		}
		for _, machine := range extra {
			a.removePoolMachine(ctx, clusterName, machine, fmt.Sprintf("机器池 %s 缩容/索引越界", poolName))
		}
		pendingReplacements := 0
		for index := 1; index <= quantity; index++ {
			slot := slots[index]
			var desired, replacement map[string]any
			var stale []map[string]any
			for _, machine := range slot {
				if poolConfigMatches(machine, provider, configName, role) {
					if desired == nil {
						desired = machine
					} else if !machineActive(desired) && machineActive(machine) {
						stale = append(stale, desired)
						desired = machine
					} else {
						stale = append(stale, machine)
					}
					continue
				}
				if text(machine["replaces"]) != "" {
					replacement = machine
				}
				stale = append(stale, machine)
			}
			if desired != nil {
				desiredActive := machineActive(desired)
				waitingOld := false
				for _, machine := range stale {
					if text(machine["replaces"]) != "" && !desiredActive {
						continue
					}
					if machineActive(machine) && !desiredActive {
						waitingOld = true
						continue
					}
					a.removePoolMachine(ctx, clusterName, machine, fmt.Sprintf("机器池 %s 旧配置机器清理", poolName))
				}
				if !desiredActive && waitingOld {
					pendingReplacements++
				}
				continue
			}
			if len(slot) == 0 {
				name := fmt.Sprintf("%s-%d", poolName, index)
				if _, err := a.newPoolMachine(ctx, clusterName, poolName, index, pool, provider, configName, role, name, ""); err != nil {
					return err
				}
				a.logCluster(ctx, clusterName, "info", fmt.Sprintf("为机器池 %s 创建机器记录 %s（%s）", poolName, name, provider), generation)
				continue
			}
			// 槽位中没有匹配新配置的机器：按 maxUnavailable 先增后减
			var activeOld []map[string]any
			for _, machine := range slot {
				if machineActive(machine) {
					activeOld = append(activeOld, machine)
				}
			}
			if replacement != nil {
				if machineActive(replacement) {
					for _, machine := range stale {
						if text(machine["_id"]) == text(replacement["_id"]) {
							continue
						}
						a.removePoolMachine(ctx, clusterName, machine, fmt.Sprintf("机器池 %s 滚动替换完成", poolName))
					}
				} else {
					pendingReplacements++
				}
				continue
			}
			if len(activeOld) == 0 {
				// 旧机器尚未就绪，直接重建
				for _, machine := range stale {
					a.removePoolMachine(ctx, clusterName, machine, fmt.Sprintf("机器池 %s 重建未就绪机器", poolName))
				}
				name := fmt.Sprintf("%s-%d", poolName, index)
				if _, err := a.newPoolMachine(ctx, clusterName, poolName, index, pool, provider, configName, role, name, ""); err != nil {
					return err
				}
				a.logCluster(ctx, clusterName, "info", fmt.Sprintf("为机器池 %s 创建机器记录 %s（%s）", poolName, name, provider), generation)
				continue
			}
			if pendingReplacements >= maxUnavailable {
				continue
			}
			oldName := text(stale[0]["name"])
			name := fmt.Sprintf("%s-%d-r%d", poolName, index, generation)
			existingReplacement := false
			for _, machine := range slot {
				if text(machine["name"]) == name {
					existingReplacement = true
					break
				}
			}
			if existingReplacement {
				pendingReplacements++
				continue
			}
			if _, err := a.newPoolMachine(ctx, clusterName, poolName, index, pool, provider, configName, role, name, oldName); err != nil {
				return err
			}
			pendingReplacements++
			a.logCluster(ctx, clusterName, "info", fmt.Sprintf("机器池 %s 配置变更，创建替换机器 %s 等待替换 %s", poolName, name, oldName), generation)
		}
	}
	for poolName, machines := range byPool {
		if desiredPools[poolName] {
			continue
		}
		for _, machine := range machines {
			a.removePoolMachine(ctx, clusterName, machine, fmt.Sprintf("机器池 %s 已移除", poolName))
		}
	}
	return nil
}

func (a *provisioningApp) clusterMeta(ctx context.Context, name string) map[string]any {
	var out map[string]any
	if err := callServiceInternal(ctx, "SVC_CLUSTER", "http://127.0.0.1:9001", http.MethodGet, "/internal/clusters/"+name, nil, &out); err != nil {
		return nil
	}
	return out
}

func conditionMap(conditions []any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, item := range conditions {
		cond := asMap(item)
		if t := text(cond["type"]); t != "" {
			out[t] = cond
		}
	}
	return out
}

func upgradeTargetsForMachines(machines []map[string]any, strategy map[string]any, target, fromVersion string) map[string]string {
	result := map[string]string{}
	var servers, workers []map[string]any
	for _, machine := range machines {
		if text(machine["role"]) == "server" {
			servers = append(servers, machine)
		} else {
			workers = append(workers, machine)
		}
	}
	currentVersion := func(machine map[string]any) string {
		if version := strings.TrimSpace(text(machine["version"])); version != "" {
			return version
		}
		if version := strings.TrimSpace(fromVersion); version != "" {
			return version
		}
		return target
	}
	assignGroup := func(group []map[string]any, rawLimit any) bool {
		var pending []map[string]any
		for _, machine := range group {
			if currentVersion(machine) != target {
				pending = append(pending, machine)
			}
		}
		if len(pending) == 0 {
			for _, machine := range group {
				result[text(machine["name"])] = target
			}
			return false
		}
		limit := concurrencyLimit(rawLimit, len(group))
		selected := map[string]bool{}
		for _, machine := range pending {
			if len(selected) >= limit {
				break
			}
			if !machineActive(machine) && len(selected) > 0 {
				continue
			}
			selected[text(machine["name"])] = true
		}
		for _, machine := range group {
			name := text(machine["name"])
			if selected[name] || currentVersion(machine) == target {
				result[name] = target
			} else {
				result[name] = currentVersion(machine)
			}
		}
		return true
	}
	if assignGroup(servers, strategy["controlPlaneConcurrency"]) {
		for _, machine := range workers {
			result[text(machine["name"])] = currentVersion(machine)
		}
		return result
	}
	assignGroup(workers, strategy["workerConcurrency"])
	return result
}

func (a *provisioningApp) stageUpgrade(ctx context.Context, cluster map[string]any, machines []map[string]any) {
	upgrade := mapMap(cluster, "upgrade")
	if len(upgrade) == 0 || text(upgrade["status"]) == "Completed" {
		return
	}
	target := text(upgrade["toVersion"])
	if target == "" {
		target = text(cluster["kubernetesVersion"])
	}
	fromVersion := text(upgrade["fromVersion"])
	strategy := mapMap(mapMap(cluster, "rkeConfig"), "upgradeStrategy")
	if len(strategy) == 0 {
		strategy = mapMap(cluster, "upgradeStrategy")
	}
	targets := upgradeTargetsForMachines(machines, strategy, target, fromVersion)
	clusterName := text(cluster["name"])
	for _, machine := range machines {
		name := text(machine["name"])
		assigned, ok := targets[name]
		if !ok {
			continue
		}
		changed := false
		if text(machine["upgradeTargetVersion"]) != assigned {
			machine["upgradeTargetVersion"] = assigned
			changed = true
		}
		selected := assigned == target && text(machine["version"]) != target
		drainOptions := mapMap(strategy, "workerDrainOptions")
		if text(machine["role"]) == "server" {
			drainOptions = mapMap(strategy, "controlPlaneDrainOptions")
		}
		if selected && mapBool(drainOptions, "enabled", false) && !mapBool(machine, "upgradeDrained", false) {
			nodeName := text(machine["nodeName"])
			if nodeName == "" {
				nodeName = name
			}
			if err := a.clusterNodeAction(ctx, clusterName, nodeName, "drain", map[string]any{}); err != nil {
				a.logCluster(ctx, clusterName, "warning", fmt.Sprintf("升级前 drain 节点 %s 失败: %v", nodeName, err), mapInt(cluster, "generation", 1))
			}
			machine["upgradeDrained"] = true
			changed = true
		}
		if !selected && text(machine["version"]) == target && mapBool(machine, "upgradeDrained", false) {
			nodeName := text(machine["nodeName"])
			if nodeName == "" {
				nodeName = name
			}
			if err := a.clusterNodeAction(ctx, clusterName, nodeName, "uncordon", map[string]any{}); err != nil {
				a.logCluster(ctx, clusterName, "warning", fmt.Sprintf("升级后 uncordon 节点 %s 失败: %v", nodeName, err), mapInt(cluster, "generation", 1))
			}
			delete(machine, "upgradeDrained")
			changed = true
		}
		if changed {
			machine["updatedAt"] = nowRFC()
			if err := a.update(ctx, "provisioning_machines", asUint64(machine["_id"]), name, machine); err != nil {
				a.logCluster(ctx, clusterName, "warning", fmt.Sprintf("更新机器 %s 升级目标失败: %v", name, err), mapInt(cluster, "generation", 1))
			}
		}
	}
}

func (a *provisioningApp) reconcileCluster(ctx context.Context, id uint64) error {
	reconcileMu.Lock()
	defer reconcileMu.Unlock()
	cluster, err := a.loadByID(ctx, "provisioning_clusters", id)
	if err != nil {
		return err
	}
	if isHostedCluster(cluster) {
		return nil
	}
	if mapBool(cluster, "paused", false) {
		return nil
	}
	name := text(cluster["name"])
	oldStatus := text(cluster["status"])
	if err := a.reconcileMachinePools(ctx, id, cluster); err != nil {
		a.logCluster(ctx, name, "warning", "机器池协调失败: "+err.Error(), mapInt(cluster, "generation", 1))
	}
	machines, err := a.listClusterRows(ctx, "provisioning_machines", name)
	if err != nil {
		return err
	}
	a.stageUpgrade(ctx, cluster, machines)
	a.maybeScheduleEtcdSnapshot(ctx, cluster)
	a.pruneEtcdSnapshots(ctx, cluster)
	if _, err := a.syncNodePlans(ctx, cluster, machines); err != nil {
		a.logCluster(ctx, name, "warning", "生成节点 Plan 失败: "+err.Error(), mapInt(cluster, "generation", 1))
	}
	meta := a.clusterMeta(ctx, name)
	if meta != nil {
		if apiServer := text(meta["apiServer"]); apiServer != "" {
			cluster["apiServerURL"] = apiServer
		}
	}
	conditions := clusterConditions(cluster)
	hasMachines := len(machines) > 0
	activeCount := 0
	hasActiveServer := false
	for _, machine := range machines {
		if machineActive(machine) {
			activeCount++
			if text(machine["role"]) == "server" {
				hasActiveServer = true
			}
		}
	}
	provisioned := hasMachines && activeCount > 0
	if provisioned {
		conditions = setCondition(conditions, "Provisioned", "True", "Provisioned", "集群已供给")
	} else if hasMachines {
		conditions = setCondition(conditions, "Provisioned", "False", "WaitingForNodes", "等待节点完成引导")
	} else {
		conditions = setCondition(conditions, "Provisioned", "False", "Provisioning", "等待节点注册")
	}
	waiting := !provisioned
	if waiting {
		conditions = setCondition(conditions, "Waiting", "True", "WaitingForNodes", "等待首个节点就绪")
	} else {
		conditions = setCondition(conditions, "Waiting", "False", "Ready", "节点已就绪")
	}
	if hasActiveServer {
		conditions = setCondition(conditions, "ETCD", "True", "EtcdReady", "etcd/控制面已就绪")
	} else {
		conditions = setCondition(conditions, "ETCD", "False", "WaitingForServer", "等待首个 server 节点")
	}
	agentStatus := ""
	if meta != nil {
		agentStatus = strings.ToLower(text(meta["agentStatus"]))
	}
	agentConnected := agentStatus == "registered" || agentStatus == "connected" || agentStatus == "active"
	if agentConnected {
		conditions = setCondition(conditions, "AgentConnected", "True", "AgentConnected", "集群 Agent 已连接")
	} else {
		conditions = setCondition(conditions, "AgentConnected", "False", "WaitingForAgent", "等待集群 Agent 连接")
	}
	// 升级进度
	upgradeDone := true
	if upgrade := mapMap(cluster, "upgrade"); len(upgrade) > 0 {
		targetVersion := text(upgrade["toVersion"])
		allAtTarget := hasMachines
		for _, machine := range machines {
			if text(machine["version"]) != targetVersion {
				allAtTarget = false
				break
			}
		}
		if allAtTarget {
			upgrade["status"] = "Completed"
			upgrade["completedAt"] = nowRFC()
			cluster["upgrade"] = upgrade
			conditions = setCondition(conditions, "Upgraded", "True", "UpgradeCompleted", "集群已升级到 "+targetVersion)
			cluster["kubernetesVersion"] = targetVersion
		} else {
			upgradeDone = false
			upgrade["status"] = "InProgress"
			cluster["upgrade"] = upgrade
			conditions = setCondition(conditions, "Upgraded", "False", "Upgrading", "正在升级到 "+targetVersion)
		}
	} else {
		conditions = setCondition(conditions, "Upgraded", "True", "UpToDate", "版本已是最新")
	}
	// 快照/恢复/轮换条件
	if snapshotCreate := mapMap(cluster, "etcdSnapshotCreate"); len(snapshotCreate) > 0 {
		if text(snapshotCreate["status"]) == "Completed" {
			if snapshotName := text(snapshotCreate["snapshotName"]); snapshotName != "" {
				if rows, err := a.listRows(ctx, "provisioning_etcd_snapshots", "name = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ?", snapshotName, name); err == nil {
					for _, row := range rows {
						if text(row["status"]) != "Completed" {
							row["status"] = "Completed"
							row["completedAt"] = nowRFC()
							_ = a.update(ctx, "provisioning_etcd_snapshots", asUint64(row["_id"]), snapshotName, row)
						}
					}
				}
			}
		} else {
			conditions = setCondition(conditions, "ETCD", "False", "SnapshotCreating", "等待节点执行 etcd 快照")
		}
	}
	if restore := mapMap(cluster, "etcdSnapshotRestore"); len(restore) > 0 {
		if text(restore["status"]) != "Completed" {
			conditions = setCondition(conditions, "ETCD", "False", "Restoring", "正在恢复 etcd 快照")
		} else {
			conditions = setCondition(conditions, "ETCD", "True", "Restored", "etcd 快照恢复完成")
		}
	}
	if rotation := mapMap(cluster, "rotateCertificates"); len(rotation) > 0 {
		if text(rotation["status"]) == "Completed" {
			conditions = setCondition(conditions, "CertsGenerated", "True", "CertificatesRotated", "证书轮换完成")
		} else {
			conditions = setCondition(conditions, "CertsGenerated", "False", "Rotating", "等待节点轮换证书")
		}
	} else {
		conditions = setCondition(conditions, "CertsGenerated", "True", "CertificatesGenerated", "证书已生成")
	}
	if rotation := mapMap(cluster, "rotateEncryptionKeys"); len(rotation) > 0 {
		if text(rotation["status"]) == "Completed" {
			conditions = setCondition(conditions, "EncryptSecrets", "True", "EncryptionKeysRotated", "加密密钥轮换完成")
		} else {
			conditions = setCondition(conditions, "EncryptSecrets", "False", "Rotating", "等待节点轮换加密密钥")
		}
	} else {
		conditions = setCondition(conditions, "EncryptSecrets", "True", "EncryptionKeysGenerated", "加密密钥已生成")
	}
	ready := provisioned && activeCount == len(machines) && len(machines) > 0 && upgradeDone
	if ready {
		conditions = setCondition(conditions, "Ready", "True", "ClusterReady", "集群已就绪")
	} else {
		conditions = setCondition(conditions, "Ready", "False", "Provisioning", "集群正在供给")
	}
	if meta != nil {
		if status := strings.ToLower(text(meta["status"])); status == "failed" {
			conditions = setCondition(conditions, "Ready", "False", "Failed", "集群服务报告失败")
		}
	}
	status := "Provisioning"
	if ready {
		status = "Active"
	} else if len(mapMap(cluster, "upgrade")) > 0 && !upgradeDone {
		status = "Upgrading"
	}
	cluster["conditions"] = conditions
	cluster["observedGeneration"] = mapInt(cluster, "generation", 1)
	cluster["nodes"] = len(machines)
	cluster["readyNodes"] = activeCount
	cluster["status"] = status
	cluster["updatedAt"] = nowRFC()
	if err := a.saveReconciledCluster(ctx, id, name, cluster); err != nil {
		return err
	}
	if oldStatus != status {
		a.logCluster(ctx, name, "info", fmt.Sprintf("集群状态 %s -> %s", oldStatus, status), mapInt(cluster, "generation", 1))
	}
	payload := map[string]any{
		"status": status, "conditions": conditions, "nodes": len(machines), "readyNodes": activeCount,
		"kubernetesVersion": cluster["kubernetesVersion"], "observedGeneration": mapInt(cluster, "generation", 1),
	}
	if apiServer := text(cluster["apiServerURL"]); apiServer != "" {
		payload["apiServer"] = apiServer
	}
	if _, err := a.updateClusterRecord(ctx, name, payload); err != nil {
		logger.Printf("[provisioning] 回写集群 %s 状态失败: %v", name, err)
	}
	return nil
}

func (a *provisioningApp) nodeRegister(ctx context.Context, c *app.RequestContext) {
	body, err := decodeBody(c)
	if err != nil {
		writeError(c, err)
		return
	}
	rawToken := strings.TrimSpace(text(body["token"]))
	if rawToken == "" {
		writeError(c, errBadRequest("缺少注册 Token"))
		return
	}
	tokenID, tokenRecord, err := a.loadByName(ctx, "provisioning_registration_tokens", hashToken(rawToken))
	if err != nil || tokenID == 0 {
		writeError(c, &apiError{status: http.StatusUnauthorized, msg: "注册 Token 无效"})
		return
	}
	if text(tokenRecord["status"]) != "Active" {
		writeError(c, &apiError{status: http.StatusUnauthorized, msg: "注册 Token 已使用或已撤销"})
		return
	}
	if expiresAt := text(tokenRecord["expiresAt"]); expiresAt != "" {
		if t, err := time.Parse(time.RFC3339, expiresAt); err == nil && time.Now().UTC().After(t) {
			writeError(c, &apiError{status: http.StatusUnauthorized, msg: "注册 Token 已过期"})
			return
		}
	}
	clusterName := text(tokenRecord["clusterName"])
	_, cluster, err := a.findProvisionedCluster(ctx, clusterName)
	if err != nil {
		writeError(c, err)
		return
	}
	nodeName := strings.TrimSpace(text(body["nodeName"]))
	if nodeName == "" {
		nodeName = strings.TrimSpace(text(body["hostname"]))
	}
	if nodeName == "" || len(nodeName) > 253 {
		writeError(c, errUnprocessable("缺少合法 nodeName"))
		return
	}
	role := strings.ToLower(strings.TrimSpace(text(body["role"])))
	if role == "controlplane" || role == "control-plane" || role == "etcd" {
		role = "server"
	}
	if role != "server" && role != "worker" {
		role = "worker"
	}
	machines, _ := a.listClusterRows(ctx, "provisioning_machines", clusterName)
	if len(machines) == 0 && text(body["role"]) == "" {
		role = "server"
	}
	var existing map[string]any
	for _, machine := range machines {
		if text(machine["name"]) == nodeName || text(machine["nodeName"]) == nodeName {
			existing = machine
			break
		}
	}
	nodeToken, err := generateSecret("np_")
	if err != nil {
		writeError(c, err)
		return
	}
	nodeTokenHash := hashToken(nodeToken)
	now := nowRFC()
	if existing == nil {
		existing = map[string]any{
			"cluster": clusterName, "name": nodeName, "nodeName": nodeName,
			"managed": true, "provider": "custom", "drainBeforeDelete": true,
			"createdAt": now, "conditions": []any{},
		}
		existing["_id"] = nil
	}
	existing["role"] = role
	existing["nodeName"] = nodeName
	existing["hostname"] = mapString(body, "hostname", nodeName)
	existing["internalIP"] = text(body["internalIP"])
	existing["externalIP"] = text(body["externalIP"])
	existing["version"] = text(body["kubernetesVersion"])
	existing["status"] = "Bootstrapping"
	existing["nodeTokenHash"] = nodeTokenHash
	existing["conditions"] = setCondition(asList(existing["conditions"]), "Registered", "True", "NodeRegistered", "节点已使用引导 Token 注册")
	existing["updatedAt"] = now
	var machineID uint64
	if asUint64(existing["_id"]) == 0 {
		machineID, err = a.insert(ctx, "provisioning_machines", nodeName, existing)
		if err != nil {
			writeError(c, err)
			return
		}
		existing["_id"] = machineID
	} else {
		machineID = asUint64(existing["_id"])
		if err := a.update(ctx, "provisioning_machines", machineID, nodeName, existing); err != nil {
			writeError(c, err)
			return
		}
	}
	tokenRecord["status"] = "Used"
	tokenRecord["usedAt"] = now
	_ = a.update(ctx, "provisioning_registration_tokens", tokenID, hashToken(rawToken), tokenRecord)
	a.logCluster(ctx, clusterName, "info", fmt.Sprintf("节点 %s 注册（role=%s）", nodeName, role), mapInt(cluster, "generation", 1))
	machines, _ = a.listClusterRows(ctx, "provisioning_machines", clusterName)
	_, _ = a.syncNodePlans(ctx, cluster, machines)
	_, planRecord, _ := a.findNodePlan(ctx, clusterName, nodeName)
	var plan any
	if planRecord != nil {
		plan = planRecord["plan"]
	} else if plan, err = a.buildNodePlan(ctx, cluster, existing, machines); err != nil {
		writeError(c, err)
		return
	}
	_ = a.reconcileCluster(ctx, asUint64(cluster["_id"]))
	response.Created(c, map[string]any{
		"nodeId": machineID, "nodeToken": nodeToken, "clusterName": clusterName,
		"role": role, "plan": plan,
	})
}

func bearerTokenFromRequest(c *app.RequestContext) string {
	raw := strings.TrimSpace(string(c.GetHeader("Authorization")))
	if strings.HasPrefix(strings.ToLower(raw), "bearer ") {
		return strings.TrimSpace(raw[7:])
	}
	return raw
}

func (a *provisioningApp) authenticateNode(ctx context.Context, c *app.RequestContext, nodeID uint64) (map[string]any, error) {
	rawToken := bearerTokenFromRequest(c)
	if rawToken == "" || nodeID == 0 {
		return nil, &apiError{status: http.StatusUnauthorized, msg: "缺少节点凭据或 nodeId"}
	}
	machine, err := a.loadByID(ctx, "provisioning_machines", nodeID)
	if err != nil {
		return nil, &apiError{status: http.StatusUnauthorized, msg: "节点凭据无效"}
	}
	expected := text(machine["nodeTokenHash"])
	if expected == "" || subtle.ConstantTimeCompare([]byte(expected), []byte(hashToken(rawToken))) != 1 {
		return nil, &apiError{status: http.StatusUnauthorized, msg: "节点凭据无效"}
	}
	return machine, nil
}

func (a *provisioningApp) nodePlan(ctx context.Context, c *app.RequestContext) {
	nodeID := asUint64(string(c.Query("nodeId")))
	machine, err := a.authenticateNode(ctx, c, nodeID)
	if err != nil {
		writeError(c, err)
		return
	}
	clusterName := text(machine["cluster"])
	_, cluster, err := a.findProvisionedCluster(ctx, clusterName)
	if err != nil {
		writeError(c, err)
		return
	}
	_, planRecord, err := a.findNodePlan(ctx, clusterName, text(machine["nodeName"]))
	if err != nil || planRecord == nil {
		machines, _ := a.listClusterRows(ctx, "provisioning_machines", clusterName)
		_, _ = a.syncNodePlans(ctx, cluster, machines)
		_, planRecord, _ = a.findNodePlan(ctx, clusterName, text(machine["nodeName"]))
	}
	if planRecord == nil {
		plan, err := a.buildNodePlan(ctx, cluster, machine, []map[string]any{machine})
		if err != nil {
			writeError(c, err)
			return
		}
		response.OK(c, map[string]any{"nodeId": nodeID, "cluster": clusterName, "plan": plan, "generation": mapInt(cluster, "generation", 1), "appliedGeneration": mapInt(machine, "planAppliedGeneration", 0)})
		return
	}
	response.OK(c, map[string]any{
		"nodeId": nodeID, "cluster": clusterName, "plan": planRecord["plan"],
		"generation": planRecord["generation"], "appliedGeneration": planRecord["appliedGeneration"],
		"status": planRecord["status"],
	})
}

func applyOperationReports(cluster map[string]any, body map[string]any) {
	if value := mapInt(body, "certificateRotationGeneration", 0); value > 0 {
		if rotation := mapMap(cluster, "rotateCertificates"); mapInt(rotation, "generation", 0) <= value {
			rotation["status"] = "Completed"
			rotation["completedAt"] = nowRFC()
			cluster["rotateCertificates"] = rotation
		}
	}
	if value := mapInt(body, "encryptionKeyRotationGeneration", 0); value > 0 {
		if rotation := mapMap(cluster, "rotateEncryptionKeys"); mapInt(rotation, "generation", 0) <= value {
			rotation["status"] = "Completed"
			rotation["completedAt"] = nowRFC()
			cluster["rotateEncryptionKeys"] = rotation
		}
	}
	if value := mapInt(body, "etcdSnapshotGeneration", 0); value > 0 {
		if create := mapMap(cluster, "etcdSnapshotCreate"); mapInt(create, "generation", 0) <= value {
			create["status"] = "Completed"
			create["completedAt"] = nowRFC()
			cluster["etcdSnapshotCreate"] = create
		}
	}
	if value := mapInt(body, "restoreGeneration", 0); value > 0 {
		if restore := mapMap(cluster, "etcdSnapshotRestore"); mapInt(restore, "generation", 0) <= value {
			restore["status"] = "Completed"
			restore["completedAt"] = nowRFC()
			cluster["etcdSnapshotRestore"] = restore
		}
	}
}

func (a *provisioningApp) nodePlanStatus(ctx context.Context, c *app.RequestContext) {
	body, err := decodeBody(c)
	if err != nil {
		writeError(c, err)
		return
	}
	nodeID := asUint64(body["nodeId"])
	machine, err := a.authenticateNode(ctx, c, nodeID)
	if err != nil {
		writeError(c, err)
		return
	}
	appliedGeneration := mapInt(body, "appliedGeneration", 0)
	status := text(body["status"])
	if status == "" && appliedGeneration >= mapInt(machine, "planAppliedGeneration", 0) {
		status = "Active"
	}
	if status != "" {
		machine["status"] = status
	}
	if version := text(body["kubernetesVersion"]); version != "" {
		machine["version"] = version
	}
	if message := text(body["message"]); message != "" {
		machine["message"] = message
	}
	machine["planAppliedGeneration"] = appliedGeneration
	if conditions := asList(body["conditions"]); len(conditions) > 0 {
		machine["conditions"] = conditions
	}
	machine["updatedAt"] = nowRFC()
	clusterName := text(machine["cluster"])
	nodeName := text(machine["nodeName"])
	if err := a.update(ctx, "provisioning_machines", nodeID, text(machine["name"]), machine); err != nil {
		writeError(c, err)
		return
	}
	planID, planRecord, err := a.findNodePlan(ctx, clusterName, nodeName)
	if err == nil && planRecord != nil {
		planRecord["appliedGeneration"] = appliedGeneration
		planRecord["status"] = status
		if conditions := asList(body["conditions"]); len(conditions) > 0 {
			planRecord["conditions"] = conditions
		}
		planRecord["updatedAt"] = nowRFC()
		_ = a.update(ctx, "provisioning_node_plans", planID, fmt.Sprintf("%s-%s", clusterName, nodeName), planRecord)
	}
	_, cluster, err := a.findProvisionedCluster(ctx, clusterName)
	if err == nil && cluster != nil {
		applyOperationReports(cluster, body)
		if err := a.saveCluster(ctx, asUint64(cluster["_id"]), clusterName, cluster); err == nil {
			_ = a.reconcileCluster(ctx, asUint64(cluster["_id"]))
		}
	}
	response.OK(c, map[string]any{"nodeId": nodeID, "appliedGeneration": appliedGeneration, "status": machine["status"]})
}

func (a *provisioningApp) nodeReport(ctx context.Context, c *app.RequestContext) {
	nodeID := asUint64(string(c.Param("id")))
	machine, err := a.authenticateNode(ctx, c, nodeID)
	if err != nil {
		writeError(c, err)
		return
	}
	body, err := decodeBody(c)
	if err != nil {
		writeError(c, err)
		return
	}
	if status := text(body["status"]); status != "" {
		machine["status"] = status
	}
	if version := text(body["version"]); version != "" {
		machine["version"] = version
	}
	if ip := text(body["internalIP"]); ip != "" {
		machine["internalIP"] = ip
	}
	if ip := text(body["externalIP"]); ip != "" {
		machine["externalIP"] = ip
	}
	if message := text(body["message"]); message != "" {
		machine["message"] = message
	}
	if applied := mapInt(body, "appliedGeneration", 0); applied > 0 {
		machine["planAppliedGeneration"] = applied
	}
	if conditions := asList(body["conditions"]); len(conditions) > 0 {
		machine["conditions"] = conditions
	}
	machine["updatedAt"] = nowRFC()
	clusterName := text(machine["cluster"])
	if err := a.update(ctx, "provisioning_machines", nodeID, text(machine["name"]), machine); err != nil {
		writeError(c, err)
		return
	}
	_, cluster, err := a.findProvisionedCluster(ctx, clusterName)
	if err == nil && cluster != nil {
		applyOperationReports(cluster, body)
		if err := a.saveCluster(ctx, asUint64(cluster["_id"]), clusterName, cluster); err == nil {
			_ = a.reconcileCluster(ctx, asUint64(cluster["_id"]))
		}
	}
	response.OK(c, map[string]any{"nodeId": nodeID, "status": machine["status"]})
}

var _ = json.Marshal
var _ = config.Get
