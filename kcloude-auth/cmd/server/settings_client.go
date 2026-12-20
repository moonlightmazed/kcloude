package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/middleware"
)

// fetchSystemSetting 通过系统服务内部接口读取设置项当前值。
func fetchSystemSetting(ctx context.Context, key string) (string, bool) {
	target := strings.TrimRight(config.Get("SVC_SYSTEM", "http://127.0.0.1:9011"), "/")
	client := &http.Client{Timeout: 2 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target+"/internal/settings?key="+url.QueryEscape(key), nil)
	if err != nil {
		return "", false
	}
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := client.Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return "", false
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var parsed struct {
		Code int `json:"code"`
		Data struct {
			Value any `json:"value"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.Code != 0 {
		return "", false
	}
	return fmt.Sprint(parsed.Data.Value), true
}

func currentSystemSetting(ctx context.Context, key string) string {
	raw, _ := fetchSystemSetting(ctx, key)
	return raw
}

// sessionTTL 读取“会话超时”设置（支持 X 小时 / X 分钟 / X 天），失败时回退 8 小时。
func sessionTTL(ctx context.Context) time.Duration {
	raw, ok := fetchSystemSetting(ctx, "sessionTimeout")
	if !ok {
		return 8 * time.Hour
	}
	raw = strings.TrimSpace(strings.ToLower(raw))
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return 8 * time.Hour
	}
	var n float64
	if _, err := fmt.Sscanf(fields[0], "%f", &n); err != nil || n <= 0 {
		return 8 * time.Hour
	}
	unit := ""
	if len(fields) > 1 {
		unit = fields[1]
	}
	switch {
	case strings.Contains(unit, "天") || strings.Contains(unit, "day"):
		return time.Duration(n * 24 * float64(time.Hour))
	case strings.Contains(unit, "分") || strings.Contains(unit, "min"):
		return time.Duration(n * float64(time.Minute))
	default:
		return time.Duration(n * float64(time.Hour))
	}
}

type passwordPolicyRule struct {
	name      string
	minLength int
	needAlpha bool
	needDigit bool
}

func currentPasswordPolicy(ctx context.Context) passwordPolicyRule {
	raw, _ := fetchSystemSetting(ctx, "passwordPolicy")
	switch strings.TrimSpace(raw) {
	case "基础":
		return passwordPolicyRule{name: "基础", minLength: 6}
	case "标准":
		return passwordPolicyRule{name: "标准", minLength: 8, needAlpha: true, needDigit: true}
	case "强":
		return passwordPolicyRule{name: "强", minLength: 8, needAlpha: true, needDigit: true}
	default:
		return passwordPolicyRule{name: "强", minLength: 8, needAlpha: true, needDigit: true}
	}
}

func validatePasswordAgainstPolicy(pwd string, rule passwordPolicyRule) error {
	length := len([]rune(pwd))
	if length < rule.minLength {
		return fmt.Errorf("密码长度至少 %d 位（当前策略：%s）", rule.minLength, rule.name)
	}
	if rule.needAlpha && !strings.ContainsAny(pwd, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ") {
		return fmt.Errorf("密码需包含字母（当前策略：%s）", rule.name)
	}
	if rule.needDigit && !strings.ContainsAny(pwd, "0123456789") {
		return fmt.Errorf("密码需包含数字（当前策略：%s）", rule.name)
	}
	return nil
}
