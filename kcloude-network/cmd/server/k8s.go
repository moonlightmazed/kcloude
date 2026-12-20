package main

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"fmt"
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
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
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
			TargetPort: intstr.FromInt(portNum),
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
	serviceType := corev1.ServiceTypeClusterIP
	headless := strings.EqualFold(svcTypeRaw, "Headless")
	if !headless {
		switch svcTypeRaw {
		case "NodePort":
			serviceType = corev1.ServiceTypeNodePort
		case "LoadBalancer":
			serviceType = corev1.ServiceTypeLoadBalancer
		case "ClusterIP":
			serviceType = corev1.ServiceTypeClusterIP
		default:
			return fmt.Errorf("不支持的 Service 类型: %s", svcTypeRaw)
		}
	}
	ports, portText, err := parseServicePorts(fieldString(body, "ports", ""))
	if err != nil {
		return err
	}
	selector := parseSelector(fieldString(body, "selector", ""))
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return err
	}
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: selector},
		Spec: corev1.ServiceSpec{
			Type:     serviceType,
			Selector: selector,
			Ports:    ports,
		},
	}
	if headless {
		svc.Spec.ClusterIP = corev1.ClusterIPNone
	} else if ip := fieldString(body, "clusterIP", ""); ip != "" {
		svc.Spec.ClusterIP = ip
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

func serviceBeforeUpdate(ctx context.Context, id uint64, current, body map[string]any) error {
	merged := mergeFields(current, body)
	name := fieldString(merged, "name", "")
	namespace := fieldString(merged, "namespace", "default")
	cluster := fieldString(merged, "cluster", "")
	if name == "" {
		return fmt.Errorf("Service 名称不能为空")
	}
	svcTypeRaw := fieldString(merged, "type", "ClusterIP")
	serviceType := corev1.ServiceTypeClusterIP
	headless := strings.EqualFold(svcTypeRaw, "Headless")
	if !headless {
		switch svcTypeRaw {
		case "NodePort":
			serviceType = corev1.ServiceTypeNodePort
		case "LoadBalancer":
			serviceType = corev1.ServiceTypeLoadBalancer
		case "ClusterIP":
			serviceType = corev1.ServiceTypeClusterIP
		default:
			return fmt.Errorf("不支持的 Service 类型: %s", svcTypeRaw)
		}
	}
	ports, portText, err := parseServicePorts(fieldString(merged, "ports", ""))
	if err != nil {
		return err
	}
	selector := parseSelector(fieldString(merged, "selector", ""))
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return err
	}
	svc, err := clients.Kube.CoreV1().Services(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("读取 Service 失败: %v", err)
	}
	svc.Spec.Type = serviceType
	svc.Spec.Selector = selector
	svc.Spec.Ports = ports
	if headless {
		svc.Spec.ClusterIP = corev1.ClusterIPNone
	} else if ip := fieldString(merged, "clusterIP", ""); ip != "" && ip != svc.Spec.ClusterIP {
		return fmt.Errorf("已有 Service 的 ClusterIP 不允许直接修改")
	}
	got, err := clients.Kube.CoreV1().Services(namespace).Update(ctx, svc, metav1.UpdateOptions{})
	if err != nil {
		return fmt.Errorf("更新 Service 失败: %v", err)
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
	return nil
}

func serviceBeforeDelete(ctx context.Context, current map[string]any) error {
	name := fieldString(current, "name", "")
	namespace := fieldString(current, "namespace", "default")
	cluster := fieldString(current, "cluster", "")
	if name == "" {
		return fmt.Errorf("缺少 Service 名称")
	}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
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
	hostsRaw := fieldString(body, "hosts", "")
	backendName, backendPort, err := parseBackend(fieldString(body, "backend", ""))
	if err != nil {
		return err
	}
	hosts := make([]string, 0)
	for _, h := range strings.Split(hostsRaw, ",") {
		if h = strings.TrimSpace(h); h != "" {
			hosts = append(hosts, h)
		}
	}
	if len(hosts) == 0 {
		return fmt.Errorf("至少需要一个域名")
	}
	pathType := networkingv1.PathTypePrefix
	path := "/"
	ing := &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec: networkingv1.IngressSpec{
			Rules: make([]networkingv1.IngressRule, 0, len(hosts)),
		},
	}
	if class := fieldString(body, "class", ""); class != "" {
		ing.Spec.IngressClassName = &class
	}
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
	if strings.HasPrefix(fieldString(body, "tls", ""), "启用") {
		ing.Spec.TLS = []networkingv1.IngressTLS{{Hosts: hosts}}
	}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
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
	body["hosts"] = strings.Join(hosts, ", ")
	body["class"] = fieldString(body, "class", "")
	body["tls"] = tlsText
	body["backend"] = fmt.Sprintf("%s:%d", backendName, backendPort)
	body["addresses"] = "-"
	body["age"] = "0 秒"
	return nil
}

