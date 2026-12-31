package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/response"
)

const (
	psaTemplateTable = "cluster_psa_templates"
	psaEnforceLabel  = "pod-security.kubernetes.io/enforce"
	psaAuditLabel    = "pod-security.kubernetes.io/audit"
	psaWarnLabel     = "pod-security.kubernetes.io/warn"
)

var psaLevels = map[string]bool{"privileged": true, "baseline": true, "restricted": true}

var clusterDB *sql.DB

func cloneMap(in map[string]any) map[string]any {
	out := map[string]any{}
	raw, err := json.Marshal(in)
	if err != nil {
		return out
	}
	_ = json.Unmarshal(raw, &out)
	return out
}

func psaTemplateResource() *crud.Resource {
	return &crud.Resource{
		Name:           "psa-templates",
		Table:          psaTemplateTable,
		NameField:      "name",
		Search:         []string{"name", "description"},
		Filter:         []string{"builtin"},
		Sort:           []string{"name", "builtin"},
		IdentityFields: []string{"name"},
		ValidateCreate: func(ctx context.Context, conn *sql.DB, body map[string]any) error {
			return validatePSATemplateBody(body)
		},
		ValidateUpdate: func(ctx context.Context, conn *sql.DB, id uint64, current, body map[string]any) error {
			merged := cloneMap(current)
			for k, v := range body {
				merged[k] = v
			}
			return validatePSATemplateBody(merged)
		},
		BeforeUpdate: func(ctx context.Context, id uint64, current, body map[string]any) error {
			if builtin, _ := current["builtin"].(bool); builtin {
				return fmt.Errorf("内置 PSA 模板不可修改")
			}
			return nil
		},
		BeforeDelete: func(ctx context.Context, current map[string]any) error {
			if builtin, _ := current["builtin"].(bool); builtin {
				return fmt.Errorf("内置 PSA 模板不可删除")
			}
			name := crud.TextField(current, "name")
			var count int
			if err := clusterDB.QueryRowContext(ctx,
				"SELECT COUNT(*) FROM `cluster_clusters` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.defaultPodSecurityAdmissionConfigurationTemplateName')) = ?", name,
			).Scan(&count); err != nil {
				return err
			}
			if count > 0 {
				return &crud.ConflictError{Message: fmt.Sprintf("PSA 模板 %s 正被 %d 个集群引用，不能删除", name, count)}
			}
			return nil
		},
	}
}

func validatePSATemplateBody(body map[string]any) error {
	if strings.TrimSpace(crud.TextField(body, "name")) == "" {
		return fmt.Errorf("缺少模板名称")
	}
	config, ok := body["configuration"].(map[string]any)
	if !ok || config == nil {
		return fmt.Errorf("configuration 必填")
	}
	defaults, ok := config["defaults"].(map[string]any)
	if !ok || defaults == nil {
		return fmt.Errorf("configuration.defaults 必填")
	}
	enforce := strings.TrimSpace(fmt.Sprint(defaults["enforce"]))
	if enforce == "" || enforce == "<nil>" {
		return fmt.Errorf("configuration.defaults.enforce 必填")
	}
	for _, key := range []string{"enforce", "audit", "warn"} {
		value := strings.TrimSpace(fmt.Sprint(defaults[key]))
		if value == "" || value == "<nil>" {
			continue
		}
		if !psaLevels[value] {
			return fmt.Errorf("%s 必须是 privileged、baseline 或 restricted", key)
		}
	}
	for _, key := range []string{"enforceVersion", "auditVersion", "warnVersion"} {
		value := strings.TrimSpace(fmt.Sprint(defaults[key]))
		if value == "" || value == "<nil>" {
			continue
		}
		if value != "latest" && !strings.HasPrefix(value, "v1.") {
			return fmt.Errorf("%s 必须是 latest 或 v1.x", key)
		}
	}
	if exemptions, exists := config["exemptions"]; exists && exemptions != nil {
		obj, ok := exemptions.(map[string]any)
		if !ok {
			return fmt.Errorf("configuration.exemptions 必须是对象")
		}
		for _, key := range []string{"usernames", "namespaces", "runtimeClasses"} {
			if raw, exists := obj[key]; exists && raw != nil {
				if _, ok := raw.([]any); !ok {
					if _, ok := raw.([]string); !ok {
						return fmt.Errorf("configuration.exemptions.%s 必须是字符串数组", key)
					}
				}
			}
		}
	}
	return nil
}

func psaTemplateLabels(config map[string]any) map[string]string {
	labels := map[string]string{}
	defaults, _ := config["defaults"].(map[string]any)
	if defaults == nil {
		return labels
	}
	for _, item := range []struct{ levelKey, versionKey, prefix string }{
		{"enforce", "enforceVersion", psaEnforceLabel},
		{"audit", "auditVersion", psaAuditLabel},
		{"warn", "warnVersion", psaWarnLabel},
	} {
		level := strings.TrimSpace(fmt.Sprint(defaults[item.levelKey]))
		if level == "" || level == "<nil>" {
			continue
		}
		labels[item.prefix] = level
		version := strings.TrimSpace(fmt.Sprint(defaults[item.versionKey]))
		if version == "" || version == "<nil>" {
			version = "latest"
		}
		labels[item.prefix+"-version"] = version
	}
	return labels
}

