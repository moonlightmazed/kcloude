package main

import (
	"encoding/json"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func decodeNetworkValue[T any](value any) (T, error) {
	var out T
	raw, err := json.Marshal(value)
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, err
	}
	return out, nil
}

func parseServicePortSpecs(raw any) ([]corev1.ServicePort, error) {
	if raw == nil {
		return nil, fmt.Errorf("portSpecs 不能为空")
	}
	ports, err := decodeNetworkValue[[]corev1.ServicePort](raw)
	if err != nil {
		return nil, fmt.Errorf("portSpecs 格式无效: %w", err)
	}
	if len(ports) == 0 {
		return nil, fmt.Errorf("至少需要一个端口")
	}
	for index := range ports {
		port := &ports[index]
		if port.Port < 1 || port.Port > 65535 {
			return nil, fmt.Errorf("portSpecs[%d].port 必须在 1 ~ 65535 之间", index)
		}
		if port.NodePort != 0 && (port.NodePort < 30000 || port.NodePort > 32767) {
			return nil, fmt.Errorf("portSpecs[%d].nodePort 必须在 30000 ~ 32767 之间", index)
		}
		if port.Protocol == "" {
			port.Protocol = corev1.ProtocolTCP
		}
		switch port.Protocol {
		case corev1.ProtocolTCP, corev1.ProtocolUDP, corev1.ProtocolSCTP:
		default:
			return nil, fmt.Errorf("portSpecs[%d].protocol 不支持 %s", index, port.Protocol)
		}
		if port.TargetPort == (intstr.IntOrString{}) {
			port.TargetPort = intstr.FromInt32(port.Port)
		}
	}
	return ports, nil
}

func applyServiceSpecOptions(body map[string]any, spec *corev1.ServiceSpec) error {
	if raw, exists := body["externalTrafficPolicy"]; exists {
		text := strings.TrimSpace(fieldString(map[string]any{"v": raw}, "v", ""))
		switch corev1.ServiceExternalTrafficPolicyType(text) {
		case "", corev1.ServiceExternalTrafficPolicyCluster, corev1.ServiceExternalTrafficPolicyLocal:
			spec.ExternalTrafficPolicy = corev1.ServiceExternalTrafficPolicyType(text)
		default:
			return fmt.Errorf("externalTrafficPolicy 仅支持 Cluster 或 Local")
		}
	}
	if raw, exists := body["internalTrafficPolicy"]; exists {
		text := networkText(raw)
		if text == "" {
			spec.InternalTrafficPolicy = nil
		} else {
			policy := corev1.ServiceInternalTrafficPolicy(text)
			if policy != corev1.ServiceInternalTrafficPolicyCluster && policy != corev1.ServiceInternalTrafficPolicyLocal {
				return fmt.Errorf("internalTrafficPolicy 仅支持 Cluster 或 Local")
			}
			spec.InternalTrafficPolicy = &policy
		}
	}
	if raw, exists := body["sessionAffinity"]; exists {
		affinity := corev1.ServiceAffinity(networkText(raw))
		switch affinity {
		case "", corev1.ServiceAffinityNone, corev1.ServiceAffinityClientIP:
			spec.SessionAffinity = affinity
		default:
			return fmt.Errorf("sessionAffinity 仅支持 None 或 ClientIP")
		}
	}
	if raw, exists := body["sessionAffinityTimeoutSeconds"]; exists {
		if raw == nil {
			spec.SessionAffinityConfig = nil
		} else {
			seconds, err := networkInt64(raw)
			if err != nil || seconds < 1 || seconds > 86400 {
				return fmt.Errorf("sessionAffinityTimeoutSeconds 必须在 1 ~ 86400 之间")
			}
			value := int32(seconds)
			spec.SessionAffinityConfig = &corev1.SessionAffinityConfig{
				ClientIP: &corev1.ClientIPConfig{TimeoutSeconds: &value},
			}
		}
	}
	if raw, exists := body["externalIPs"]; exists {
		if raw == nil {
			spec.ExternalIPs = nil
		} else {
			values, err := decodeNetworkValue[[]string](raw)
			if err != nil {
				return fmt.Errorf("externalIPs 格式无效: %w", err)
			}
			spec.ExternalIPs = values
		}
	}
	if raw, exists := body["loadBalancerSourceRanges"]; exists {
		if raw == nil {
			spec.LoadBalancerSourceRanges = nil
		} else {
			values, err := decodeNetworkValue[[]string](raw)
			if err != nil {
				return fmt.Errorf("loadBalancerSourceRanges 格式无效: %w", err)
			}
			spec.LoadBalancerSourceRanges = values
		}
	}
	if raw, exists := body["loadBalancerClass"]; exists {
		text := networkText(raw)
		if text == "" {
			spec.LoadBalancerClass = nil
		} else {
			spec.LoadBalancerClass = &text
		}
	}
	if raw, exists := body["publishNotReadyAddresses"]; exists {
		value, err := networkBool(raw)
		if err != nil {
			return fmt.Errorf("publishNotReadyAddresses 必须是布尔值")
		}
		spec.PublishNotReadyAddresses = value
	}
	if raw, exists := body["allocateLoadBalancerNodePorts"]; exists {
		if raw == nil {
			spec.AllocateLoadBalancerNodePorts = nil
		} else {
			value, err := networkBool(raw)
			if err != nil {
				return fmt.Errorf("allocateLoadBalancerNodePorts 必须是布尔值")
			}
			spec.AllocateLoadBalancerNodePorts = &value
		}
	}
	if raw, exists := body["ipFamilies"]; exists {
		if raw == nil {
			spec.IPFamilies = nil
		} else {
			values, err := decodeNetworkValue[[]corev1.IPFamily](raw)
			if err != nil {
				return fmt.Errorf("ipFamilies 格式无效: %w", err)
			}
			for _, family := range values {
				if family != corev1.IPv4Protocol && family != corev1.IPv6Protocol {
					return fmt.Errorf("ipFamilies 仅支持 IPv4 或 IPv6")
				}
			}
			spec.IPFamilies = values
		}
	}
	if raw, exists := body["ipFamilyPolicy"]; exists {
		text := networkText(raw)
		if text == "" {
			spec.IPFamilyPolicy = nil
		} else {
			policy := corev1.IPFamilyPolicy(text)
			switch policy {
			case corev1.IPFamilyPolicySingleStack, corev1.IPFamilyPolicyPreferDualStack, corev1.IPFamilyPolicyRequireDualStack:
				spec.IPFamilyPolicy = &policy
			default:
				return fmt.Errorf("ipFamilyPolicy 仅支持 SingleStack、PreferDualStack 或 RequireDualStack")
			}
		}
	}
	return nil
}

