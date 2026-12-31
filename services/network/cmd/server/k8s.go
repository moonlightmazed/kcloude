package main

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
)

func ingressTLSAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name := fieldString(a.Current, "name", "")
	namespace := fieldString(a.Current, "namespace", "default")
	cluster := fieldString(a.Current, "cluster", "")
	hosts := fieldString(a.Current, "hosts", "")
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	ing, err := clients.Kube.NetworkingV1().Ingresses(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取 Ingress 失败: %v", err)
	}
	if len(ing.Spec.TLS) == 0 {
		return map[string]any{"name": name, "hosts": hosts, "enabled": false, "lines": []string{fmt.Sprintf("Ingress %s/%s 未配置 TLS", namespace, name)}}, nil
	}
	secretName := ing.Spec.TLS[0].SecretName
	if secretName == "" {
		return map[string]any{"name": name, "hosts": hosts, "enabled": true, "lines": []string{"Ingress 配置了 TLS，但未绑定证书 Secret"}}, nil
	}
	secret, err := clients.Kube.CoreV1().Secrets(namespace).Get(ctx, secretName, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("读取证书 Secret %s 失败: %v", secretName, err)
	}
	certPEM := secret.Data[corev1.TLSCertKey]
	lines := []string{fmt.Sprintf("Ingress: %s/%s", namespace, name), fmt.Sprintf("域名: %s", hosts), fmt.Sprintf("证书 Secret: %s", secretName)}
	enabled := true
	if len(certPEM) == 0 {
		lines = append(lines, "证书 Secret 缺少 tls.crt")
		enabled = false
	} else {
		block, _ := pem.Decode(certPEM)
		if block == nil {
			lines = append(lines, "tls.crt 不是有效 PEM")
			enabled = false
		} else if cert, err := x509.ParseCertificate(block.Bytes); err != nil {
			lines = append(lines, "证书解析失败: "+err.Error())
			enabled = false
		} else {
			lines = append(lines, fmt.Sprintf("主体: %s", cert.Subject.CommonName), fmt.Sprintf("签发者: %s", cert.Issuer.CommonName), fmt.Sprintf("有效期至: %s", cert.NotAfter.Local().Format("2006-01-02 15:04:05")))
			if time.Now().After(cert.NotAfter) {
				enabled = false
				lines = append(lines, "证书已过期")
			}
			if strings.TrimSpace(cert.Subject.CommonName) == "" {
				lines = append(lines, "证书没有 CommonName（请检查 SAN 域名）")
			}
		}
	}
	return map[string]any{"name": name, "hosts": hosts, "enabled": enabled, "lines": lines}, nil
}

func fieldString(m map[string]any, key, fallback string) string {
	if v, ok := m[key]; ok && v != nil {
		s := strings.TrimSpace(fmt.Sprint(v))
		if s != "" && s != "<nil>" {
			return s
		}
	}
	return fallback
}

func parseSelector(raw string) map[string]string {
	out := map[string]string{}
	for _, part := range strings.Split(raw, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) == 2 && strings.TrimSpace(kv[0]) != "" {
			out[strings.TrimSpace(kv[0])] = strings.TrimSpace(kv[1])
		}
	}
	return out
}

func selectorText(selector map[string]string) string {
	if len(selector) == 0 {
		return "-"
	}
	parts := make([]string, 0, len(selector))
	for k, v := range selector {
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, ", ")
}

func parseServicePorts(raw string) ([]corev1.ServicePort, string, error) {
	ports := make([]corev1.ServicePort, 0)
	texts := make([]string, 0)
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		proto := "TCP"
		portText := item
		if i := strings.Index(item, "/"); i >= 0 {
			portText = strings.TrimSpace(item[:i])
			if p := strings.ToUpper(strings.TrimSpace(item[i+1:])); p != "" {
				proto = p
			}
		}
		portNum, err := strconv.Atoi(portText)
		if err != nil || portNum <= 0 || portNum > 65535 {
			return nil, "", fmt.Errorf("端口格式无效: %s（示例 80/TCP）", item)
		}
		p := corev1.ProtocolTCP
		if proto == "UDP" {
			p = corev1.ProtocolUDP
		} else if proto == "SCTP" {
			p = corev1.ProtocolSCTP
		} else if proto != "TCP" {
			return nil, "", fmt.Errorf("不支持的协议: %s", proto)
		}
		ports = append(ports, corev1.ServicePort{
			Name:       fmt.Sprintf("port-%d", portNum),
			Port:       int32(portNum),
			Protocol:   p,
			TargetPort: intstr.FromInt32(int32(portNum)),
		})
		texts = append(texts, fmt.Sprintf("%d/%s", portNum, proto))
	}
	if len(ports) == 0 {
		return nil, "", fmt.Errorf("至少需要一个端口")
	}
	return ports, strings.Join(texts, ", "), nil
}