func builtinPSATemplates() []map[string]any {
	return []map[string]any{
		{
			"name": "kcloude-privileged", "description": "允许特权配置（Rancher privileged 等价）", "builtin": true,
			"configuration": map[string]any{
				"defaults": map[string]any{
					"enforce": "privileged", "enforceVersion": "latest",
					"audit": "privileged", "auditVersion": "latest",
					"warn": "privileged", "warnVersion": "latest",
				},
				"exemptions": map[string]any{"usernames": []any{}, "namespaces": []any{}, "runtimeClasses": []any{}},
			},
		},
		{
			"name": "kcloude-restricted", "description": "限制为最小权限（Rancher restricted 等价）", "builtin": true,
			"configuration": map[string]any{
				"defaults": map[string]any{
					"enforce": "restricted", "enforceVersion": "latest",
					"audit": "restricted", "auditVersion": "latest",
					"warn": "restricted", "warnVersion": "latest",
				},
				"exemptions": map[string]any{"usernames": []any{}, "namespaces": []any{}, "runtimeClasses": []any{}},
			},
		},
	}
}

func ensureBuiltinPSATemplates(ctx context.Context, conn *sql.DB) error {
	for _, item := range builtinPSATemplates() {
		name := crud.TextField(item, "name")
		var count int
		if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM `"+psaTemplateTable+"` WHERE name = ?", name).Scan(&count); err != nil {
			return err
		}
		if count > 0 {
			continue
		}
		raw, err := json.Marshal(item)
		if err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, "INSERT INTO `"+psaTemplateTable+"` (name, data) VALUES (?, ?)", name, raw); err != nil {
			return err
		}
	}
	return nil
}

func loadPSATemplate(ctx context.Context, conn *sql.DB, name string) (map[string]any, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, sql.ErrNoRows
	}
	var raw []byte
	if err := conn.QueryRowContext(ctx, "SELECT data FROM `"+psaTemplateTable+"` WHERE name = ? ORDER BY id LIMIT 1", name).Scan(&raw); err != nil {
		return nil, err
	}
	data := map[string]any{}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	return data, nil
}

func clusterDefaultPSATemplateName(cluster map[string]any) string {
	return strings.TrimSpace(targetName(cluster["defaultPodSecurityAdmissionConfigurationTemplateName"]))
}

func validateClusterPSATemplateReference(ctx context.Context, conn *sql.DB, body map[string]any) error {
	raw, exists := body["defaultPodSecurityAdmissionConfigurationTemplateName"]
	if !exists || raw == nil {
		return nil
	}
	name := strings.TrimSpace(fmt.Sprint(raw))
	if name == "" || name == "<nil>" {
		return nil
	}
	if _, err := loadPSATemplate(ctx, conn, name); err != nil {
		return fmt.Errorf("PSA 模板 %s 不存在", name)
	}
	return nil
}

func isPSAExcludedNamespace(name string) bool {
	name = strings.TrimSpace(name)
	for _, prefix := range []string{"kube-", "cattle-", "cis-", "kcloude-"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return name == "security-scan"
}

func hasPSALabels(labels map[string]string) bool {
	for _, key := range []string{psaEnforceLabel, psaAuditLabel, psaWarnLabel} {
		if strings.TrimSpace(labels[key]) != "" {
			return true
		}
	}
	return false
}

func applyPSALabelsToNamespace(ctx context.Context, cluster, namespace string, labels map[string]string) error {
	if len(labels) == 0 {
		return nil
	}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return err
	}
	ns, err := clients.Kube.CoreV1().Namespaces().Get(ctx, namespace, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if ns.Labels == nil {
		ns.Labels = map[string]string{}
	}
	changed := false
	for key, value := range labels {
		if ns.Labels[key] != value {
			ns.Labels[key] = value
			changed = true
		}
	}
	if !changed {
		return nil
	}
	_, err = clients.Kube.CoreV1().Namespaces().Update(ctx, ns, metav1.UpdateOptions{})
	return err
}

func applyClusterPSADefaultToNamespace(ctx context.Context, conn *sql.DB, cluster, namespace string) error {
	if isPSAExcludedNamespace(namespace) {
		return nil
	}
	_, record, err := loadClusterRecordByName(ctx, conn, cluster)
	if err != nil {
		return err
	}
	templateName := clusterDefaultPSATemplateName(record)
	if templateName == "" {
		return nil
	}
	template, err := loadPSATemplate(ctx, conn, templateName)
	if err != nil {
		return fmt.Errorf("PSA 模板 %s 不存在", templateName)
	}
	config, _ := template["configuration"].(map[string]any)
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return err
	}
	ns, err := clients.Kube.CoreV1().Namespaces().Get(ctx, namespace, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if hasPSALabels(ns.Labels) {
		return nil
	}
	return applyPSALabelsToNamespace(ctx, cluster, namespace, psaTemplateLabels(config))
}

func reconcileClusterPSALabels(ctx context.Context, conn *sql.DB) {
	rows, err := conn.QueryContext(ctx, "SELECT data FROM `cluster_clusters`")
	if err != nil {
		return
	}
	type item struct {
		name     string
		template string
	}
	items := make([]item, 0)
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			continue
		}
		data := map[string]any{}
		if json.Unmarshal(raw, &data) != nil {
			continue
		}
		name := targetName(data["name"])
		templateName := clusterDefaultPSATemplateName(data)
		if name != "" && templateName != "" {
			items = append(items, item{name: name, template: templateName})
		}
	}
	_ = rows.Close()
	for _, it := range items {
		if ctx.Err() != nil {
			return
		}
		template, err := loadPSATemplate(ctx, conn, it.template)
		if err != nil {
			continue
		}
		config, _ := template["configuration"].(map[string]any)
		labels := psaTemplateLabels(config)
		if len(labels) == 0 {
			continue
		}
		clients, err := kubeclient.ClientsForCluster(ctx, it.name)
		if err != nil {
			continue
		}
		namespaces, err := clients.Kube.CoreV1().Namespaces().List(ctx, metav1.ListOptions{})
		if err != nil {
			continue
		}
		for i := range namespaces.Items {
			ns := &namespaces.Items[i]
			if isPSAExcludedNamespace(ns.Name) || hasPSALabels(ns.Labels) {
				continue
			}
			if ns.Labels == nil {
				ns.Labels = map[string]string{}
			}
			changed := false
			for key, value := range labels {
				if ns.Labels[key] != value {
					ns.Labels[key] = value
					changed = true
				}
			}
			if !changed {
				continue
			}
			if _, err := clients.Kube.CoreV1().Namespaces().Update(ctx, ns, metav1.UpdateOptions{}); err != nil {
				logger.Printf("[cluster] 为命名空间 %s/%s 补齐 PSA 标签失败: %v", it.name, ns.Name, err)
			}
		}
	}
}

