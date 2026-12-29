package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/response"
)

type featureDefinition struct {
	Name           string
	Description    string
	Default        bool
	Locked         bool
	Dynamic        bool
	Classification string
	DependsOn      []string
}

func featureDefinitions() []featureDefinition {
	return []featureDefinition{
		{Name: "unsupported-storage-drivers", Description: "允许不支持的存储驱动", Default: false, Dynamic: true, Classification: "dynamic"},
		{Name: "istio-virtual-service-ui", Description: "Istio VirtualService UI", Default: false, Dynamic: true, Classification: "dynamic"},
		{Name: "cluster-agent-scheduling-customization", Description: "自定义集群 Agent 调度", Default: false, Dynamic: true, Classification: "dynamic"},
		{Name: "aggregatedroletemplates", Description: "聚合 RoleTemplate", Default: false, Dynamic: true, Classification: "dynamic"},
		{Name: "provisioningv2-fleet-workspace-back-population", Description: "Fleet Workspace 回填", Default: false, Dynamic: true, Classification: "dynamic", DependsOn: []string{"provisioningv2"}},
		{Name: "token-hashing", Description: "Token 哈希存储（始终开启）", Default: true, Locked: true, Dynamic: true, Classification: "dynamic"},
		{Name: "fleet", Description: "Fleet 功能", Default: true, Dynamic: false, Classification: "startup"},
		{Name: "continuous-delivery", Description: "持续交付", Default: false, Dynamic: false, Classification: "startup", DependsOn: []string{"fleet"}},
		{Name: "managed-system-upgrade-controller", Description: "自动安装 system-upgrade-controller", Default: true, Dynamic: false, Classification: "startup"},
		{Name: "rke2", Description: "RKE2 供给", Default: false, Dynamic: false, Classification: "startup", DependsOn: []string{"provisioningv2"}},
		{Name: "provisioningv2", Description: "Provisioning v2", Default: false, Dynamic: false, Classification: "startup"},
		{Name: "provisioningv2-etcd-snapshot-back-population", Description: "Provisioning v2 Etcd 快照回填", Default: false, Dynamic: false, Classification: "startup", DependsOn: []string{"provisioningv2"}},
		{Name: "multi-cluster-management", Description: "多集群管理（核心能力）", Default: true, Locked: true, Dynamic: false, Classification: "core"},
		{Name: "auth", Description: "认证（核心能力）", Default: true, Locked: true, Dynamic: false, Classification: "core"},
		{Name: "imperative-api-extension", Description: "Rancher 内部机制，不纳入", Default: false, Locked: true, Dynamic: false, Classification: "not-applicable"},
		{Name: "clean-stale-secrets", Description: "Rancher 内部机制，不纳入", Default: false, Locked: true, Dynamic: false, Classification: "not-applicable"},
		{Name: "legacy", Description: "v2.11 无消费方，不纳入", Default: false, Locked: true, Dynamic: false, Classification: "not-applicable"},
		{Name: "mcm-agent", Description: "Rancher 内部机制，不纳入", Default: false, Locked: true, Dynamic: false, Classification: "not-applicable"},
		{Name: "embedded-cluster-api", Description: "无对应物，不纳入", Default: false, Locked: true, Dynamic: false, Classification: "not-applicable"},
		{Name: "harvester", Description: "Harvester 不纳入", Default: false, Locked: true, Dynamic: false, Classification: "not-applicable"},
		{Name: "harvester-baremetal-container-workload", Description: "Harvester 不纳入", Default: false, Locked: true, Dynamic: false, Classification: "not-applicable"},
		{Name: "rke1", Description: "RKE1 不纳入", Default: false, Locked: true, Dynamic: false, Classification: "not-applicable"},
		{Name: "rke1-ui", Description: "RKE1 UI 不纳入", Default: false, Locked: true, Dynamic: false, Classification: "not-applicable"},
		{Name: "rke2-ui", Description: "RKE2 UI 不纳入", Default: false, Locked: true, Dynamic: false, Classification: "not-applicable"},
		{Name: "uiextension", Description: "UI 扩展不纳入", Default: false, Locked: true, Dynamic: false, Classification: "not-applicable"},
		{Name: "ui-sql-cache", Description: "UI SQL 缓存不纳入", Default: false, Locked: true, Dynamic: false, Classification: "not-applicable"},
	}
}