func serviceBeforeCreate(ctx context.Context, body map[string]any) error {
	name := fieldString(body, "name", "")
	namespace := fieldString(body, "namespace", "default")
	cluster := fieldString(body, "cluster", "")
	if name == "" {
		return fmt.Errorf("Service 名称不能为空")
	}
	svcTypeRaw := fieldString(body, "type", "ClusterIP")
	serviceType, err := parseServiceType(svcTypeRaw)
	if err != nil {
		return err
	}
	headless := strings.EqualFold(svcTypeRaw, "Headless")
	externalName := fieldString(body, "externalName", "")
	if serviceType == corev1.ServiceTypeExternalName && strings.TrimSpace(externalName) == "" {
		return fmt.Errorf("ExternalName 类型的 Service 必须填写 externalName")
	}
	var ports []corev1.ServicePort
	var portText string
	if rawPortSpecs, ok := body["portSpecs"]; ok {
		ports, err = parseServicePortSpecs(rawPortSpecs)
		if err != nil {
			return err
		}
		portText = servicePortsText(ports)
	} else if fieldString(body, "ports", "") != "" || serviceType != corev1.ServiceTypeExternalName {
		ports, portText, err = parseServicePorts(fieldString(body, "ports", ""))
		if err != nil {
			return err
		}
	}
	selector := parseSelector(fieldString(body, "selector", ""))
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	labels := map[string]string{}
	if rawLabels, ok := body["labels"].(map[string]any); ok {
		for k, v := range rawLabels {
			labels[k] = fmt.Sprint(v)
		}
	}
	if len(labels) == 0 {
		labels = nil
	}
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: labels},
		Spec: corev1.ServiceSpec{
			Type:         serviceType,
			Selector:     selector,
			Ports:        ports,
			ExternalName: externalName,
		},
	}
	if serviceType == corev1.ServiceTypeExternalName {
		svc.Spec.Selector = nil
	}
	if headless {
		svc.Spec.ClusterIP = corev1.ClusterIPNone
	} else if ip := fieldString(body, "clusterIP", ""); ip != "" {
		svc.Spec.ClusterIP = ip
	}
	if err := applyServiceSpecOptions(body, &svc.Spec); err != nil {
		return err
	}
	if _, err := clients.Kube.CoreV1().Services(namespace).Create(ctx, svc, metav1.CreateOptions{}); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("Service %s 已存在于命名空间 %s", name, namespace)
		}
		return fmt.Errorf("创建 Service 失败: %v", err)
	}
	got, err := clients.Kube.CoreV1().Services(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil
	}
	body["name"] = got.Name
	body["namespace"] = got.Namespace
	body["cluster"] = cluster
	if headless {
		body["type"] = "Headless"
	} else {
		body["type"] = string(got.Spec.Type)
	}
	body["clusterIP"] = got.Spec.ClusterIP
	body["ports"] = portText
	body["selector"] = selectorText(got.Spec.Selector)
	body["endpoints"] = "0/0"
	return nil
}

// parseServiceType 解析表单中的 Service 类型；Headless 表示 ClusterIP=None 的无头服务。
func parseServiceType(raw string) (corev1.ServiceType, error) {
	if strings.EqualFold(raw, "Headless") {
		return corev1.ServiceTypeClusterIP, nil
	}
	switch raw {
	case "NodePort":
		return corev1.ServiceTypeNodePort, nil
	case "LoadBalancer":
		return corev1.ServiceTypeLoadBalancer, nil
	case "ExternalName":
		return corev1.ServiceTypeExternalName, nil
	case "ClusterIP":
		return corev1.ServiceTypeClusterIP, nil
	}
	return "", fmt.Errorf("不支持的 Service 类型: %s", raw)
}

