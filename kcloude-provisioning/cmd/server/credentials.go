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

func (a *provisioningApp) validateCredentialFields(ctx context.Context, providerType string, data map[string]any) error {
	providerType = strings.ToLower(strings.TrimSpace(providerType))
	if providerType == "" {
		return errUnprocessable("缺少 providerType")
	}
	if len(data) == 0 {
		return errUnprocessable("凭据数据不能为空")
	}
	required := credentialRequiredFields(providerType)
	if len(required) == 0 {
		return nil
	}
	schemaByName := map[string]map[string]any{}
	if driver, err := a.driverRecordByName(ctx, providerType); err == nil {
		for _, item := range asList(driver["schema"]) {
			field := asMap(item)
			if name := text(field["name"]); name != "" {
				schemaByName[name] = field
			}
		}
	}
	for _, name := range required {
		value, exists := data[name]
		if !exists || value == nil || strings.TrimSpace(fmt.Sprint(value)) == "" {
			return errUnprocessable("缺少凭据字段 %s", name)
		}
		if field := schemaByName[name]; field != nil {
			if err := validateSchemaValue(field, value); err != nil {
				return errUnprocessable("%s", err.Error())
			}
		}
	}
	return nil
}

func validateSchemaValue(field map[string]any, value any) error {
	name := text(field["name"])
	fieldType := strings.ToLower(text(field["type"]))
	switch fieldType {
	case "int", "integer", "number":
		switch v := value.(type) {
		case float64:
			if v < 0 {
				return fmt.Errorf("%s 不能为负数", name)
			}
		case int:
			if v < 0 {
				return fmt.Errorf("%s 不能为负数", name)
			}
		case string:
			if !isDigits(strings.TrimSpace(v)) {
				return fmt.Errorf("%s 必须是整数", name)
			}
		default:
			return fmt.Errorf("%s 必须是整数", name)
		}
	case "bool", "boolean":
		if _, ok := value.(bool); !ok {
			return fmt.Errorf("%s 必须是布尔值", name)
		}
	case "select":
		options := mapStrings(field, "options")
		if len(options) > 0 {
			textValue := text(value)
			found := false
			for _, option := range options {
				if option == textValue {
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("%s 的值不在允许选项中", name)
			}
		}
	}
	return nil
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func (a *provisioningApp) credentialView(record map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range record {
		if k == "encryptedData" || k == "tokenEnc" {
			continue
		}
		out[k] = v
	}
	data := map[string]any{}
	if enc := text(record["encryptedData"]); enc != "" {
		if plain, err := decryptCredentialData(enc); err == nil {
			data = plain
		}
	}
	out["data"] = maskCredentialData(data)
	if keys, ok := record["dataKeys"]; ok {
		out["dataKeys"] = keys
	} else {
		keys := make([]string, 0, len(data))
		for k := range data {
			keys = append(keys, k)
		}
		out["dataKeys"] = keys
	}
	return out
}

func (a *provisioningApp) credentialRecordByRef(ctx context.Context, ref string) (uint64, map[string]any, error) {
	if id := asUint64(ref); id > 0 {
		data, err := a.loadByID(ctx, "provisioning_cloud_credentials", id)
		return id, data, err
	}
	id, data, err := a.loadByName(ctx, "provisioning_cloud_credentials", strings.TrimSpace(ref))
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, errNotFound("云凭据不存在")
	}
	return id, data, err
}

func (a *provisioningApp) listCloudCredentials(ctx context.Context, c *app.RequestContext) {
	rows, err := a.listRows(ctx, "provisioning_cloud_credentials", "")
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
		items = append(items, a.credentialView(row))
	}
	response.List(c, items, int64(len(items)), 1, max(1, len(items)))
}

