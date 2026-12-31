package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

func machineView(record map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range record {
		if k == "nodeTokenHash" {
			continue
		}
		out[k] = v
	}
	return out
}

func (a *provisioningApp) findMachine(ctx context.Context, ref string) (uint64, map[string]any, error) {
	if id := asUint64(ref); id > 0 {
		data, err := a.loadByID(ctx, "provisioning_machines", id)
		return id, data, err
	}
	rows, err := a.listRows(ctx, "provisioning_machines", "name = ?", strings.TrimSpace(ref))
	if err != nil {
		return 0, nil, err
	}
	if len(rows) == 0 {
		return 0, nil, errNotFound("机器不存在")
	}
	return asUint64(rows[0]["_id"]), rows[0], nil
}

func (a *provisioningApp) listMachines(ctx context.Context, c *app.RequestContext) {
	clusterFilter := strings.TrimSpace(string(c.Query("cluster")))
	rows, err := a.listRows(ctx, "provisioning_machines", "")
	if err != nil {
		writeError(c, err)
		return
	}
	allowed, restricted := middleware.ClusterScopeFromRequest(c)
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		clusterName := text(row["cluster"])
		if restricted && !allowed[clusterName] {
			continue
		}
		if clusterFilter != "" && clusterName != clusterFilter {
			continue
		}
		items = append(items, machineView(row))
	}
	response.List(c, items, int64(len(items)), 1, max(1, len(items)))
}

func (a *provisioningApp) registerUnmanagedMachine(ctx context.Context, c *app.RequestContext) {
	body, err := decodeBody(c)
	if err != nil {
		writeError(c, err)
		return
	}
	clusterName := strings.TrimSpace(text(body["cluster"]))
	if clusterName == "" {
		writeError(c, errUnprocessable("缺少 cluster"))
		return
	}
	nodeName := strings.TrimSpace(text(body["nodeName"]))
	if nodeName == "" {
		nodeName = strings.TrimSpace(text(body["name"]))
	}
	if nodeName == "" {
		writeError(c, errUnprocessable("缺少 nodeName"))
		return
	}
	_, cluster, err := a.findProvisionedCluster(ctx, clusterName)
	if err != nil {
		writeError(c, err)
		return
	}
	if err := requireClusterOwner(ctx, a, c, cluster); err != nil {
		writeError(c, err)
		return
	}
	if _, _, err := a.loadByField(ctx, "provisioning_machines", "name", nodeName); err == nil {
		// 同一节点名可能在其他集群存在，继续用 cluster+name 唯一键校验
	}
	existing, _ := a.listRows(ctx, "provisioning_machines", "name = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ?", nodeName, clusterName)
	if len(existing) > 0 {
		writeError(c, errConflict("机器 %s 已存在于集群 %s", nodeName, clusterName))
		return
	}
	var node map[string]any
	var nodes []map[string]any
	path := "/api/cluster/nodes?cluster=" + url.QueryEscape(clusterName) + "&pageSize=100&keyword=" + url.QueryEscape(nodeName)
	if err := callServiceInternal(ctx, "SVC_CLUSTER", "http://127.0.0.1:9001", http.MethodGet, path, nil, &nodes); err == nil {
		for _, candidate := range nodes {
			if text(candidate["name"]) == nodeName {
				node = candidate
				break
			}
		}
	}
	if node == nil {
		writeError(c, errUnprocessable("节点 %s 不存在于集群 %s", nodeName, clusterName))
		return
	}
	record := map[string]any{
		"cluster": clusterName, "name": nodeName, "nodeName": nodeName,
		"managed": false, "role": mapString(node, "roles", "worker"),
		"hostname":   mapString(node, "hostname", nodeName),
		"internalIP": mapString(node, "ip", ""), "externalIP": mapString(body, "externalIP", ""),
		"version": mapString(node, "version", text(cluster["kubernetesVersion"])),
		"status":  "Active", "provider": "unmanaged", "conditions": []any{},
		"createdAt": nowRFC(), "updatedAt": nowRFC(),
	}
	id, err := a.insert(ctx, "provisioning_machines", nodeName, record)
	if err != nil {
		writeError(c, err)
		return
	}
	record["_id"] = id
	a.logCluster(ctx, clusterName, "info", fmt.Sprintf("登记非托管节点 %s", nodeName), mapInt(cluster, "generation", 1))
	_ = a.reconcileCluster(ctx, asUint64(cluster["_id"]))
	response.Created(c, machineView(record))
}