// servicePortsText 生成端口摘要文本（与集群同步使用的格式一致）。
func servicePortsText(ports []corev1.ServicePort) string {
	parts := make([]string, 0, len(ports))
	for _, p := range ports {
		proto := string(p.Protocol)
		if proto == "" {
			proto = "TCP"
		}
		parts = append(parts, fmt.Sprintf("%d/%s", p.Port, proto))
	}
	return strings.Join(parts, ", ")
}

// mergeServicePorts 用新的端口列表更新现有端口：端口号与协议相同的端口保留原有的 name/targetPort/nodePort。
// 摘要里看不到这些字段，直接整体覆盖会把它们清空。
func mergeServicePorts(existing, wanted []corev1.ServicePort) []corev1.ServicePort {
	out := make([]corev1.ServicePort, 0, len(wanted))
	for _, w := range wanted {
		port := w
		for _, e := range existing {
			if e.Port == w.Port && e.Protocol == w.Protocol {
				port.Name = e.Name
				port.TargetPort = e.TargetPort
				port.NodePort = e.NodePort
				break
			}
		}
		out = append(out, port)
	}
	return out
}

func serviceBeforeUpdate(ctx context.Context, id uint64, current, body map[string]any) error {
	name := fieldString(current, "name", "")
	namespace := fieldString(current, "namespace", "default")
	cluster := fieldString(current, "cluster", "")
	if name == "" {
		return fmt.Errorf("Service 名称不能为空")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	svc, err := clients.Kube.CoreV1().Services(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("读取 Service 失败: %v", err)
	}
	// 只修改请求体显式提供、且与集群现状不同的字段；ClusterIP 创建后不可变更，任何情况下都不触碰。
	if _, has := body["type"]; has {
		typeRaw := fieldString(body, "type", "")
		serviceType, err := parseServiceType(typeRaw)
		if err != nil {
			return err
		}
		if strings.EqualFold(typeRaw, "Headless") {
			if svc.Spec.ClusterIP != corev1.ClusterIPNone {
				return fmt.Errorf("已有 ClusterIP 的 Service 不能直接转换为 Headless")
			}
		} else if svc.Spec.ClusterIP == corev1.ClusterIPNone {
			return fmt.Errorf("Headless Service 不能直接转换为 %s", typeRaw)
		}
		svc.Spec.Type = serviceType
	}
	if _, has := body["externalName"]; has {
		svc.Spec.ExternalName = fieldString(body, "externalName", "")
	}
	if svc.Spec.Type == corev1.ServiceTypeExternalName && strings.TrimSpace(svc.Spec.ExternalName) == "" {
		return fmt.Errorf("ExternalName 类型的 Service 必须填写 externalName")
	}
	if rawLabels, has := body["labels"].(map[string]any); has {
		labels := map[string]string{}
		for k, v := range rawLabels {
			labels[k] = fmt.Sprint(v)
		}
		svc.Labels = labels
	}
	if _, has := body["selector"]; has {
		svc.Spec.Selector = parseSelector(fieldString(body, "selector", ""))
	}
	if rawPortSpecs, has := body["portSpecs"]; has {
		ports, err := parseServicePortSpecs(rawPortSpecs)
		if err != nil {
			return err
		}
		svc.Spec.Ports = ports
	} else if _, has := body["ports"]; has {
		ports, _, err := parseServicePorts(fieldString(body, "ports", ""))
		if err != nil {
			return err
		}
		if servicePortsText(ports) != servicePortsText(svc.Spec.Ports) {
			svc.Spec.Ports = mergeServicePorts(svc.Spec.Ports, ports)
		}
	}
	if err := applyServiceSpecOptions(body, &svc.Spec); err != nil {
		return err
	}
	got, err := clients.Kube.CoreV1().Services(namespace).Update(ctx, svc, metav1.UpdateOptions{})
	if err != nil {
		return fmt.Errorf("更新 Service 失败: %v", err)
	}
	body["name"] = got.Name
	body["namespace"] = got.Namespace
	body["cluster"] = cluster
	if got.Spec.ClusterIP == corev1.ClusterIPNone {
		body["type"] = "Headless"
	} else {
		body["type"] = string(got.Spec.Type)
	}
	body["clusterIP"] = got.Spec.ClusterIP
	body["ports"] = servicePortsText(got.Spec.Ports)
	body["selector"] = selectorText(got.Spec.Selector)
	return nil
}

func serviceBeforeDelete(ctx context.Context, current map[string]any) error {
	name := fieldString(current, "name", "")
	namespace := fieldString(current, "namespace", "default")
	cluster := fieldString(current, "cluster", "")
	if name == "" {
		return fmt.Errorf("缺少 Service 名称")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	if err := clients.Kube.CoreV1().Services(namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("删除 Service 失败: %v", err)
	}
	return nil
}

func parseBackend(raw string) (string, int32, error) {
	parts := strings.SplitN(strings.TrimSpace(raw), ":", 2)
	if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
		return "", 0, fmt.Errorf("后端格式无效，示例 service:80")
	}
	name := strings.TrimSpace(parts[0])
	var port int32 = 80
	if len(parts) == 2 {
		p, err := strconv.Atoi(strings.TrimSpace(parts[1]))
		if err != nil || p <= 0 || p > 65535 {
			return "", 0, fmt.Errorf("后端端口无效: %s", parts[1])
		}
		port = int32(p)
	}
	return name, port, nil
}

func ingressBeforeCreate(ctx context.Context, body map[string]any) error {
	name := fieldString(body, "name", "")
	namespace := fieldString(body, "namespace", "default")
	cluster := fieldString(body, "cluster", "")
	if name == "" {
		return fmt.Errorf("Ingress 名称不能为空")
	}
	_, hasRules := body["rules"]
	_, hasDefaultBackend := body["defaultBackend"]
	fullSpec := hasRules || hasDefaultBackend
	hosts := make([]string, 0)
	backendName, backendPort := "", int32(0)
	var err error
	if !fullSpec {
		hostsRaw := fieldString(body, "hosts", "")
		backendName, backendPort, err = parseBackend(fieldString(body, "backend", ""))
		if err != nil {
			return err
		}
		for _, h := range strings.Split(hostsRaw, ",") {
			if h = strings.TrimSpace(h); h != "" {
				hosts = append(hosts, h)
			}
		}
		if len(hosts) == 0 {
			if generated := ingressDefaultDomain(ctx, name, namespace); generated != "" {
				hosts = append(hosts, generated)
			}
		}
		if len(hosts) == 0 {
			return fmt.Errorf("至少需要一个域名")
		}
	}
	ing := &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}}
	if class := fieldString(body, "class", ""); class != "" {
		ing.Spec.IngressClassName = &class
	}
	if fullSpec {
		if err := applyIngressSpecOptions(body, &ing.Spec); err != nil {
			return err
		}
		if len(ing.Spec.Rules) == 0 && ing.Spec.DefaultBackend == nil {
			return fmt.Errorf("Ingress 至少需要 rules 或 defaultBackend")
		}
	} else {
		pathType := networkingv1.PathTypePrefix
		path := "/"
		for _, host := range hosts {
			ing.Spec.Rules = append(ing.Spec.Rules, networkingv1.IngressRule{
				Host: host,
				IngressRuleValue: networkingv1.IngressRuleValue{
					HTTP: &networkingv1.HTTPIngressRuleValue{
						Paths: []networkingv1.HTTPIngressPath{{
							Path:     path,
							PathType: &pathType,
							Backend: networkingv1.IngressBackend{
								Service: &networkingv1.IngressServiceBackend{
									Name: backendName,
									Port: networkingv1.ServiceBackendPort{Number: backendPort},
								},
							},
						}},
					},
				},
			})
		}
	}
	tlsSecret := strings.TrimSpace(fieldString(body, "tlsSecret", ""))
	if _, hasTLSSpec := body["tlsSpec"]; !hasTLSSpec && strings.HasPrefix(fieldString(body, "tls", ""), "启用") {
		if tlsSecret == "" {
			return fmt.Errorf("启用 TLS 需要填写证书 Secret 名称（tlsSecret），否则 Ingress 不会使用任何证书")
		}
		ing.Spec.TLS = []networkingv1.IngressTLS{{Hosts: hosts, SecretName: tlsSecret}}
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	if _, err := clients.Kube.NetworkingV1().Ingresses(namespace).Create(ctx, ing, metav1.CreateOptions{}); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("Ingress %s 已存在于命名空间 %s", name, namespace)
		}
		return fmt.Errorf("创建 Ingress 失败: %v", err)
	}
	got, err := clients.Kube.NetworkingV1().Ingresses(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil
	}
	tlsText := "未启用"
	if len(got.Spec.TLS) > 0 {
		tlsText = "启用"
		if len(got.Spec.TLS[0].SecretName) > 0 {
			tlsText = "启用（" + got.Spec.TLS[0].SecretName + "）"
		}
	}
	body["name"] = got.Name
	body["namespace"] = got.Namespace
	body["cluster"] = cluster
	hostsText, backendText := ingressSummaryText(got)
	body["hosts"] = hostsText
	body["class"] = fieldString(body, "class", "")
	body["tls"] = tlsText
	body["backend"] = backendText
	body["addresses"] = "-"
	body["age"] = "0 秒"
	delete(body, "tlsSecret")
	return nil
}

