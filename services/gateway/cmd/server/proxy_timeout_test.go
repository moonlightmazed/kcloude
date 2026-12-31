package main

import (
	"net/http"
	"testing"
	"time"
)

func TestProxyRequestTimeoutCoversLongClusterOperations(t *testing.T) {
	cases := []struct {
		method string
		path   string
		want   time.Duration
	}{
		{http.MethodGet, "/api/cluster/clusters", 15 * time.Second},
		{http.MethodPost, "/api/workload/deployments", 60 * time.Second},
		{http.MethodPost, "/api/cluster/import-kubeconfig", 10 * time.Minute},
		{http.MethodDelete, "/api/cluster/clusters/1", 10 * time.Minute},
		{http.MethodPost, "/api/cluster/nodes/1/drain", 65 * time.Minute},
	}
	for _, tc := range cases {
		if got := proxyRequestTimeout(tc.method, tc.path); got != tc.want {
			t.Errorf("proxyRequestTimeout(%s, %s) = %s, want %s", tc.method, tc.path, got, tc.want)
		}
	}
}