func ingressBeforeUpdate(ctx context.Context, id uint64, current, body map[string]any) error {
	merged := mergeFields(current, body)
	name := fieldString(merged, "name", "")
	namespace := fieldString(merged, "namespace", "default")
	cluster := fieldString(merged, "cluster", "")
	if name == "" {
		return fmt.Errorf("Ingress 名称不能为空")
	}
	hosts := splitValues(fieldString(merged, "hosts", ""))
	if len(hosts) == 0 {
		return fmt.Errorf("至少需要一个域名")
	}
	backendName, backendPort, err := parseBackend(fieldString(merged, "backend", ""))
	if err != nil {
		return err
	}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return err
	}
	ing, err := clients.Kube.NetworkingV1().Ingresses(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("读取 Ingress 失败: %v", err)
	}
	pathType := networkingv1.PathTypePrefix
	path := "/"
	ing.Spec.Rules = make([]networkingv1.IngressRule, 0, len(hosts))
	for _, host := range hosts {
		ing.Spec.Rules = append(ing.Spec.Rules, networkingv1.IngressRule{
			Host: host,
			IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{Paths: []networkingv1.HTTPIngressPath{{
				Path: path, PathType: &pathType,
				Backend: networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{Name: backendName, Port: networkingv1.ServiceBackendPort{Number: backendPort}}},
			}}}},
		})
	}
	if class := fieldString(merged, "class", ""); class != "" {
		ing.Spec.IngressClassName = &class
	} else {
		ing.Spec.IngressClassName = nil
	}
	if strings.HasPrefix(fieldString(merged, "tls", ""), "启用") {
		ing.Spec.TLS = []networkingv1.IngressTLS{{Hosts: hosts}}
	} else {
		ing.Spec.TLS = nil
	}
	got, err := clients.Kube.NetworkingV1().Ingresses(namespace).Update(ctx, ing, metav1.UpdateOptions{})
	if err != nil {
		return fmt.Errorf("更新 Ingress 失败: %v", err)
	}
	tlsText := "未启用"
	if len(got.Spec.TLS) > 0 {
		tlsText = "启用"
		if got.Spec.TLS[0].SecretName != "" {
			tlsText = "启用（" + got.Spec.TLS[0].SecretName + "）"
		}
	}
	body["name"] = got.Name
	body["namespace"] = got.Namespace
	body["cluster"] = cluster
	body["hosts"] = strings.Join(hosts, ", ")
	body["class"] = fieldString(merged, "class", "")
	body["tls"] = tlsText
	body["backend"] = fmt.Sprintf("%s:%d", backendName, backendPort)
	return nil
}

func ingressBeforeDelete(ctx context.Context, current map[string]any) error {
	name := fieldString(current, "name", "")
	namespace := fieldString(current, "namespace", "default")
	cluster := fieldString(current, "cluster", "")
	if name == "" {
		return fmt.Errorf("缺少 Ingress 名称")
	}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return err
	}
	if err := clients.Kube.NetworkingV1().Ingresses(namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("删除 Ingress 失败: %v", err)
	}
	return nil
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
	types := make([]networkingv1.PolicyType, 0)
	for _, item := range strings.Split(typesRaw, ",") {
		switch strings.TrimSpace(item) {
		case "Ingress":
			types = append(types, networkingv1.PolicyTypeIngress)
		case "Egress":
			types = append(types, networkingv1.PolicyTypeEgress)
		}
	}
	if len(types) == 0 {
		types = []networkingv1.PolicyType{networkingv1.PolicyTypeIngress}
	}
	policy := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: labels},
			PolicyTypes: types,
		},
	}
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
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
	body["rules"] = "0 条规则"
	body["age"] = "0 秒"
	return nil
}

func policyBeforeUpdate(ctx context.Context, id uint64, current, body map[string]any) error {
	merged := mergeFields(current, body)
	name := fieldString(merged, "name", "")
	namespace := fieldString(merged, "namespace", "default")
	cluster := fieldString(merged, "cluster", "")
	if name == "" {
		return fmt.Errorf("NetworkPolicy 名称不能为空")
	}
	selectorRaw := fieldString(merged, "podSelector", "全部 Pod")
	labels := map[string]string{}
	if !strings.Contains(selectorRaw, "全部") {
		labels = parseSelector(selectorRaw)
	}
	typesText := fieldString(merged, "policyTypes", "Ingress")
	types := make([]networkingv1.PolicyType, 0)
	for _, item := range splitValues(typesText) {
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
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return err
	}
	policy, err := clients.Kube.NetworkingV1().NetworkPolicies(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("读取 NetworkPolicy 失败: %v", err)
	}
	policy.Spec.PodSelector = metav1.LabelSelector{MatchLabels: labels}
	policy.Spec.PolicyTypes = types
	if _, err := clients.Kube.NetworkingV1().NetworkPolicies(namespace).Update(ctx, policy, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("更新 NetworkPolicy 失败: %v", err)
	}
	body["name"] = name
	body["namespace"] = namespace
	body["cluster"] = cluster
	body["podSelector"] = selectorRaw
	body["policyTypes"] = typesText
	body["rules"] = fmt.Sprintf("%d 条规则", len(policy.Spec.Ingress)+len(policy.Spec.Egress))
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
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return err
	}
	if err := clients.Kube.NetworkingV1().NetworkPolicies(namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("删除 NetworkPolicy 失败: %v", err)
	}
	return nil
}
