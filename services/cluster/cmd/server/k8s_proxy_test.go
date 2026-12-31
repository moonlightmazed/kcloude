package main

import (
	"testing"

	"k8s.io/client-go/rest"
)

func TestClusterKubeProxyTransportSupportsRegularAndUpgradeRequests(t *testing.T) {
	config := &rest.Config{Host: "http://127.0.0.1:1", BearerToken: "test"}
	for _, upgrade := range []bool{false, true} {
		transport, err := clusterKubeProxyTransport(config, upgrade)
		if err != nil {
			t.Fatalf("upgrade=%v: %v", upgrade, err)
		}
		if transport == nil {
			t.Fatalf("upgrade=%v returned nil transport", upgrade)
		}
	}
}