// ingressHosts 返回 Ingress 规则中的全部域名。
func ingressHosts(rules []networkingv1.IngressRule) []string {
	hosts := make([]string, 0, len(rules))
	for _, rule := range rules {
		if rule.Host != "" {
			hosts = append(hosts, rule.Host)
		}
	}
	return hosts
}

// ingressSummaryText 把集群中的 Ingress 规则转换为列表摘要使用的域名/后端文本。
func ingressSummaryText(ing *networkingv1.Ingress) (hostsText, backendText string) {
	hosts := make([]string, 0)
	backends := make([]string, 0)
	seenHost := map[string]bool{}
	seenBackend := map[string]bool{}
	appendHosts := func(values ...string) {
		for _, host := range values {
			host = strings.TrimSpace(host)
			if host == "" || seenHost[host] {
				continue
			}
			seenHost[host] = true
			hosts = append(hosts, host)
		}
	}
	appendBackend := func(service *networkingv1.IngressServiceBackend) {
		if service == nil || strings.TrimSpace(service.Name) == "" {
			return
		}
		text := service.Name
		if service.Port.Number > 0 {
			text = fmt.Sprintf("%s:%d", text, service.Port.Number)
		} else if service.Port.Name != "" {
			text = text + ":" + service.Port.Name
		}
		if !seenBackend[text] {
			seenBackend[text] = true
			backends = append(backends, text)
		}
	}
	for _, rule := range ing.Spec.Rules {
		appendHosts(rule.Host)
		if rule.HTTP == nil {
			continue
		}
		for _, p := range rule.HTTP.Paths {
			appendBackend(p.Backend.Service)
		}
	}
	if ing.Spec.DefaultBackend != nil {
		appendBackend(ing.Spec.DefaultBackend.Service)
	}
	for _, t := range ing.Spec.TLS {
		appendHosts(t.Hosts...)
	}
	return strings.Join(hosts, ", "), strings.Join(backends, ", ")
}

