package main

import (
	"fmt"
	"strings"

	"helm.sh/helm/v3/pkg/release"
)

// stackOverridesKey 是写入 Helm values 的保留键，记录用户在平台默认值之上覆盖的 chart 值。
// 升级 chart 时从这里继承，保证平台默认值更新不会冲掉用户配置。
const stackOverridesKey = "kcloude"

// stackValueOverrides 是每个 chart 允许用户覆盖的值（点路径键）。
// 目前只开放集群级默认通知：Alertmanager 的根路由与接收器，对应 Rancher 安装表单中的 Alertmanager 配置。
var stackValueOverrides = map[string][]string{
	"rancher-monitoring": {"alertmanager.config"},
}

func stackOverridesAllowed(releaseName, key string) bool {
	for _, allowed := range stackValueOverrides[releaseName] {
		if allowed == key {
			return true
		}
	}
	return false
}

// sanitizeStackOverrides 校验用户覆盖值，出现 chart 不支持的键时返回错误。
func sanitizeStackOverrides(releaseName string, overrides map[string]any) error {
	for key, value := range overrides {
		key = strings.TrimSpace(key)
		if !stackOverridesAllowed(releaseName, key) {
			return fmt.Errorf("chart %s 不支持覆盖配置项 %s", releaseName, key)
		}
		if strings.TrimSpace(fmt.Sprint(value)) == "" {
			return fmt.Errorf("配置项 %s 不能为空", key)
		}
	}
	return nil
}

// stackValuesFor 返回 chart 的完整 values：平台默认值 + 用户覆盖值，并记录覆盖值以便升级时继承。
func stackValuesFor(releaseName, cluster string, overrides map[string]any) (map[string]any, error) {
	var values map[string]any
	switch releaseName {
	case "rancher-monitoring":
		values = monitoringChartValues()
		applyGrafanaEntrance(values, cluster)
	case "rancher-logging":
		values = loggingChartValues()
	case "rancher-alerting-drivers":
		// 默认启用两个驱动，页面按需选用预设地址。
		values = map[string]any{
			"prom2teams": map[string]any{"enabled": true},
			"sachet":     map[string]any{"enabled": true},
		}
		// 该 chart 与 Monitoring 一样带有 patch-sa hook，沿用同一套 kubectl 镜像覆盖。
		applyKubectlHookImageOverride(values)
	default:
		values = map[string]any{}
	}
	if err := sanitizeStackOverrides(releaseName, overrides); err != nil {
		return nil, err
	}
	applied := map[string]any{}
	for key, value := range overrides {
		if !setValuePath(values, key, value) {
			return nil, fmt.Errorf("配置项 %s 无法写入 chart %s 的 values", key, releaseName)
		}
		applied[key] = value
	}
	if len(applied) > 0 {
		values[stackOverridesKey] = map[string]any{"overrides": applied}
	}
	return values, nil
}

// stackOverridesFromRelease 读取已有 release 中记录的用户覆盖值。
func stackOverridesFromRelease(rel *release.Release) map[string]any {
	overrides := map[string]any{}
	if rel == nil || rel.Config == nil {
		return overrides
	}
	marker, _ := rel.Config[stackOverridesKey].(map[string]any)
	if marker == nil {
		return overrides
	}
	stored, _ := marker["overrides"].(map[string]any)
	for key, value := range stored {
		overrides[key] = value
	}
	return overrides
}

// mergeStackOverrides 合并覆盖值，后者优先。
func mergeStackOverrides(base, overlay map[string]any) map[string]any {
	merged := map[string]any{}
	for key, value := range base {
		merged[key] = value
	}
	for key, value := range overlay {
		merged[key] = value
	}
	return merged
}

// setValuePath 按点路径把值写入嵌套 map，例如 alertmanager.config → values["alertmanager"]["config"]。
func setValuePath(values map[string]any, path string, value any) bool {
	parts := strings.Split(strings.TrimSpace(path), ".")
	if len(parts) == 0 || len(parts) > 5 {
		return false
	}
	current := values
	for _, part := range parts[:len(parts)-1] {
		if part == "" {
			return false
		}
		next, _ := current[part].(map[string]any)
		if next == nil {
			next = map[string]any{}
			current[part] = next
		}
		current = next
	}
	last := parts[len(parts)-1]
	if last == "" {
		return false
	}
	current[last] = value
	return true
}

// stackOverridesForComponent 返回组件主 chart 允许的覆盖键，供前端展示可配置项。
func stackOverridesForComponent(component string) []string {
	specs, err := observabilityChartSpecs(component)
	if err != nil || len(specs) == 0 {
		return nil
	}
	return append([]string{}, stackValueOverrides[specs[len(specs)-1].Name]...)
}

// grafanaINIKey 是监控 chart 内置 Grafana 子 chart（7.3.11）读取 ini 配置的键名。
// 该版本模板用 index .Values "grafana.ini" 取值，不是新版社区 chart 的 "ini" 键。
const grafanaINIKey = "grafana.ini"

// applyGrafanaEntrance 让 Grafana 的链接建立在平台入口路径 /v1/grafana/<集群> 之下；
// 集群名无法用于路径时不设置，此时页面不提供 Grafana 入口。
func applyGrafanaEntrance(values map[string]any, cluster string) {
	segment := grafanaPathSegment(cluster)
	if segment == "" {
		return
	}
	grafana, _ := values["grafana"].(map[string]any)
	if grafana == nil {
		grafana = map[string]any{}
		values["grafana"] = grafana
	}
	ini, _ := grafana[grafanaINIKey].(map[string]any)
	if ini == nil {
		ini = map[string]any{}
		grafana[grafanaINIKey] = ini
	}
	server, _ := ini["server"].(map[string]any)
	if server == nil {
		server = map[string]any{}
		ini["server"] = server
	}
	server["root_url"] = "%(protocol)s://%(domain)s:" + grafanaPublicPrefix + "/" + segment + "/"
	server["serve_from_sub_url"] = true
}