func applyIngressSpecOptions(body map[string]any, spec *networkingv1.IngressSpec) error {
	if raw, exists := body["rules"]; exists {
		if raw == nil {
			spec.Rules = nil
		} else {
			rules, err := decodeNetworkValue[[]networkingv1.IngressRule](raw)
			if err != nil {
				return fmt.Errorf("rules 格式无效: %w", err)
			}
			spec.Rules = rules
		}
	}
	if raw, exists := body["tlsSpec"]; exists {
		if raw == nil {
			spec.TLS = nil
		} else {
			tls, err := decodeNetworkValue[[]networkingv1.IngressTLS](raw)
			if err != nil {
				return fmt.Errorf("tlsSpec 格式无效: %w", err)
			}
			spec.TLS = tls
		}
	}
	if raw, exists := body["defaultBackend"]; exists {
		if raw == nil {
			spec.DefaultBackend = nil
		} else {
			backend, err := decodeNetworkValue[networkingv1.IngressBackend](raw)
			if err != nil {
				return fmt.Errorf("defaultBackend 格式无效: %w", err)
			}
			spec.DefaultBackend = &backend
		}
	}
	return nil
}

func networkText(raw any) string {
	if raw == nil {
		return ""
	}
	text := strings.TrimSpace(fmt.Sprint(raw))
	if text == "<nil>" {
		return ""
	}
	return text
}

func networkInt64(raw any) (int64, error) {
	switch typed := raw.(type) {
	case int:
		return int64(typed), nil
	case int64:
		return typed, nil
	case float64:
		if typed != float64(int64(typed)) {
			return 0, fmt.Errorf("not an integer")
		}
		return int64(typed), nil
	case json.Number:
		return typed.Int64()
	case string:
		var value int64
		_, err := fmt.Sscan(strings.TrimSpace(typed), &value)
		return value, err
	default:
		return 0, fmt.Errorf("not an integer")
	}
}

func networkBool(raw any) (bool, error) {
	switch value := raw.(type) {
	case bool:
		return value, nil
	case string:
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "true", "1", "yes":
			return true, nil
		case "false", "0", "no", "":
			return false, nil
		}
	case float64:
		if value == 1 {
			return true, nil
		}
		if value == 0 {
			return false, nil
		}
	}
	return false, fmt.Errorf("not a boolean")
}
