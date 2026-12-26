package main

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func TestParseServicePortSpecsSupportsFullPortFields(t *testing.T) {
	ports, err := parseServicePortSpecs([]any{
		map[string]any{
			"name": "http", "protocol": "TCP", "port": float64(80),
			"targetPort": "http", "nodePort": float64(30080), "appProtocol": "http",
		},
	})
	if err != nil {
		t.Fatalf("parseServicePortSpecs: %v", err)
	}
	if len(ports) != 1 || ports[0].Name != "http" || ports[0].Port != 80 || ports[0].NodePort != 30080 || ports[0].TargetPort != intstr.FromString("http") {
		t.Fatalf("ports = %#v", ports)
	}
	if ports[0].AppProtocol == nil || *ports[0].AppProtocol != "http" {
		t.Fatalf("appProtocol = %v", ports[0].AppProtocol)
	}
	if _, err := parseServicePortSpecs([]any{}); err == nil {
		t.Fatal("empty portSpecs should be rejected")
	}
}

func TestApplyServiceSpecOptions(t *testing.T) {
	spec := corev1.ServiceSpec{}
	body := map[string]any{
		"externalTrafficPolicy":         "Local",
		"internalTrafficPolicy":         "Local",
		"sessionAffinity":               "ClientIP",
		"sessionAffinityTimeoutSeconds": float64(120),
		"externalIPs":                   []any{"203.0.113.10"},
		"loadBalancerSourceRanges":      []any{"10.0.0.0/8"},
		"loadBalancerClass":             "example.com/lb",
		"publishNotReadyAddresses":      true,
		"allocateLoadBalancerNodePorts": false,
		"ipFamilies":                    []any{"IPv4", "IPv6"},
		"ipFamilyPolicy":                "PreferDualStack",
	}
	if err := applyServiceSpecOptions(body, &spec); err != nil {
		t.Fatalf("applyServiceSpecOptions: %v", err)
	}
	if spec.ExternalTrafficPolicy != corev1.ServiceExternalTrafficPolicyLocal || spec.InternalTrafficPolicy == nil || *spec.InternalTrafficPolicy != corev1.ServiceInternalTrafficPolicyLocal {
		t.Fatalf("traffic policies = %q/%v", spec.ExternalTrafficPolicy, spec.InternalTrafficPolicy)
	}
	if spec.SessionAffinity != corev1.ServiceAffinityClientIP || spec.SessionAffinityConfig == nil || spec.SessionAffinityConfig.ClientIP == nil || *spec.SessionAffinityConfig.ClientIP.TimeoutSeconds != 120 {
		t.Fatalf("session affinity = %#v", spec.SessionAffinityConfig)
	}
	if len(spec.ExternalIPs) != 1 || len(spec.LoadBalancerSourceRanges) != 1 || spec.LoadBalancerClass == nil || *spec.LoadBalancerClass != "example.com/lb" {
		t.Fatalf("service options = externalIPs:%v ranges:%v class:%v", spec.ExternalIPs, spec.LoadBalancerSourceRanges, spec.LoadBalancerClass)
	}
	if !spec.PublishNotReadyAddresses || spec.AllocateLoadBalancerNodePorts == nil || *spec.AllocateLoadBalancerNodePorts {
		t.Fatalf("boolean options = publish:%v allocate:%v", spec.PublishNotReadyAddresses, spec.AllocateLoadBalancerNodePorts)
	}
	if len(spec.IPFamilies) != 2 || spec.IPFamilies[0] != corev1.IPv4Protocol || spec.IPFamilyPolicy == nil || *spec.IPFamilyPolicy != corev1.IPFamilyPolicyPreferDualStack {
		t.Fatalf("ip families = %v/%v", spec.IPFamilies, spec.IPFamilyPolicy)
	}
}

func TestApplyIngressSpecOptionsSupportsFullRulesAndTLS(t *testing.T) {
	spec := networkingv1.IngressSpec{}
	body := map[string]any{
		"rules": []any{
			map[string]any{
				"host": "app.example.com",
				"http": map[string]any{
					"paths": []any{
						map[string]any{
							"path": "/api", "pathType": "Prefix",
							"backend": map[string]any{"service": map[string]any{"name": "api", "port": map[string]any{"number": float64(80)}}},
						},
						map[string]any{
							"path": "/static", "pathType": "Prefix",
							"backend": map[string]any{"service": map[string]any{"name": "web", "port": map[string]any{"name": "http"}}},
						},
					},
				},
			},
		},
		"tlsSpec": []any{
			map[string]any{"hosts": []any{"app.example.com"}, "secretName": "app-tls"},
		},
		"defaultBackend": map[string]any{
			"service": map[string]any{"name": "fallback", "port": map[string]any{"number": float64(8080)}},
		},
	}
	if err := applyIngressSpecOptions(body, &spec); err != nil {
		t.Fatalf("applyIngressSpecOptions: %v", err)
	}
	if len(spec.Rules) != 1 || spec.Rules[0].Host != "app.example.com" || spec.Rules[0].HTTP == nil || len(spec.Rules[0].HTTP.Paths) != 2 {
		t.Fatalf("rules = %#v", spec.Rules)
	}
	second := spec.Rules[0].HTTP.Paths[1]
	if second.Backend.Service == nil || second.Backend.Service.Name != "web" || second.Backend.Service.Port.Name != "http" {
		t.Fatalf("named backend port = %#v", second.Backend.Service)
	}
	if len(spec.TLS) != 1 || spec.TLS[0].SecretName != "app-tls" || spec.DefaultBackend == nil || spec.DefaultBackend.Service.Name != "fallback" {
		t.Fatalf("tls/default backend = %#v / %#v", spec.TLS, spec.DefaultBackend)
	}
}