func findFeatureDefinition(name string) (featureDefinition, bool) {
	for _, def := range featureDefinitions() {
		if def.Name == name {
			return def, true
		}
	}
	return featureDefinition{}, false
}

func ensureFeatureTable(ctx context.Context, conn *sql.DB) error {
	ddl := "CREATE TABLE IF NOT EXISTS `system_features` (" +
		"id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT," +
		"name VARCHAR(128) NOT NULL DEFAULT ''," +
		"data JSON NOT NULL," +
		"created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP," +
		"updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP," +
		"PRIMARY KEY (id)," +
		"UNIQUE KEY uniq_feature_name (name)" +
		") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci"
	if _, err := conn.ExecContext(ctx, ddl); err != nil {
		return err
	}
	for _, def := range featureDefinitions() {
		var count int
		if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM `system_features` WHERE name = ?", def.Name).Scan(&count); err != nil {
			return err
		}
		if count > 0 {
			continue
		}
		record := map[string]any{
			"name": def.Name, "value": def.Default, "default": def.Default,
			"locked": def.Locked, "dynamic": def.Dynamic, "classification": def.Classification,
			"description": def.Description, "updatedAt": crud.Now(),
		}
		raw, _ := json.Marshal(record)
		if _, err := conn.ExecContext(ctx, "INSERT INTO `system_features` (name, data) VALUES (?, ?)", def.Name, raw); err != nil {
			return err
		}
	}
	return nil
}

func loadFeatureRecords(ctx context.Context, conn *sql.DB) (map[string]map[string]any, error) {
	rows, err := conn.QueryContext(ctx, "SELECT data FROM `system_features` ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]any{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			continue
		}
		record := map[string]any{}
		if json.Unmarshal(raw, &record) != nil {
			continue
		}
		if name := valueString(record["name"]); name != "" {
			out[name] = record
		}
	}
	return out, rows.Err()
}

func featureRecordView(def featureDefinition, record map[string]any) map[string]any {
	value := def.Default
	if record != nil {
		if v, ok := record["value"].(bool); ok {
			value = v
		}
	}
	return map[string]any{
		"name": def.Name, "value": value, "default": def.Default, "locked": def.Locked,
		"dynamic": def.Dynamic, "classification": def.Classification, "description": def.Description,
	}
}

func featureValue(ctx context.Context, conn *sql.DB, name string) bool {
	def, ok := findFeatureDefinition(name)
	if !ok {
		return false
	}
	var raw []byte
	if err := conn.QueryRowContext(ctx, "SELECT data FROM `system_features` WHERE name = ?", name).Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return def.Default
		}
		return def.Default
	}
	record := map[string]any{}
	if json.Unmarshal(raw, &record) != nil {
		return def.Default
	}
	if value, ok := record["value"].(bool); ok {
		return value
	}
	return def.Default
}

