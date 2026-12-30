package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/response"
)

func builtinKontainerDriverDisplayNames() map[string]string {
	return map[string]string{
		"aks": "Azure AKS",
		"eks": "Amazon EKS",
		"gke": "Google GKE",
	}
}

func builtinKontainerDriverSchemas() map[string][]map[string]any {
	return map[string][]map[string]any{
		"aks": {
			schemaField("resourceGroup", "Resource Group", "string", true, nil, "Azure 资源组"),
			schemaField("resourceLocation", "Location", "string", true, "eastus", "Azure 区域"),
			schemaField("name", "Cluster Name", "string", false, nil, "云上集群名称，默认使用平台集群名"),
			schemaField("dnsPrefix", "DNS Prefix", "string", false, nil, "API Server DNS 前缀"),
			schemaField("kubernetesVersion", "Kubernetes Version", "string", false, nil, "AKS 版本"),
			schemaField("nodePools", "Node Pools", "array", false, nil, "节点池列表"),
			schemaField("privateCluster", "Private Cluster", "bool", false, false, "是否私有集群"),
			schemaField("managedAAD", "Managed AAD", "bool", false, false, "是否启用托管 AAD"),
		},
		"eks": {
			schemaField("name", "Cluster Name", "string", false, nil, "EKS 集群名称，默认使用平台集群名"),
			schemaField("region", "Region", "string", true, "us-east-1", "AWS 区域"),
			schemaField("kubernetesVersion", "Kubernetes Version", "string", false, nil, "EKS 版本"),
			schemaField("serviceRole", "Service Role ARN", "string", false, nil, "EKS 集群角色 ARN"),
			schemaField("subnets", "Subnets", "array", false, nil, "子网列表"),
			schemaField("securityGroups", "Security Groups", "array", false, nil, "安全组列表"),
			schemaField("nodeGroups", "Node Groups", "array", false, nil, "节点组列表"),
		},
		"gke": {
			schemaField("projectName", "Project Name", "string", true, nil, "GCP 项目 ID"),
			schemaField("name", "Cluster Name", "string", false, nil, "GKE 集群名称，默认使用平台集群名"),
			schemaField("region", "Region", "string", false, nil, "GKE 区域（与 zone 二选一）"),
			schemaField("zone", "Zone", "string", false, nil, "GKE 可用区（与 region 二选一）"),
			schemaField("masterVersion", "Master Version", "string", false, nil, "控制面版本"),
			schemaField("nodeVersion", "Node Version", "string", false, nil, "节点版本"),
			schemaField("network", "Network", "string", false, nil, "VPC 网络"),
			schemaField("subnetwork", "Subnetwork", "string", false, nil, "子网"),
			schemaField("nodePools", "Node Pools", "array", false, nil, "节点池列表"),
		},
	}
}

func builtinKontainerDriverSchema(name string) ([]any, bool) {
	fields, ok := builtinKontainerDriverSchemas()[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return nil, false
	}
	out := make([]any, 0, len(fields))
	for _, field := range fields {
		out = append(out, field)
	}
	return out, true
}

func (a *provisioningApp) ensureBuiltinKontainerDrivers(ctx context.Context) error {
	names := builtinKontainerDriverDisplayNames()
	order := make([]string, 0, len(names))
	for name := range names {
		order = append(order, name)
	}
	sortStrings(order)
	for _, name := range order {
		if _, _, err := a.loadByName(ctx, "provisioning_kontainer_drivers", name); err == nil {
			continue
		}
		fields, _ := builtinKontainerDriverSchema(name)
		record := map[string]any{
			"name": name, "displayName": names[name], "provider": name,
			"builtin": true, "active": true, "url": "", "checksum": "",
			"uiUrl": "", "schema": fields, "configSchema": map[string]any{},
			"refreshedAt": nowRFC(), "lastError": "",
		}
		if _, err := a.insert(ctx, "provisioning_kontainer_drivers", name, record); err != nil {
			return err
		}
	}
	return nil
}

func (a *provisioningApp) kontainerDriverRecordByName(ctx context.Context, name string) (map[string]any, error) {
	_, data, err := a.loadByName(ctx, "provisioning_kontainer_drivers", strings.ToLower(strings.TrimSpace(name)))
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (a *provisioningApp) resolveKontainerDriverID(ctx context.Context, ref string) (uint64, map[string]any, error) {
	if id := asUint64(ref); id > 0 {
		data, err := a.loadByID(ctx, "provisioning_kontainer_drivers", id)
		return id, data, err
	}
	id, data, err := a.loadByName(ctx, "provisioning_kontainer_drivers", strings.ToLower(strings.TrimSpace(ref)))
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, errNotFound("托管集群驱动不存在")
	}
	return id, data, err
}

