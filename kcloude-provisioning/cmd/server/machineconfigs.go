package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/response"
)

func normalizeProvider(raw string) (string, error) {
	provider := strings.ToLower(strings.TrimSpace(raw))
	if provider == "" {
		return "", errBadRequest("缺少 provider")
	}
	return provider, nil
}

func machineConfigFieldsFromBody(body map[string]any) map[string]any {
	fields := map[string]any{}
	if raw, ok := body["fields"]; ok {
		for k, v := range asMap(raw) {
			fields[k] = v
		}
	}
	skip := map[string]bool{
		"name": true, "provider": true, "description": true, "creator": true,
		"createdAt": true, "updatedAt": true, "_id": true, "fields": true,
	}
	for k, v := range body {
		if skip[k] {
			continue
		}
		fields[k] = v
	}
	return fields
}

func (a *provisioningApp) validateMachineConfigFields(ctx context.Context, provider string, fields map[string]any) error {
	driver, err := a.machineConfigDriver(ctx, provider)
	if err != nil {
		return err
	}
	credentialOnly := credentialOnlyFields(provider)
	schema, _ := driver["schema"].([]any)
	for _, item := range schema {
		field, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name := text(field["name"])
		if name == "" || credentialOnly[name] {
			continue
		}
		value, exists := fields[name]
		if !exists || value == nil || strings.TrimSpace(fmt.Sprint(value)) == "" {
			if mapBool(field, "required", false) {
				return errUnprocessable("机器配置缺少必填字段 %s", name)
			}
			continue
		}
		if err := validateSchemaValue(field, value); err != nil {
			return errUnprocessable("%s", err.Error())
		}
	}
	return nil
}

func machineConfigView(record map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range record {
		out[k] = v
	}
	fields := mapMap(record, "fields")
	out["fields"] = fields
	for k, v := range fields {
		if _, exists := out[k]; !exists {
			out[k] = v
		}
	}
	return out
}

func (a *provisioningApp) findMachineConfig(ctx context.Context, provider, ref string) (uint64, map[string]any, error) {
	if id := asUint64(ref); id > 0 {
		data, err := a.loadByID(ctx, "provisioning_machine_configs", id)
		if err != nil {
			return 0, nil, err
		}
		if text(data["provider"]) != provider {
			return 0, nil, errNotFound("机器配置不存在")
		}
		return id, data, nil
	}
	var id uint64
	var raw []byte
	err := a.db.QueryRowContext(ctx,
		"SELECT id, data FROM `provisioning_machine_configs` WHERE name = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.provider')) = ? ORDER BY id LIMIT 1",
		strings.TrimSpace(ref), provider,
	).Scan(&id, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, errNotFound("机器配置不存在")
	}
	if err != nil {
		return 0, nil, err
	}
	data := map[string]any{}
	if err := jsonUnmarshal(raw, &data); err != nil {
		return 0, nil, fmt.Errorf("数据格式错误")
	}
	data["_id"] = id
	return id, data, nil
}

func (a *provisioningApp) listMachineConfigs(ctx context.Context, c *app.RequestContext) {
	provider, err := normalizeProvider(string(c.Param("provider")))
	if err != nil {
		writeError(c, err)
		return
	}
	rows, err := a.listRows(ctx, "provisioning_machine_configs", "JSON_UNQUOTE(JSON_EXTRACT(data, '$.provider')) = ?", provider)
	if err != nil {
		writeError(c, err)
		return
	}
	admin := requestIsAdmin(c)
	actor := requestActor(c)
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if !admin && text(row["creator"]) != actor {
			continue
		}
		items = append(items, machineConfigView(row))
	}
	response.List(c, items, int64(len(items)), 1, max(1, len(items)))
}

