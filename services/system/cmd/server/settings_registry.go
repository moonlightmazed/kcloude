package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
)

type settingSpec struct {
	Key         string
	Category    string
	Description string
	Default     any
	Validate    func(any) error
}

func settingString(v any) (string, bool) {
	if v == nil {
		return "", true
	}
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t), true
	default:
		return "", false
	}
}

func settingBool(v any) (bool, bool) {
	switch t := v.(type) {
	case bool:
		return t, true
	case string:
		switch strings.ToLower(strings.TrimSpace(t)) {
		case "true", "1", "yes", "on":
			return true, true
		case "false", "0", "no", "off":
			return false, true
		}
	}
	return false, false
}

func settingInt(v any) (int, bool) {
	switch t := v.(type) {
	case int:
		return t, true
	case int64:
		return int(t), true
	case float64:
		return int(t), true
	case json.Number:
		n, err := t.Int64()
		return int(n), err == nil
	case string:
		var n int
		_, err := fmt.Sscanf(strings.TrimSpace(t), "%d", &n)
		return n, err == nil
	}
	return 0, false
}

func stringSetting(minLen, maxLen int, allowEmpty bool) func(any) error {
	return func(v any) error {
		s, ok := settingString(v)
		if !ok {
			return fmt.Errorf("必须是字符串")
		}
		if !allowEmpty && s == "" {
			return fmt.Errorf("不能为空")
		}
		if minLen > 0 && len([]rune(s)) < minLen {
			return fmt.Errorf("长度不能少于 %d", minLen)
		}
		if maxLen > 0 && len([]rune(s)) > maxLen {
			return fmt.Errorf("长度不能超过 %d", maxLen)
		}
		return nil
	}
}

func boolSetting(v any) error {
	if _, ok := settingBool(v); !ok {
		return fmt.Errorf("必须是布尔值")
	}
	return nil
}

func intSetting(min, max int) func(any) error {
	return func(v any) error {
		n, ok := settingInt(v)
		if !ok {
			return fmt.Errorf("必须是整数")
		}
		if n < min || (max > 0 && n > max) {
			if max > 0 {
				return fmt.Errorf("必须在 %d 到 %d 之间", min, max)
			}
			return fmt.Errorf("不能小于 %d", min)
		}
		return nil
	}
}

func enumSetting(values ...string) func(any) error {
	return func(v any) error {
		s, ok := settingString(v)
		if !ok {
			return fmt.Errorf("必须是字符串")
		}
		for _, allowed := range values {
			if s == allowed {
				return nil
			}
		}
		return fmt.Errorf("必须是以下值之一: %s", strings.Join(values, "、"))
	}
}

func listSetting(v any) error {
	if v == nil {
		return nil
	}
	switch v.(type) {
	case []any, []map[string]any:
		return nil
	default:
		return fmt.Errorf("必须是数组")
	}
}