func (a *provisioningApp) listKontainerDrivers(ctx context.Context, c *app.RequestContext) {
	rows, err := a.listRows(ctx, "provisioning_kontainer_drivers", "")
	if err != nil {
		writeError(c, err)
		return
	}
	if strings.EqualFold(string(c.Query("active")), "true") {
		filtered := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			if mapBool(row, "active", false) {
				filtered = append(filtered, row)
			}
		}
		rows = filtered
	}
	sortedDriverRows(rows)
	response.List(c, rows, int64(len(rows)), 1, max(1, len(rows)))
}

func validateDriverURL(raw string) error {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return fmt.Errorf("驱动 URL 必须是 http(s) 地址")
	}
	return nil
}

func (a *provisioningApp) createKontainerDriver(ctx context.Context, c *app.RequestContext) {
	body, err := decodeBody(c)
	if err != nil {
		writeError(c, err)
		return
	}
	name := strings.ToLower(strings.TrimSpace(text(body["name"])))
	if !driverNamePattern.MatchString(name) {
		writeError(c, errUnprocessable("驱动名称必须为 2-63 位小写字母、数字或连字符"))
		return
	}
	rawURL := strings.TrimSpace(text(body["url"]))
	if rawURL == "" {
		writeError(c, errUnprocessable("缺少驱动 URL"))
		return
	}
	if err := validateDriverURL(rawURL); err != nil {
		writeError(c, errUnprocessable("%s", err.Error()))
		return
	}
	if _, err := a.kontainerDriverRecordByName(ctx, name); err == nil {
		writeError(c, errConflict("托管集群驱动 %s 已存在", name))
		return
	}
	record := map[string]any{
		"name": name, "displayName": mapString(body, "displayName", name), "provider": name,
		"builtin": false, "active": true, "url": rawURL, "checksum": text(body["checksum"]),
		"uiUrl": text(body["uiUrl"]), "schema": []any{}, "configSchema": map[string]any{},
		"refreshedAt": "", "lastError": "",
	}
	id, err := a.insert(ctx, "provisioning_kontainer_drivers", name, record)
	if err != nil {
		writeError(c, err)
		return
	}
	record["_id"] = id
	if refreshErr := a.refreshKontainerDriver(ctx, id, record); refreshErr != nil {
		record["lastError"] = refreshErr.Error()
		record["refreshedAt"] = nowRFC()
		_ = a.update(ctx, "provisioning_kontainer_drivers", id, name, record)
	}
	a.writeAudit(ctx, c, "创建托管集群驱动", "provisioning/kontainer-drivers", "", name)
	response.Created(c, record)
}

func (a *provisioningApp) kontainerDriverUsageCount(ctx context.Context, provider string) (int, error) {
	if provider == "" {
		return 0, nil
	}
	machines, err := a.listRows(ctx, "provisioning_machines", "JSON_UNQUOTE(JSON_EXTRACT(data, '$.provider')) = ?", provider)
	if err != nil {
		return 0, err
	}
	count := len(machines)
	clusters, err := a.listRows(ctx, "provisioning_clusters", "")
	if err != nil {
		return 0, err
	}
	for _, cluster := range clusters {
		if text(cluster["provider"]) == provider {
			count++
			continue
		}
		for _, item := range mapList(mapMap(cluster, "rkeConfig"), "machinePools") {
			if text(asMap(item)["provider"]) == provider {
				count++
				break
			}
		}
	}
	return count, nil
}