// isSimpleIngress 判断 Ingress 是否为表单能完整表达的结构：每个域名只有根路径，且全部指向同一个后端。
func isSimpleIngress(ing *networkingv1.Ingress) bool {
	var backendName string
	var backendPort int32
	for _, rule := range ing.Spec.Rules {
		if rule.HTTP == nil || len(rule.HTTP.Paths) == 0 {
			return false
		}
		for _, p := range rule.HTTP.Paths {
			if p.Path != "" && p.Path != "/" || p.PathType != nil && *p.PathType != networkingv1.PathTypePrefix {
				return false
			}
			if p.Backend.Service == nil {
				return false
			}
			if backendName == "" {
				backendName, backendPort = p.Backend.Service.Name, p.Backend.Service.Port.Number
			} else if backendName != p.Backend.Service.Name || backendPort != p.Backend.Service.Port.Number {
				return false
			}
		}
	}
	return backendName != ""
}

// buildSimpleIngressRules 按“全部域名 + 根路径 -> 单一后端”生成规则。
func buildSimpleIngressRules(hosts []string, backendName string, backendPort int32) []networkingv1.IngressRule {
	pathType := networkingv1.PathTypePrefix
	rules := make([]networkingv1.IngressRule, 0, len(hosts))
	for _, host := range hosts {
		rules = append(rules, networkingv1.IngressRule{
			Host: host,
			IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{Paths: []networkingv1.HTTPIngressPath{{
				Path: "/", PathType: &pathType,
				Backend: networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{Name: backendName, Port: networkingv1.ServiceBackendPort{Number: backendPort}}},
			}}}},
		})
	}
	return rules
}