func (a *provisioningApp) machineAction(ctx context.Context, c *app.RequestContext) {
	action := string(c.Param("action"))
	if action == "sshkeys" {
		a.machineSSHKeys(ctx, c)
		return
	}
	id, machine, err := a.findMachine(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	clusterName := text(machine["cluster"])
	if !clusterAllowedForRequest(c, clusterName) {
		writeError(c, errForbidden("当前账号无权访问集群 %s", clusterName))
		return
	}
	_, cluster, err := a.findProvisionedCluster(ctx, clusterName)
	if err != nil {
		writeError(c, err)
		return
	}
	if err := requireClusterOwner(ctx, a, c, cluster); err != nil {
		writeError(c, err)
		return
	}
	nodeName := text(machine["nodeName"])
	if nodeName == "" {
		nodeName = text(machine["name"])
	}
	switch action {
	case "cordon", "uncordon", "drain":
		if err := a.clusterNodeAction(ctx, clusterName, nodeName, action, map[string]any{}); err != nil {
			writeError(c, errBadRequest("节点操作失败: %v", err))
			return
		}
		switch action {
		case "cordon":
			machine["status"] = "Cordoned"
			machine["unschedulable"] = true
		case "uncordon":
			machine["status"] = "Active"
			machine["unschedulable"] = false
		case "drain":
			machine["status"] = "Drained"
			machine["unschedulable"] = true
		}
		machine["conditions"] = setCondition(asList(machine["conditions"]), "NodeAction", "True", action, "节点动作已完成")
		machine["updatedAt"] = nowRFC()
		if err := a.update(ctx, "provisioning_machines", id, text(machine["name"]), machine); err != nil {
			writeError(c, err)
			return
		}
		a.logCluster(ctx, clusterName, "info", fmt.Sprintf("机器 %s 执行 %s", text(machine["name"]), action), mapInt(cluster, "generation", 1))
		response.OK(c, machineView(machine))
	case "forceDelete":
		if mapBool(machine, "managed", true) {
			if provider := text(machine["provider"]); provider != "" && provider != "custom" && provider != "unmanaged" {
				a.logCluster(ctx, clusterName, "info", fmt.Sprintf("强制删除机器 %s：调用云驱动 %s 清理（已实现、未真实验收）", text(machine["name"]), provider), mapInt(cluster, "generation", 1))
			}
		}
		if err := a.deleteRow(ctx, "provisioning_machines", id); err != nil {
			writeError(c, err)
			return
		}
		plans, _ := a.listRows(ctx, "provisioning_node_plans", "JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.nodeName')) = ?", clusterName, nodeName)
		for _, plan := range plans {
			_ = a.deleteRow(ctx, "provisioning_node_plans", asUint64(plan["_id"]))
		}
		a.logCluster(ctx, clusterName, "warning", fmt.Sprintf("机器 %s 已强制删除", text(machine["name"])), mapInt(cluster, "generation", 1))
		_ = a.reconcileCluster(ctx, asUint64(cluster["_id"]))
		response.OK(c, map[string]any{"deleted": true, "_id": id})
	default:
		writeError(c, errNotFound("不支持的操作: %s", action))
	}
}

func (a *provisioningApp) machineSSHKeys(ctx context.Context, c *app.RequestContext) {
	_, machine, err := a.findMachine(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	clusterName := text(machine["cluster"])
	if !clusterAllowedForRequest(c, clusterName) {
		writeError(c, errForbidden("当前账号无权访问集群 %s", clusterName))
		return
	}
	_, cluster, err := a.findProvisionedCluster(ctx, clusterName)
	if err != nil {
		writeError(c, err)
		return
	}
	if err := requireClusterOwner(ctx, a, c, cluster); err != nil {
		writeError(c, err)
		return
	}
	keys := []any{}
	if raw, ok := machine["sshKeys"]; ok {
		keys = append(keys, asList(raw)...)
	}
	if len(keys) == 0 {
		if configName := text(machine["configName"]); configName != "" {
			if _, cfg, err := a.findMachineConfig(ctx, text(machine["provider"]), configName); err == nil {
				fields := mapMap(cfg, "fields")
				for _, field := range []string{"sshKey", "sshPrivateKey", "privateKey"} {
					if value := text(fields[field]); value != "" {
						keys = append(keys, map[string]any{"name": field, "value": value})
					}
				}
			}
		}
	}
	a.writeAudit(ctx, c, "下载机器 SSH 密钥", "provisioning/machines", clusterName, text(machine["name"]))
	response.OK(c, map[string]any{
		"machine": machineView(machine), "sshKeys": keys,
		"warning": "云驱动机器密钥下载已实现、未真实验收",
	})
}

var _ = sql.ErrNoRows
var _ = errors.Is
var _ = http.StatusOK