func (a *provisioningApp) deleteKontainerDriver(ctx context.Context, c *app.RequestContext) {
	id, record, err := a.resolveKontainerDriverID(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	if mapBool(record, "builtin", false) {
		writeError(c, errConflict("内置托管集群驱动不能删除，可停用"))
		return
	}
	if count, err := a.kontainerDriverUsageCount(ctx, text(record["name"])); err != nil {
		writeError(c, err)
		return
	} else if count > 0 {
		writeError(c, errConflict("托管集群驱动 %s 仍被 %d 个机器/集群引用，不能删除", text(record["name"]), count))
		return
	}
	if err := a.deleteRow(ctx, "provisioning_kontainer_drivers", id); err != nil {
		writeError(c, err)
		return
	}
	a.writeAudit(ctx, c, "删除托管集群驱动", "provisioning/kontainer-drivers", "", text(record["name"]))
	response.OK(c, map[string]any{"deleted": true, "_id": id})
}

func (a *provisioningApp) kontainerDriverAction(ctx context.Context, c *app.RequestContext) {
	id, record, err := a.resolveKontainerDriverID(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	action := strings.ToLower(strings.TrimSpace(string(c.Param("action"))))
	switch action {
	case "activate", "deactivate":
		record["active"] = action == "activate"
		record["updatedAt"] = nowRFC()
		if err := a.update(ctx, "provisioning_kontainer_drivers", id, text(record["name"]), record); err != nil {
			writeError(c, err)
			return
		}
		a.writeAudit(ctx, c, "托管集群驱动"+action, "provisioning/kontainer-drivers", "", text(record["name"]))
		response.OK(c, record)
	case "refresh":
		if err := a.refreshKontainerDriver(ctx, id, record); err != nil {
			record["lastError"] = err.Error()
			record["refreshedAt"] = nowRFC()
			_ = a.update(ctx, "provisioning_kontainer_drivers", id, text(record["name"]), record)
			writeError(c, err)
			return
		}
		a.writeAudit(ctx, c, "刷新托管集群驱动", "provisioning/kontainer-drivers", "", text(record["name"]))
		response.OK(c, record)
	case "delete":
		a.deleteKontainerDriver(ctx, c)
	default:
		writeError(c, errNotFound("不支持的操作: %s", action))
	}
}

func parseKontainerDriverPayload(raw []byte) ([]any, map[string]any, error) {
	var payload any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, nil, fmt.Errorf("驱动元数据不是有效 JSON: %w", err)
	}
	switch typed := payload.(type) {
	case []any:
		return typed, map[string]any{}, nil
	case map[string]any:
		fields := []any{}
		if list, ok := typed["fields"].([]any); ok {
			fields = list
		} else if schema, ok := typed["schema"].(map[string]any); ok {
			if list, ok := schema["fields"].([]any); ok {
				fields = list
			}
		} else if schema, ok := typed["schema"].([]any); ok {
			fields = schema
		}
		configSchema := map[string]any{}
		if schema, ok := typed["configSchema"].(map[string]any); ok {
			configSchema = schema
		} else if schema, ok := typed["schema"].(map[string]any); ok {
			configSchema = schema
		}
		if len(fields) == 0 && len(configSchema) == 0 {
			return nil, nil, errors.New("驱动元数据缺少 fields 或 configSchema")
		}
		return fields, configSchema, nil
	default:
		return nil, nil, errors.New("驱动元数据格式无效")
	}
}

func (a *provisioningApp) refreshKontainerDriver(ctx context.Context, id uint64, record map[string]any) error {
	name := text(record["name"])
	record["refreshedAt"] = nowRFC()
	if mapBool(record, "builtin", false) {
		fields, _ := builtinKontainerDriverSchema(name)
		record["schema"] = fields
		record["lastError"] = ""
		return a.update(ctx, "provisioning_kontainer_drivers", id, name, record)
	}
	rawURL := text(record["url"])
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return errBadRequest("驱动 URL 无效: %v", err)
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return errBadRequest("下载驱动元数据失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return errBadRequest("下载驱动元数据失败: HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return errBadRequest("读取驱动元数据失败: %v", err)
	}
	if err := verifyChecksum(text(record["checksum"]), raw); err != nil {
		return errBadRequest("%s", err.Error())
	}
	fields, configSchema, err := parseKontainerDriverPayload(raw)
	if err != nil {
		return errBadRequest("%s", err.Error())
	}
	record["schema"] = fields
	record["configSchema"] = configSchema
	record["lastError"] = ""
	return a.update(ctx, "provisioning_kontainer_drivers", id, name, record)
}

func (a *provisioningApp) requireActiveKontainerDriver(ctx context.Context, provider string) (map[string]any, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	driver, err := a.kontainerDriverRecordByName(ctx, provider)
	if err != nil {
		return nil, errUnprocessable("不支持的托管集群驱动 %s", provider)
	}
	if !mapBool(driver, "active", true) {
		return nil, errUnprocessable("托管集群驱动 %s 已停用", provider)
	}
	return driver, nil
}