func ingressTLSBlock(policy []networkingv1.IngressTLS) string {
	if len(policy) == 0 {
		return "未启用"
	}
	if policy[0].SecretName != "" {
		return "启用（" + policy[0].SecretName + "）"
	}
	return "启用"
}

func ingressBeforeUpdate(ctx context.Context, id uint64, current, body map[string]any) error {
	name := fieldString(current, "name", "")
	namespace := fieldString(current, "namespace", "default")
	cluster := fieldString(current, "cluster", "")
	if name == "" {
		return fmt.Errorf("Ingress 名称不能为空")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	ing, err := clients.Kube.NetworkingV1().Ingresses(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("读取 Ingress 失败: %v", err)
	}
	// 只修改请求体显式提供的字段。摘要里的 hosts/backend 无法表达多路径、多后端与 TLS 细节，
	// 整体重建会把这些配置抹掉，因此仅在 Ingress 是表单可表达的简单结构时才允许修改路由。
	if _, has := body["class"]; has {
		if class := fieldString(body, "class", ""); class != "" && class != "-" {
			ing.Spec.IngressClassName = &class
		} else {
			ing.Spec.IngressClassName = nil
		}
	}
	_, hasRules := body["rules"]
	_, hasTLSSpec := body["tlsSpec"]
	_, hasDefaultBackend := body["defaultBackend"]
	fullSpec := hasRules || hasTLSSpec || hasDefaultBackend
	if fullSpec {
		if err := applyIngressSpecOptions(body, &ing.Spec); err != nil {
			return err
		}
		if len(ing.Spec.Rules) == 0 && ing.Spec.DefaultBackend == nil {
			return fmt.Errorf("Ingress 至少需要 rules 或 defaultBackend")
		}
	}
	if _, has := body["hosts"]; has {
		if len(splitValues(fieldString(body, "hosts", ""))) == 0 {
			return fmt.Errorf("至少需要一个域名")
		}
	}
	if _, has := body["tls"]; has && !hasTLSSpec {
		if strings.HasPrefix(fieldString(body, "tls", ""), "启用") {
			if len(ing.Spec.TLS) == 0 {
				secret := strings.TrimSpace(fieldString(body, "tlsSecret", ""))
				if secret == "" {
					return fmt.Errorf("该 Ingress 尚未配置 TLS，启用时需要填写证书 Secret 名称（tlsSecret）")
				}
				ing.Spec.TLS = []networkingv1.IngressTLS{{Hosts: ingressHosts(ing.Spec.Rules), SecretName: secret}}
			}
			// 已启用 TLS 时保持原有证书与域名配置不变。
		} else {
			ing.Spec.TLS = nil
		}
	}
	_, hasHosts := body["hosts"]
	_, hasBackend := body["backend"]
	if !fullSpec && (hasHosts || hasBackend) {
		if !isSimpleIngress(ing) {
			return fmt.Errorf("该 Ingress 包含多条路径或多个后端，表单无法完整表达，请通过 YAML 导入修改路由")
		}
		hosts := ingressHosts(ing.Spec.Rules)
		if hasHosts {
			if hosts = splitValues(fieldString(body, "hosts", "")); len(hosts) == 0 {
				return fmt.Errorf("至少需要一个域名")
			}
		}
		_, liveBackend := ingressSummaryText(ing)
		backendName, backendPort, err := parseBackend(liveBackend)
		if err != nil {
			return fmt.Errorf("无法解析现有后端 %q: %v", liveBackend, err)
		}
		if hasBackend {
			if backendName, backendPort, err = parseBackend(fieldString(body, "backend", "")); err != nil {
				return err
			}
		}
		ing.Spec.Rules = buildSimpleIngressRules(hosts, backendName, backendPort)
	}
	got, err := clients.Kube.NetworkingV1().Ingresses(namespace).Update(ctx, ing, metav1.UpdateOptions{})
	if err != nil {
		return fmt.Errorf("更新 Ingress 失败: %v", err)
	}
	hostsText, backendText := ingressSummaryText(got)
	body["name"] = got.Name
	body["namespace"] = got.Namespace
	body["cluster"] = cluster
	body["hosts"] = hostsText
	if got.Spec.IngressClassName != nil {
		body["class"] = *got.Spec.IngressClassName
	} else {
		body["class"] = "-"
	}
	body["tls"] = ingressTLSBlock(got.Spec.TLS)
	body["backend"] = backendText
	delete(body, "tlsSecret")
	return nil
}

func ingressBeforeDelete(ctx context.Context, current map[string]any) error {
	name := fieldString(current, "name", "")
	namespace := fieldString(current, "namespace", "default")
	cluster := fieldString(current, "cluster", "")
	if name == "" {
		return fmt.Errorf("缺少 Ingress 名称")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	if err := clients.Kube.NetworkingV1().Ingresses(namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("删除 Ingress 失败: %v", err)
	}
	return nil
}

// parsePolicyRule 解析表单中的规则 JSON（与 Kubernetes NetworkPolicy 规则结构一致），空串表示不配置放行规则。
func parsePolicyRule[T any](raw string) ([]T, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var rules []T
	if err := json.Unmarshal([]byte(raw), &rules); err != nil {
		return nil, fmt.Errorf("规则必须是 JSON 数组，例如 [{\"ports\":[{\"protocol\":\"TCP\",\"port\":80}]}]")
	}
	return rules, nil
}

// parsePolicyTypes 解析策略方向列表。
func parsePolicyTypes(raw string) []networkingv1.PolicyType {
	types := make([]networkingv1.PolicyType, 0)
	for _, item := range splitValues(raw) {
		switch item {
		case "Ingress":
			types = append(types, networkingv1.PolicyTypeIngress)
		case "Egress":
			types = append(types, networkingv1.PolicyTypeEgress)
		}
	}
	if len(types) == 0 {
		types = []networkingv1.PolicyType{networkingv1.PolicyTypeIngress}
	}
	return types
}

func validatePolicyExplicitDeny(types []networkingv1.PolicyType, ingress []networkingv1.NetworkPolicyIngressRule, egress []networkingv1.NetworkPolicyEgressRule, confirmed bool) error {
	if confirmed {
		return nil
	}
	for _, policyType := range types {
		if (policyType == networkingv1.PolicyTypeIngress && len(ingress) == 0) ||
			(policyType == networkingv1.PolicyTypeEgress && len(egress) == 0) {
			return fmt.Errorf("策略选择了 %s 方向但没有放行规则，将拒绝该方向全部流量；如确需默认拒绝请勾选“确认为默认拒绝”", policyType)
		}
	}
	return nil
}

// policyRuleCount 统策规则数量。
func policyRuleCount(policy *networkingv1.NetworkPolicy) int {
	return len(policy.Spec.Ingress) + len(policy.Spec.Egress)
}

func policyBeforeCreate(ctx context.Context, body map[string]any) error {
	name := fieldString(body, "name", "")
	namespace := fieldString(body, "namespace", "default")
	cluster := fieldString(body, "cluster", "")
	if name == "" {
		return fmt.Errorf("NetworkPolicy 名称不能为空")
	}
	selectorRaw := fieldString(body, "podSelector", "全部 Pod")
	labels := map[string]string{}
	if !strings.Contains(selectorRaw, "全部") {
		labels = parseSelector(selectorRaw)
	}
	typesRaw := fieldString(body, "policyTypes", "Ingress")
	types := parsePolicyTypes(typesRaw)
	ingress, err := parsePolicyRule[networkingv1.NetworkPolicyIngressRule](fieldString(body, "ingressRules", ""))
	if err != nil {
		return fmt.Errorf("入站规则无效: %w", err)
	}
	egress, err := parsePolicyRule[networkingv1.NetworkPolicyEgressRule](fieldString(body, "egressRules", ""))
	if err != nil {
		return fmt.Errorf("出站规则无效: %w", err)
	}
	// 选了某个方向却没有填写放行规则，等于对该方向的全部流量做默认拒绝；必须在表单里明确确认。
	explicitDenyAll, _ := body["confirmDenyAll"].(bool)
	if err := validatePolicyExplicitDeny(types, ingress, egress, explicitDenyAll); err != nil {
		return err
	}
	policy := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: labels},
			PolicyTypes: types,
			Ingress:     ingress,
			Egress:      egress,
		},
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	if _, err := clients.Kube.NetworkingV1().NetworkPolicies(namespace).Create(ctx, policy, metav1.CreateOptions{}); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("NetworkPolicy %s 已存在于命名空间 %s", name, namespace)
		}
		return fmt.Errorf("创建 NetworkPolicy 失败: %v", err)
	}
	body["name"] = name
	body["namespace"] = namespace
	body["cluster"] = cluster
	body["podSelector"] = selectorRaw
	body["policyTypes"] = typesRaw
	body["rules"] = fmt.Sprintf("%d 条规则", policyRuleCount(policy))
	body["age"] = "0 秒"
	delete(body, "ingressRules")
	delete(body, "egressRules")
	delete(body, "confirmDenyAll")
	return nil
}

