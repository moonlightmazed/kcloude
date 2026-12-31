package main

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
)

var agentVersion = "dev"

type AgentInfo struct {
	AgentVersion      string   `json:"agentVersion"`
	KubernetesVersion string   `json:"kubernetesVersion"`
	NodeCount         int      `json:"nodeCount"`
	Capabilities      []string `json:"capabilities"`
	APIServerURL      string   `json:"apiServerURL,omitempty"`
	CAData            string   `json:"caData,omitempty"`
}

type agentConfig struct {
	ClusterID   string
	ClusterName string
	ServerURL   string
	Namespace   string
	SecretName  string
}

func loadConfig() (agentConfig, error) {
	cfg := agentConfig{
		ClusterID:   strings.TrimSpace(os.Getenv("KCLOUDE_CLUSTER_ID")),
		ClusterName: strings.TrimSpace(os.Getenv("KCLOUDE_CLUSTER_NAME")),
		ServerURL:   strings.TrimRight(strings.TrimSpace(os.Getenv("KCLOUDE_SERVER_URL")), "/"),
		Namespace:   defaultString(strings.TrimSpace(os.Getenv("KCLOUDE_POD_NAMESPACE")), "kcloude-system"),
		SecretName:  defaultString(strings.TrimSpace(os.Getenv("KCLOUDE_IDENTITY_SECRET")), "kcloude-agent-identity"),
	}
	if cfg.ClusterID == "" {
		return cfg, fmt.Errorf("KCLOUDE_CLUSTER_ID 不能为空")
	}
	if cfg.ServerURL == "" {
		return cfg, fmt.Errorf("KCLOUDE_SERVER_URL 不能为空")
	}
	return cfg, nil
}

func defaultString(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func reconnectDelay(attempt int) time.Duration {
	schedule := []time.Duration{2 * time.Second, 5 * time.Second, 15 * time.Second, 30 * time.Second}
	if attempt < 0 {
		attempt = 0
	}
	if attempt >= len(schedule) {
		return schedule[len(schedule)-1]
	}
	return schedule[attempt]
}

func agentConnectURL(serverURL, clusterID string) (string, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(serverURL), "/"))
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("KCLOUDE_SERVER_URL 无效")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	case "ws", "wss":
	default:
		return "", fmt.Errorf("KCLOUDE_SERVER_URL 必须使用 http/https/ws/wss")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/v1/agent/connect"
	query := u.Query()
	query.Set("clusterId", clusterID)
	u.RawQuery = query.Encode()
	return u.String(), nil
}