func (a *provisioningApp) createCloudCredential(ctx context.Context, c *app.RequestContext) {
	body, err := decodeBody(c)
	if err != nil {
		writeError(c, err)
		return
	}
	name := strings.TrimSpace(text(body["name"]))
	if name == "" {
		writeError(c, errUnprocessable("凭据名称不能为空"))
		return
	}
	if !driverNamePattern.MatchString(name) {
		writeError(c, errUnprocessable("凭据名称必须为小写字母、数字或连字符"))
		return
	}
	providerType := strings.ToLower(strings.TrimSpace(text(body["providerType"])))
	data := mapMap(body, "data")
	if err := a.validateCredentialFields(ctx, providerType, data); err != nil {
		writeError(c, err)
		return
	}
	if _, _, err := a.loadByName(ctx, "provisioning_cloud_credentials", name); err == nil {
		writeError(c, errConflict("云凭据 %s 已存在", name))
		return
	}
	enc, keys, err := encryptCredentialData(data)
	if err != nil {
		writeError(c, errBadRequest("加密凭据失败: %v", err))
		return
	}
	actor := requestActor(c)
	if actor == "" {
		actor = "system"
	}
	record := map[string]any{
		"name": name, "description": text(body["description"]), "providerType": providerType,
		"creator": actor, "encryptedData": enc, "dataKeys": keys,
		"createdAt": nowRFC(), "updatedAt": nowRFC(),
	}
	id, err := a.insert(ctx, "provisioning_cloud_credentials", name, record)
	if err != nil {
		writeError(c, err)
		return
	}
	record["_id"] = id
	a.writeAudit(ctx, c, "创建云凭据", "provisioning/cloud-credentials", "", name)
	response.Created(c, a.credentialView(record))
}

func (a *provisioningApp) getCloudCredential(ctx context.Context, c *app.RequestContext) {
	_, record, err := a.credentialRecordByRef(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	if err := requireAdminOrCreator(c, record); err != nil {
		writeError(c, err)
		return
	}
	response.OK(c, a.credentialView(record))
}

func (a *provisioningApp) updateCloudCredential(ctx context.Context, c *app.RequestContext) {
	id, record, err := a.credentialRecordByRef(ctx, string(c.Param("id")))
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
	if provider := strings.ToLower(strings.TrimSpace(text(body["providerType"]))); provider != "" && provider != text(record["providerType"]) {
		writeError(c, errUnprocessable("providerType 创建后不可修改"))
		return
	}
	if name := strings.TrimSpace(text(body["name"])); name != "" && name != text(record["name"]) {
		writeError(c, errUnprocessable("凭据名称创建后不可修改"))
		return
	}
	if _, has := body["description"]; has {
		record["description"] = text(body["description"])
	}
	if rawData, has := body["data"]; has {
		data := asMap(rawData)
		if err := a.validateCredentialFields(ctx, text(record["providerType"]), data); err != nil {
			writeError(c, err)
			return
		}
		enc, keys, err := encryptCredentialData(data)
		if err != nil {
			writeError(c, errBadRequest("加密凭据失败: %v", err))
			return
		}
		record["encryptedData"] = enc
		record["dataKeys"] = keys
	}
	record["updatedAt"] = nowRFC()
	if err := a.update(ctx, "provisioning_cloud_credentials", id, text(record["name"]), record); err != nil {
		writeError(c, err)
		return
	}
	a.writeAudit(ctx, c, "更新云凭据", "provisioning/cloud-credentials", "", text(record["name"]))
	response.OK(c, a.credentialView(record))
}

func (a *provisioningApp) credentialInUse(ctx context.Context, name string) (string, bool) {
	clusters, err := a.listRows(ctx, "provisioning_clusters", "")
	if err != nil {
		return "", false
	}
	for _, cluster := range clusters {
		if text(cluster["cloudCredentialName"]) == name || text(mapMap(cluster, "spec")["cloudCredentialName"]) == name {
			return text(cluster["name"]), true
		}
		rke := mapMap(cluster, "rkeConfig")
		for _, item := range mapList(rke, "machinePools") {
			pool := asMap(item)
			if text(pool["cloudCredentialName"]) == name {
				return text(cluster["name"]), true
			}
		}
	}
	return "", false
}

func (a *provisioningApp) deleteCloudCredential(ctx context.Context, c *app.RequestContext) {
	id, record, err := a.credentialRecordByRef(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	if err := requireAdminOrCreator(c, record); err != nil {
		writeError(c, err)
		return
	}
	if cluster, used := a.credentialInUse(ctx, text(record["name"])); used {
		writeError(c, errConflict("云凭据被集群 %s 的机器池引用，不能删除", cluster))
		return
	}
	if err := a.deleteRow(ctx, "provisioning_cloud_credentials", id); err != nil {
		writeError(c, err)
		return
	}
	a.writeAudit(ctx, c, "删除云凭据", "provisioning/cloud-credentials", "", text(record["name"]))
	response.OK(c, map[string]any{"deleted": true, "_id": id})
}

var _ = http.StatusOK