func (a *provisioningApp) createMachineConfig(ctx context.Context, c *app.RequestContext) {
	provider, err := normalizeProvider(string(c.Param("provider")))
	if err != nil {
		writeError(c, err)
		return
	}
	body, err := decodeBody(c)
	if err != nil {
		writeError(c, err)
		return
	}
	name := strings.TrimSpace(text(body["name"]))
	if name == "" {
		writeError(c, errUnprocessable("机器配置名称不能为空"))
		return
	}
	if !driverNamePattern.MatchString(name) {
		writeError(c, errUnprocessable("机器配置名称必须为小写字母、数字或连字符"))
		return
	}
	fields := machineConfigFieldsFromBody(body)
	if err := a.validateMachineConfigFields(ctx, provider, fields); err != nil {
		writeError(c, err)
		return
	}
	if _, _, err := a.findMachineConfig(ctx, provider, name); err == nil {
		writeError(c, errConflict("机器配置 %s/%s 已存在", provider, name))
		return
	}
	actor := requestActor(c)
	if actor == "" {
		actor = "system"
	}
	record := map[string]any{
		"provider": provider, "name": name, "description": text(body["description"]),
		"creator": actor, "fields": fields, "createdAt": nowRFC(), "updatedAt": nowRFC(),
	}
	id, err := a.insert(ctx, "provisioning_machine_configs", name, record)
	if err != nil {
		writeError(c, err)
		return
	}
	record["_id"] = id
	response.Created(c, machineConfigView(record))
}

func (a *provisioningApp) getMachineConfig(ctx context.Context, c *app.RequestContext) {
	provider, err := normalizeProvider(string(c.Param("provider")))
	if err != nil {
		writeError(c, err)
		return
	}
	_, record, err := a.findMachineConfig(ctx, provider, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	if err := requireAdminOrCreator(c, record); err != nil {
		writeError(c, err)
		return
	}
	response.OK(c, machineConfigView(record))
}

func (a *provisioningApp) updateMachineConfig(ctx context.Context, c *app.RequestContext) {
	provider, err := normalizeProvider(string(c.Param("provider")))
	if err != nil {
		writeError(c, err)
		return
	}
	id, record, err := a.findMachineConfig(ctx, provider, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	if err := requireAdminOrCreator(c, record); err != nil {
		writeError(c, err)
		return
	}
	body, err := decodeBody(c)
	if err != nil {
		writeError(c, err)
		return
	}
	if name := strings.TrimSpace(text(body["name"])); name != "" && name != text(record["name"]) {
		writeError(c, errUnprocessable("机器配置名称创建后不可修改"))
		return
	}
	if rawProvider := strings.TrimSpace(text(body["provider"])); rawProvider != "" && strings.ToLower(rawProvider) != provider {
		writeError(c, errUnprocessable("机器配置 provider 创建后不可修改"))
		return
	}
	if _, has := body["description"]; has {
		record["description"] = text(body["description"])
	}
	fields := mapMap(record, "fields")
	if rawFields, has := body["fields"]; has {
		fields = asMap(rawFields)
	} else {
		for k, v := range machineConfigFieldsFromBody(body) {
			if k == "fields" {
				continue
			}
			fields[k] = v
		}
	}
	if err := a.validateMachineConfigFields(ctx, provider, fields); err != nil {
		writeError(c, err)
		return
	}
	record["fields"] = fields
	record["updatedAt"] = nowRFC()
	if err := a.update(ctx, "provisioning_machine_configs", id, text(record["name"]), record); err != nil {
		writeError(c, err)
		return
	}
	response.OK(c, machineConfigView(record))
}

func (a *provisioningApp) machineConfigInUse(ctx context.Context, provider, name string) (string, bool) {
	clusters, err := a.listRows(ctx, "provisioning_clusters", "")
	if err != nil {
		return "", false
	}
	for _, cluster := range clusters {
		rke := mapMap(cluster, "rkeConfig")
		for _, item := range mapList(rke, "machinePools") {
			pool := asMap(item)
			configName := text(pool["machineConfigName"])
			if configName == "" {
				configName = text(pool["machineConfig"])
			}
			poolProvider := strings.ToLower(text(pool["provider"]))
			if configName == name && (poolProvider == "" || poolProvider == provider) {
				return text(cluster["name"]), true
			}
		}
	}
	return "", false
}

func (a *provisioningApp) deleteMachineConfig(ctx context.Context, c *app.RequestContext) {
	provider, err := normalizeProvider(string(c.Param("provider")))
	if err != nil {
		writeError(c, err)
		return
	}
	id, record, err := a.findMachineConfig(ctx, provider, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	if err := requireAdminOrCreator(c, record); err != nil {
		writeError(c, err)
		return
	}
	if cluster, used := a.machineConfigInUse(ctx, provider, text(record["name"])); used {
		writeError(c, errConflict("机器配置被集群 %s 的机器池引用，不能删除", cluster))
		return
	}
	if err := a.deleteRow(ctx, "provisioning_machine_configs", id); err != nil {
		writeError(c, err)
		return
	}
	response.OK(c, map[string]any{"deleted": true, "_id": id})
}

var _ = http.StatusOK