func settingSpecs() []settingSpec {
	return []settingSpec{
		{Key: "platformName", Category: "basic", Description: "平台名称", Default: "KubeMan", Validate: stringSetting(1, 80, false)},
		{Key: "defaultCluster", Category: "basic", Description: "默认集群", Default: "", Validate: stringSetting(0, 255, true)},
		{Key: "sessionTimeout", Category: "basic", Description: "会话超时（自有设置）", Default: "8 小时", Validate: stringSetting(1, 40, false)},
		{Key: "auditRetention", Category: "basic", Description: "审计日志留存期", Default: "365 天", Validate: stringSetting(1, 40, false)},
		{Key: "autoRefresh", Category: "basic", Description: "自动刷新", Default: true, Validate: boolSetting},
		{Key: "passwordPolicy", Category: "auth", Description: "密码策略", Default: "强", Validate: enumSetting("基础", "标准", "强")},
		{Key: "password-min-length", Category: "auth", Description: "Rancher 密码最小长度", Default: 12, Validate: intSetting(8, 128)},
		{Key: "mfa", Category: "auth", Description: "是否强制 MFA", Default: true, Validate: boolSetting},
		{Key: "no-default-admin", Category: "auth", Description: "非空时启动不创建内置 admin", Default: "", Validate: stringSetting(0, 255, true)},
		{Key: "first-login", Category: "auth", Description: "首次登录引导", Default: true, Validate: boolSetting},
		{Key: "user-last-login-default", Category: "auth", Description: "用户缺少 lastLogin 时的默认值", Default: "", Validate: stringSetting(0, 64, true)},
		{Key: "disable-inactive-user-after", Category: "auth", Description: "不活跃多少天后禁用（0 关闭）", Default: 0, Validate: intSetting(0, 36500)},
		{Key: "delete-inactive-user-after", Category: "auth", Description: "不活跃多少天后删除（0 关闭）", Default: 0, Validate: intSetting(0, 36500)},
		{Key: "user-retention-cron", Category: "auth", Description: "不活跃用户清理 cron", Default: "0 0 * * *", Validate: stringSetting(1, 120, false)},
		{Key: "user-retention-dry-run", Category: "auth", Description: "不活跃用户清理仅报告", Default: false, Validate: boolSetting},
		{Key: "auth-token-max-ttl-minutes", Category: "auth", Description: "API Token 最大 TTL（分钟）", Default: 129600, Validate: intSetting(1, 5256000)},
		{Key: "auth-user-session-ttl-minutes", Category: "auth", Description: "用户会话 TTL（分钟）", Default: 960, Validate: intSetting(1, 525600)},
		{Key: "auth-user-session-idle-ttl-minutes", Category: "auth", Description: "用户会话空闲 TTL（分钟）", Default: 960, Validate: intSetting(1, 525600)},
		{Key: "kubeconfig-default-token-ttl-minutes", Category: "auth", Description: "kubeconfig Token 默认 TTL（分钟）", Default: 43200, Validate: intSetting(1, 525600)},
		{Key: "kubeconfig-generate-token", Category: "auth", Description: "生成 kubeconfig 时内嵌 Token", Default: true, Validate: boolSetting},
		{Key: "auth-user-info-max-age-seconds", Category: "auth", Description: "用户属性最大缓存秒数", Default: 0, Validate: intSetting(0, 86400)},
		{Key: "auth-user-info-resync-cron", Category: "auth", Description: "用户属性重新同步 cron", Default: "", Validate: stringSetting(0, 120, true)},
		{Key: "auth-user-info-endpoint", Category: "auth", Description: "用户属性同步端点", Default: "", Validate: stringSetting(0, 512, true)},
		{Key: "server-url", Category: "system", Description: "平台外部访问地址", Default: "", Validate: stringSetting(0, 512, true)},
		{Key: "system-default-registry", Category: "system", Description: "默认镜像仓库前缀", Default: "", Validate: stringSetting(0, 255, true)},
		{Key: "agent-image", Category: "agent", Description: "Agent 镜像", Default: "kcloude-agent:dev", Validate: stringSetting(0, 512, true)},
		{Key: "agent-image-pull-policy", Category: "agent", Description: "Agent 镜像拉取策略", Default: "IfNotPresent", Validate: enumSetting("IfNotPresent", "Always", "Never")},
		{Key: "agent-tls-mode", Category: "agent", Description: "Agent TLS 模式", Default: "strict", Validate: enumSetting("strict", "system-store")},
		{Key: "cacerts", Category: "agent", Description: "Agent 自定义 CA 证书", Default: "", Validate: stringSetting(0, 1<<20, true)},
		{Key: "cluster-agent-default-affinity", Category: "agent", Description: "集群 Agent 默认亲和性", Default: "", Validate: stringSetting(0, 4096, true)},
		{Key: "cluster-agent-default-priority-class", Category: "agent", Description: "集群 Agent 默认 PriorityClass", Default: "", Validate: stringSetting(0, 255, true)},
		{Key: "cluster-agent-default-pod-disruption-budget", Category: "agent", Description: "集群 Agent 默认 PDB", Default: "", Validate: stringSetting(0, 1024, true)},
		{Key: "rke-metadata-config", Category: "provisioning", Description: "RKE 元数据配置", Default: "", Validate: stringSetting(0, 4096, true)},
		{Key: "kdm-branch", Category: "provisioning", Description: "KDM 分支", Default: "latest", Validate: stringSetting(1, 64, false)},
		{Key: "rke2-default-version", Category: "provisioning", Description: "RKE2 默认版本", Default: "", Validate: stringSetting(0, 128, true)},
		{Key: "k3s-default-version", Category: "provisioning", Description: "K3s 默认版本", Default: "", Validate: stringSetting(0, 128, true)},
		{Key: "chart-default-repo-url", Category: "provisioning", Description: "默认 chart 仓库地址", Default: "https://charts.rancher.io", Validate: stringSetting(0, 512, true)},
		{Key: "partner-chart-default-repo-url", Category: "provisioning", Description: "Partner chart 仓库地址", Default: "", Validate: stringSetting(0, 512, true)},
		{Key: "rke2-chart-default-repo-url", Category: "provisioning", Description: "RKE2 chart 仓库地址", Default: "", Validate: stringSetting(0, 512, true)},
		{Key: "chart-default-refresh", Category: "provisioning", Description: "默认 chart 仓库刷新秒数", Default: 3600, Validate: intSetting(0, 86400)},
		{Key: "partner-chart-default-refresh", Category: "provisioning", Description: "Partner chart 刷新秒数", Default: 3600, Validate: intSetting(0, 86400)},
		{Key: "rke2-chart-default-refresh", Category: "provisioning", Description: "RKE2 chart 刷新秒数", Default: 3600, Validate: intSetting(0, 86400)},
		{Key: "cluster-template-enforcement", Category: "provisioning", Description: "强制集群模板", Default: false, Validate: boolSetting},
		{Key: "aks-refresh", Category: "provisioning", Description: "AKS 托管集群上游刷新秒数（0 关闭）", Default: 300, Validate: intSetting(0, 86400)},
		{Key: "eks-refresh", Category: "provisioning", Description: "EKS 托管集群上游刷新秒数（0 关闭）", Default: 300, Validate: intSetting(0, 86400)},
		{Key: "gke-refresh", Category: "provisioning", Description: "GKE 托管集群上游刷新秒数（0 关闭）", Default: 300, Validate: intSetting(0, 86400)},
		{Key: "fleet-default-workspace-name", Category: "provisioning", Description: "Fleet 默认 Workspace", Default: "fleet-default", Validate: stringSetting(1, 128, false)},
		{Key: "helm-max-history", Category: "provisioning", Description: "Helm 最大历史版本数", Default: 5, Validate: intSetting(1, 100)},
		{Key: "ingress-ip-domain", Category: "provisioning", Description: "Ingress 自动域名后缀", Default: "", Validate: stringSetting(0, 255, true)},
		{Key: "install-uuid", Category: "system", Description: "安装 UUID", Default: "", Validate: stringSetting(0, 64, true)},
		{Key: "system-managed-charts-operation-timeout", Category: "provisioning", Description: "系统 chart 操作超时", Default: "5m", Validate: stringSetting(1, 32, false)},
		{Key: "system-feature-chart-refresh-seconds", Category: "provisioning", Description: "系统 chart 刷新秒数", Default: 3600, Validate: intSetting(0, 86400)},
		{Key: "machine-provision-image", Category: "provisioning", Description: "节点供给镜像", Default: "", Validate: stringSetting(0, 512, true)},
		{Key: "machine-provision-image-pull-policy", Category: "provisioning", Description: "节点供给镜像拉取策略", Default: "IfNotPresent", Validate: enumSetting("IfNotPresent", "Always", "Never")},
		{Key: "system-agent-image", Category: "agent", Description: "system-agent 镜像", Default: "", Validate: stringSetting(0, 512, true)},
		{Key: "system-agent-token-ttl", Category: "agent", Description: "system-agent Token TTL", Default: "24h", Validate: stringSetting(1, 32, false)},
		{Key: "wins-agent-image", Category: "agent", Description: "wins-agent 镜像", Default: "", Validate: stringSetting(0, 512, true)},
		{Key: "csi-proxy-agent-image", Category: "agent", Description: "csi-proxy-agent 镜像", Default: "", Validate: stringSetting(0, 512, true)},
		{Key: "s3-bucket-check-timeout", Category: "provisioning", Description: "S3 桶检查超时", Default: "30s", Validate: stringSetting(1, 32, false)},
		{Key: "imported-cluster-version-management", Category: "provisioning", Description: "导入集群版本管理", Default: true, Validate: boolSetting},
		{Key: "rotate-certs-if-expiring-in-days", Category: "provisioning", Description: "证书临期轮换天数", Default: 7, Validate: intSetting(0, 3650)},
		{Key: "authorization-cache-ttl-seconds", Category: "auth", Description: "授权缓存秒数", Default: 0, Validate: intSetting(0, 86400)},
		{Key: "authorization-deny-cache-ttl-seconds", Category: "auth", Description: "拒绝授权缓存秒数", Default: 0, Validate: intSetting(0, 86400)},
		{Key: "audit-log-level", Category: "audit", Description: "审计日志级别 0-3", Default: 1, Validate: intSetting(0, 3)},
		{Key: "audit-log-maxage", Category: "audit", Description: "审计文件保留天数", Default: 10, Validate: intSetting(0, 3650)},
		{Key: "audit-log-maxbackup", Category: "audit", Description: "审计文件保留份数", Default: 10, Validate: intSetting(0, 1000)},
		{Key: "audit-log-maxsize", Category: "audit", Description: "审计文件大小 MB", Default: 100, Validate: intSetting(1, 10240)},
		{Key: "auditForward", Category: "audit", Description: "审计转发开关", Default: false, Validate: boolSetting},
		{Key: "auditForwardType", Category: "audit", Description: "审计转发类型", Default: "", Validate: enumSetting("", "kafka", "webhook", "syslog")},
		{Key: "auditForwardUrl", Category: "audit", Description: "审计转发地址", Default: "", Validate: stringSetting(0, 1024, true)},
		{Key: "webhookUrl", Category: "notify", Description: "旧 Webhook 地址", Default: "", Validate: stringSetting(0, 1024, true)},
		{Key: "notifyChannels", Category: "notify", Description: "通知渠道", Default: []any{}, Validate: listSetting},
		{Key: "ui-brand", Category: "ui", Description: "品牌名称", Default: "KubeMan", Validate: stringSetting(1, 80, false)},
		{Key: "ui-pl", Category: "ui", Description: "产品线", Default: "", Validate: stringSetting(0, 80, true)},
		{Key: "ui-banners", Category: "ui", Description: "横幅配置", Default: "", Validate: stringSetting(0, 8192, true)},
		{Key: "ui-banner-header", Category: "ui", Description: "顶部横幅", Default: "", Validate: stringSetting(0, 4096, true)},
		{Key: "ui-banner-footer", Category: "ui", Description: "底部横幅", Default: "", Validate: stringSetting(0, 4096, true)},
		{Key: "ui-login-consent", Category: "ui", Description: "登录页声明", Default: "", Validate: stringSetting(0, 4096, true)},
		{Key: "ui-custom-links", Category: "ui", Description: "自定义链接", Default: "", Validate: stringSetting(0, 8192, true)},
		{Key: "ui-logo-light", Category: "ui", Description: "浅色 Logo", Default: "", Validate: stringSetting(0, 1<<20, true)},
		{Key: "ui-logo-dark", Category: "ui", Description: "深色 Logo", Default: "", Validate: stringSetting(0, 1<<20, true)},
		{Key: "ui-theme", Category: "ui", Description: "UI 主题", Default: "", Validate: stringSetting(0, 64, true)},
		{Key: "ui-offline-preferred", Category: "ui", Description: "离线优先", Default: false, Validate: boolSetting},
		{Key: "provisioningv2-fleet-workspace-back-population", Category: "provisioning", Description: "Fleet Workspace 回填 Feature", Default: false, Validate: boolSetting},
	}
}