func policyBeforeUpdate(ctx context.Context, id uint64, current, body map[string]any) error {
	name := fieldString(current, "name", "")
	namespace := fieldString(current, "namespace", "default")
	cluster := fieldString(current, "cluster", "")
	if name == "" {
		return fmt.Errorf("NetworkPolicy 名称不能为空")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	policy, err := clients.Kube.NetworkingV1().NetworkPolicies(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("读取 NetworkPolicy 失败: %v", err)
	}
	// 只修改请求体显式提供的字段，未提供的规则与选择器保持集群现状。
	selectorRaw := fieldString(current, "podSelector", "全部 Pod")
	if _, has := body["podSelector"]; has {
		selectorRaw = fieldString(body, "podSelector", "全部 Pod")
		labels := map[string]string{}
		if !strings.Contains(selectorRaw, "全部") {
			labels = parseSelector(selectorRaw)
		}
		if len(policy.Spec.PodSelector.MatchExpressions) > 0 && !reflect.DeepEqual(labels, policy.Spec.PodSelector.MatchLabels) {
			return fmt.Errorf("该策略使用 matchExpressions 选择器，表单无法完整表达，请通过 YAML 导入修改")
		}
		policy.Spec.PodSelector.MatchLabels = labels
	}
	if _, has := body["policyTypes"]; has {
		policy.Spec.PolicyTypes = parsePolicyTypes(fieldString(body, "policyTypes", "Ingress"))
	}
	if _, has := body["ingressRules"]; has {
		if policy.Spec.Ingress, err = parsePolicyRule[networkingv1.NetworkPolicyIngressRule](fieldString(body, "ingressRules", "")); err != nil {
			return fmt.Errorf("入站规则无效: %w", err)
		}
	}
	if _, has := body["egressRules"]; has {
		if policy.Spec.Egress, err = parsePolicyRule[networkingv1.NetworkPolicyEgressRule](fieldString(body, "egressRules", "")); err != nil {
			return fmt.Errorf("出站规则无效: %w", err)
		}
	}
	_, policyTypesEdited := body["policyTypes"]
	_, ingressEdited := body["ingressRules"]
	_, egressEdited := body["egressRules"]
	if policyTypesEdited || ingressEdited || egressEdited {
		explicitDenyAll, _ := body["confirmDenyAll"].(bool)
		if err := validatePolicyExplicitDeny(policy.Spec.PolicyTypes, policy.Spec.Ingress, policy.Spec.Egress, explicitDenyAll); err != nil {
			return err
		}
	}
	if _, err := clients.Kube.NetworkingV1().NetworkPolicies(namespace).Update(ctx, policy, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("更新 NetworkPolicy 失败: %v", err)
	}
	body["name"] = name
	body["namespace"] = namespace
	body["cluster"] = cluster
	body["podSelector"] = selectorRaw
	body["rules"] = fmt.Sprintf("%d 条规则", policyRuleCount(policy))
	delete(body, "ingressRules")
	delete(body, "egressRules")
	return nil
}

func mergeFields(current, body map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range current {
		out[k] = v
	}
	for k, v := range body {
		if v == nil {
			delete(out, k)
		} else {
			out[k] = v
		}
	}
	return out
}

func splitValues(raw string) []string {
	out := make([]string, 0)
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == '，' || r == ';' || r == '；' }) {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func policyBeforeDelete(ctx context.Context, current map[string]any) error {
	name := fieldString(current, "name", "")
	namespace := fieldString(current, "namespace", "default")
	cluster := fieldString(current, "cluster", "")
	if name == "" {
		return fmt.Errorf("缺少 NetworkPolicy 名称")
	}
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return err
	}
	if err := clients.Kube.NetworkingV1().NetworkPolicies(namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("删除 NetworkPolicy 失败: %v", err)
	}
	return nil
}