func updateFeature(ctx context.Context, conn *sql.DB, name string, value bool, invalidate func(context.Context)) (map[string]any, int, string) {
	def, ok := findFeatureDefinition(name)
	if !ok {
		return nil, http.StatusNotFound, "Feature 不存在"
	}
	if def.Locked {
		return nil, http.StatusConflict, "Feature " + name + " 已锁定，不能修改"
	}
	records, err := loadFeatureRecords(ctx, conn)
	if err != nil {
		return nil, http.StatusInternalServerError, "读取 Feature 失败"
	}
	for _, dep := range def.DependsOn {
		if value && !featureEnabledFromRecords(dep, records) {
			return nil, http.StatusPreconditionFailed, "启用 " + name + " 需要先启用依赖 Feature " + dep
		}
	}
	if !value {
		for _, other := range featureDefinitions() {
			for _, dep := range other.DependsOn {
				if dep == name && featureEnabledFromRecords(other.Name, records) {
					return nil, http.StatusConflict, "Feature " + other.Name + " 依赖 " + name + "，请先关闭 " + other.Name
				}
			}
		}
	}
	record := records[name]
	if record == nil {
		record = map[string]any{"name": name}
	}
	oldValue := featureEnabledFromRecords(name, records)
	record["name"] = name
	record["value"] = value
	record["default"] = def.Default
	record["locked"] = def.Locked
	record["dynamic"] = def.Dynamic
	record["classification"] = def.Classification
	record["description"] = def.Description
	record["updatedAt"] = crud.Now()
	raw, _ := json.Marshal(record)
	if _, err := conn.ExecContext(ctx, "INSERT INTO `system_features` (name, data) VALUES (?, ?) ON DUPLICATE KEY UPDATE data = VALUES(data)", name, raw); err != nil {
		return nil, http.StatusInternalServerError, "保存 Feature 失败"
	}
	if name == "provisioningv2-fleet-workspace-back-population" {
		if err := writeSetting(ctx, conn, name, "provisioning", value); err != nil {
			logger.Printf("[system] 同步 Feature 设置 %s 失败: %v", name, err)
		}
	}
	if invalidate != nil {
		invalidate(ctx)
	}
	view := featureRecordView(def, record)
	view["restartRequired"] = !def.Dynamic && oldValue != value
	return view, 0, ""
}

func featureEnabledFromRecords(name string, records map[string]map[string]any) bool {
	def, ok := findFeatureDefinition(name)
	if !ok {
		return false
	}
	if record := records[name]; record != nil {
		if value, ok := record["value"].(bool); ok {
			return value
		}
	}
	return def.Default
}

func featuresHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		records, err := loadFeatureRecords(ctx, conn)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取 Feature 失败")
			return
		}
		items := make([]map[string]any, 0)
		for _, def := range featureDefinitions() {
			items = append(items, featureRecordView(def, records[def.Name]))
		}
		response.OK(c, map[string]any{"items": items, "total": len(items)})
	}
}

func featureGetHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		name := strings.TrimSpace(string(c.Param("name")))
		def, ok := findFeatureDefinition(name)
		if !ok {
			response.Fail(c, http.StatusNotFound, "Feature 不存在")
			return
		}
		records, err := loadFeatureRecords(ctx, conn)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取 Feature 失败")
			return
		}
		response.OK(c, featureRecordView(def, records[name]))
	}
}

func featurePutHandler(conn *sql.DB, invalidate func(context.Context)) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		name := strings.TrimSpace(string(c.Param("name")))
		body, err := decodeBody(c)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		value, ok := body["value"].(bool)
		if !ok {
			response.Fail(c, http.StatusBadRequest, "value 必须是布尔值")
			return
		}
		view, status, message := updateFeature(ctx, conn, name, value, invalidate)
		if status != 0 {
			response.Fail(c, status, message)
			return
		}
		response.OK(c, view)
	}
}

func featureInternalHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		name := strings.TrimSpace(string(c.Query("name")))
		if name != "" {
			def, ok := findFeatureDefinition(name)
			if !ok {
				response.Fail(c, http.StatusNotFound, "Feature 不存在")
				return
			}
			response.OK(c, map[string]any{"name": name, "value": featureValue(ctx, conn, name), "definition": def})
			return
		}
		records, err := loadFeatureRecords(ctx, conn)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取 Feature 失败")
			return
		}
		values := map[string]bool{}
		for _, def := range featureDefinitions() {
			values[def.Name] = featureEnabledFromRecords(def.Name, records)
		}
		response.OK(c, values)
	}
}

func syncFeatureSetting(ctx context.Context, conn *sql.DB, name string, value bool) error {
	if name != "provisioningv2-fleet-workspace-back-population" {
		return nil
	}
	return writeSetting(ctx, conn, name, "provisioning", value)
}

var _ = fmt.Sprintf