var legacySettingKeys = []string{"oidc", "oidcIssuer", "ldap", "saml", "admission", "apiTokens"}

func findSettingSpec(key string) (settingSpec, bool) {
	for _, spec := range settingSpecs() {
		if spec.Key == key {
			return spec, true
		}
	}
	return settingSpec{}, false
}

func validateSettingValue(key string, value any) error {
	spec, ok := findSettingSpec(key)
	if !ok {
		if key == "license" {
			return nil
		}
		return fmt.Errorf("未登记的系统设置项: %s", key)
	}
	if spec.Validate != nil {
		if err := spec.Validate(value); err != nil {
			return fmt.Errorf("设置 %s 校验失败: %w", key, err)
		}
	}
	return nil
}

func ensureRegisteredSettings(ctx context.Context, conn *sql.DB) error {
	for _, spec := range settingSpecs() {
		_, data, err := settingData(ctx, conn, spec.Key)
		if err != nil {
			return err
		}
		if data != nil {
			continue
		}
		if err := writeSetting(ctx, conn, spec.Key, spec.Category, spec.Default); err != nil {
			return err
		}
	}
	for _, key := range legacySettingKeys {
		if _, err := conn.ExecContext(ctx, "DELETE FROM `system_settings` WHERE name = ?", key); err != nil {
			return err
		}
	}
	return nil
}

func settingSpecList() []map[string]any {
	out := make([]map[string]any, 0, len(settingSpecs()))
	for _, spec := range settingSpecs() {
		out = append(out, map[string]any{
			"key": spec.Key, "category": spec.Category, "description": spec.Description,
			"default": spec.Default,
		})
	}
	return out
}

func settingByKey(ctx context.Context, conn *sql.DB, key string) (uint64, map[string]any, error) {
	return settingData(ctx, conn, strings.TrimSpace(key))
}
