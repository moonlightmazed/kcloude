package main

import (
	"testing"
)

func TestIstioResourceSummaries(t *testing.T) {
	if gvrIstioVirtualServices.Group != "networking.istio.io" || gvrIstioVirtualServices.Version != "v1beta1" || gvrIstioVirtualServices.Resource != "virtualservices" {
		t.Fatalf("virtualservice GVR mismatch: %+v", gvrIstioVirtualServices)
	}
	if gvrIstioDestinationRules.Resource != "destinationrules" {
		t.Fatalf("destinationrule GVR mismatch: %+v", gvrIstioDestinationRules)
	}
	vs := map[string]any{"spec": map[string]any{
		"hosts":    []any{"a.example.com", "b.example.com"},
		"gateways": []any{"mesh"},
		"http":     []any{map[string]any{"name": "route"}},
		"tcp":      []any{map[string]any{"name": "tcp"}},
	}}
	summary := istioVirtualServiceSummary(vs, "orbstack")
	if summary["hosts"] != "a.example.com, b.example.com" || summary["gateways"] != "mesh" {
		t.Fatalf("virtualservice summary mismatch: %#v", summary)
	}
	if summary["httpRoutes"] != 1 || summary["tcpRoutes"] != 1 || summary["tlsRoutes"] != 0 {
		t.Fatalf("virtualservice route counts mismatch: %#v", summary)
	}
	dr := map[string]any{"spec": map[string]any{
		"host":          "demo.default.svc.cluster.local",
		"trafficPolicy": map[string]any{"connectionPool": map[string]any{"tcp": map[string]any{"maxConnections": 10}}},
		"subsets":       []any{map[string]any{"name": "v1"}, map[string]any{"name": "v2"}},
	}}
	drSummary := istioDestinationRuleSummary(dr, "orbstack")
	if drSummary["host"] != "demo.default.svc.cluster.local" || drSummary["trafficPolicy"] != "自定义连接池" || drSummary["subsets"] != 2 {
		t.Fatalf("destinationrule summary mismatch: %#v", drSummary)
	}
	empty := istioDestinationRuleSummary(map[string]any{}, "orbstack")
	if empty["host"] != "" || empty["trafficPolicy"] != "默认" || empty["subsets"] != 0 {
		t.Fatalf("empty destinationrule summary mismatch: %#v", empty)
	}
}