func startPSAReconcileLoop(conn *sql.DB) {
	go func() {
		reconcileClusterPSALabels(context.Background(), conn)
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			reconcileClusterPSALabels(ctx, conn)
			cancel()
		}
	}()
}

func registerPSAInternalRoutes(h *server.Hertz, conn *sql.DB) {
	h.GET("/internal/psa-templates/:name", func(ctx context.Context, c *app.RequestContext) {
		name := strings.TrimSpace(string(c.Param("name")))
		template, err := loadPSATemplate(ctx, conn, name)
		if err == sql.ErrNoRows {
			response.Fail(c, http.StatusNotFound, "PSA 模板不存在")
			return
		}
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取 PSA 模板失败")
			return
		}
		response.OK(c, template)
	})
	h.POST("/internal/psa/apply-namespace", func(ctx context.Context, c *app.RequestContext) {
		body := map[string]any{}
		if raw, err := c.Body(); err != nil || json.Unmarshal(raw, &body) != nil {
			response.Fail(c, http.StatusBadRequest, "请求体必须是 JSON 对象")
			return
		}
		cluster := strings.TrimSpace(targetName(body["cluster"]))
		namespace := strings.TrimSpace(targetName(body["namespace"]))
		if cluster == "" || namespace == "" {
			response.Fail(c, http.StatusBadRequest, "缺少 cluster 或 namespace")
			return
		}
		if err := applyClusterPSADefaultToNamespace(ctx, conn, cluster, namespace); err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		response.OK(c, map[string]any{"cluster": cluster, "namespace": namespace, "applied": true})
	})
}

func psaNamespaceLabelsFromBody(body map[string]any) (map[string]string, error) {
	labels := map[string]string{}
	for _, item := range []struct{ key, label string }{
		{"enforce", psaEnforceLabel}, {"audit", psaAuditLabel}, {"warn", psaWarnLabel},
	} {
		level := strings.TrimSpace(fmt.Sprint(body[item.key]))
		if level == "" || level == "<nil>" {
			continue
		}
		if !psaLevels[level] {
			return nil, fmt.Errorf("%s 必须是 privileged、baseline 或 restricted", item.key)
		}
		labels[item.label] = level
		versionKey := item.key + "Version"
		version := strings.TrimSpace(fmt.Sprint(body[versionKey]))
		if version == "" || version == "<nil>" {
			version = "latest"
		}
		if version != "latest" && !strings.HasPrefix(version, "v1.") {
			return nil, fmt.Errorf("%s 必须是 latest 或 v1.x", versionKey)
		}
		labels[item.label+"-version"] = version
	}
	if len(labels) == 0 {
		return nil, fmt.Errorf("至少需要设置 enforce、audit 或 warn 之一")
	}
	return labels, nil
}

func namespacePSALabels(ctx context.Context, cluster, namespace string) (map[string]string, error) {
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return nil, err
	}
	ns, err := clients.Kube.CoreV1().Namespaces().Get(ctx, namespace, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, key := range []string{psaEnforceLabel, psaEnforceLabel + "-version", psaAuditLabel, psaAuditLabel + "-version", psaWarnLabel, psaWarnLabel + "-version"} {
		if value := ns.Labels[key]; value != "" {
			out[key] = value
		}
	}
	return out, nil
}
