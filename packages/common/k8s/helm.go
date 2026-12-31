package k8s

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// HelmRelease 是 Helm v3 Release 存储 Secret 中解码出的核心字段。
type HelmRelease struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	Version   int    `json:"version"`
	Info      struct {
		Status        string `json:"status"`
		Description   string `json:"description"`
		FirstDeployed string `json:"first_deployed"`
		LastDeployed  string `json:"last_deployed"`
	} `json:"info"`
	Chart struct {
		Metadata struct {
			Name       string `json:"name"`
			Version    string `json:"version"`
			AppVersion string `json:"appVersion"`
		} `json:"metadata"`
	} `json:"chart"`
	Config map[string]any `json:"config"`
}

// DecodeHelmRelease 解码 Helm v3 存储在 Secret.Data["release"] 中的内容：
// 通常为 base64(gzip(json))；也兼容直接传入 gzip 或 JSON 的测试数据。
func DecodeHelmRelease(encoded []byte) (*HelmRelease, error) {
	trimmed := bytes.TrimSpace(encoded)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("Helm release 数据为空")
	}
	var payload []byte
	switch {
	case len(trimmed) >= 2 && trimmed[0] == 0x1f && trimmed[1] == 0x8b:
		payload = trimmed
	case trimmed[0] == '{':
		payload = trimmed
	default:
		decoded, err := base64.StdEncoding.DecodeString(string(trimmed))
		if err != nil {
			return nil, fmt.Errorf("解码 Helm release base64 失败: %w", err)
		}
		payload = decoded
		if !(len(payload) >= 2 && payload[0] == 0x1f && payload[1] == 0x8b) && len(payload) > 0 && payload[0] != '{' {
			// 兼容 K8s JSON 序列化带来的外层 base64。
			if again, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(payload))); err == nil {
				payload = again
			}
		}
	}
	var jsonData []byte
	if len(payload) >= 2 && payload[0] == 0x1f && payload[1] == 0x8b {
		reader, err := gzip.NewReader(bytes.NewReader(payload))
		if err != nil {
			return nil, fmt.Errorf("打开 Helm release gzip 失败: %w", err)
		}
		defer reader.Close()
		jsonData, err = io.ReadAll(io.LimitReader(reader, 8<<20))
		if err != nil {
			return nil, fmt.Errorf("读取 Helm release 失败: %w", err)
		}
	} else {
		jsonData = payload
	}
	release := &HelmRelease{}
	if err := json.Unmarshal(jsonData, release); err != nil {
		return nil, fmt.Errorf("解析 Helm release JSON 失败: %w", err)
	}
	return release, nil
}
