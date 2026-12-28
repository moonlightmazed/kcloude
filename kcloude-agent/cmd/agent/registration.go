package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

func exchangeRegistrationToken(ctx context.Context, client *http.Client, serverURL, clusterID, token string, info AgentInfo) (string, error) {
	serverURL = strings.TrimRight(strings.TrimSpace(serverURL), "/")
	if strings.HasPrefix(strings.ToLower(serverURL), "wss://") {
		serverURL = "https://" + serverURL[len("wss://"):]
	} else if strings.HasPrefix(strings.ToLower(serverURL), "ws://") {
		serverURL = "http://" + serverURL[len("ws://"):]
	}
	payload, err := json.Marshal(map[string]any{
		"clusterId":         clusterID,
		"token":             token,
		"agentVersion":      info.AgentVersion,
		"kubernetesVersion": info.KubernetesVersion,
		"capabilities":      info.Capabilities,
		"apiServerURL":      info.APIServerURL,
		"caData":            info.CAData,
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, serverURL+"/v1/agent/register", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	var envelope struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Credential string `json:"credential"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return "", fmt.Errorf("解析注册响应失败: %w", err)
	}
	if resp.StatusCode >= 300 || envelope.Code != 0 {
		msg := strings.TrimSpace(envelope.Message)
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return "", fmt.Errorf("Agent 注册失败: %s", msg)
	}
	if !strings.HasPrefix(envelope.Data.Credential, "ka_") {
		return "", fmt.Errorf("Agent 注册响应缺少长期凭据")
	}
	return envelope.Data.Credential, nil
}

func loadAgentCredential(ctx context.Context, client kubernetes.Interface, cfg agentConfig, info AgentInfo) (string, error) {
	if credential := strings.TrimSpace(os.Getenv("KCLOUDE_AGENT_CREDENTIAL")); credential != "" {
		return credential, nil
	}
	var secret *corev1.Secret
	if client != nil {
		found, err := client.CoreV1().Secrets(cfg.Namespace).Get(ctx, cfg.SecretName, metav1.GetOptions{})
		if err != nil {
			return "", fmt.Errorf("读取 Agent 身份 Secret 失败: %w", err)
		}
		secret = found
		if credential := strings.TrimSpace(string(secret.Data["credential"])); credential != "" {
			return credential, nil
		}
	}
	registrationToken := strings.TrimSpace(os.Getenv("KCLOUDE_REGISTRATION_TOKEN"))
	if registrationToken == "" && secret != nil {
		registrationToken = strings.TrimSpace(string(secret.Data["registrationToken"]))
	}
	if registrationToken == "" {
		return "", fmt.Errorf("未找到 Agent 凭据或注册 Token")
	}
	credential, err := exchangeRegistrationToken(ctx, &http.Client{Timeout: 10 * time.Second}, cfg.ServerURL, cfg.ClusterID, registrationToken, info)
	if err != nil {
		return "", err
	}
	if client == nil || secret == nil {
		return credential, nil
	}
	if err := persistAgentCredential(ctx, client, secret, credential); err != nil {
		return "", err
	}
	return credential, nil
}

func persistAgentCredential(ctx context.Context, client kubernetes.Interface, secret *corev1.Secret, credential string) error {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		current, err := client.CoreV1().Secrets(secret.Namespace).Get(ctx, secret.Name, metav1.GetOptions{})
		if err != nil {
			lastErr = err
			continue
		}
		if current.Data == nil {
			current.Data = map[string][]byte{}
		}
		current.Data["credential"] = []byte(credential)
		delete(current.Data, "registrationToken")
		if _, err := client.CoreV1().Secrets(secret.Namespace).Update(ctx, current, metav1.UpdateOptions{}); err == nil {
			return nil
		} else {
			lastErr = err
		}
	}
	return fmt.Errorf("保存 Agent 长期凭据失败: %w", lastErr)
}
