package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"kcloude/kcloude-common/auditlog"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/netguard"
)

type auditForwardCache struct {
	mu          sync.Mutex
	enabled     bool
	forwardType string
	forwardURL  string
	checkedAt   time.Time
}

var forwardCache auditForwardCache

type auditRuntimeCache struct {
	mu         sync.Mutex
	level      int
	maxAge     int
	maxBackups int
	maxSizeMB  int
	checkedAt  time.Time
}

var auditRuntime auditRuntimeCache

func auditRuntimeConfig() (level, maxAge, maxBackups, maxSizeMB int) {
	auditRuntime.mu.Lock()
	if time.Since(auditRuntime.checkedAt) < 30*time.Second {
		level, maxAge, maxBackups, maxSizeMB = auditRuntime.level, auditRuntime.maxAge, auditRuntime.maxBackups, auditRuntime.maxSizeMB
		auditRuntime.mu.Unlock()
		return
	}
	auditRuntime.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	level = 1
	if raw := strings.TrimSpace(fetchSettingRaw(ctx, "audit-log-level")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 && n <= 3 {
			level = n
		}
	}
	maxAge, maxBackups, maxSizeMB = 10, 10, 100
	if n, err := strconv.Atoi(strings.TrimSpace(fetchSettingRaw(ctx, "audit-log-maxage"))); err == nil && n >= 0 {
		maxAge = n
	}
	if n, err := strconv.Atoi(strings.TrimSpace(fetchSettingRaw(ctx, "audit-log-maxbackup"))); err == nil && n >= 0 {
		maxBackups = n
	}
	if n, err := strconv.Atoi(strings.TrimSpace(fetchSettingRaw(ctx, "audit-log-maxsize"))); err == nil && n > 0 {
		maxSizeMB = n
	}
	auditRuntime.mu.Lock()
	auditRuntime.level, auditRuntime.maxAge, auditRuntime.maxBackups, auditRuntime.maxSizeMB = level, maxAge, maxBackups, maxSizeMB
	auditRuntime.checkedAt = time.Now()
	auditRuntime.mu.Unlock()
	return
}

// AuditLevel returns the configured audit level (0-3); default 1.
func AuditLevel(ctx context.Context) int {
	level, _, _, _ := auditRuntimeConfig()
	_ = ctx
	return level
}

// WriteAuditFile appends an audit entry to the configured rotating JSONL file.
func WriteAuditFile(entry map[string]any) {
	_, maxAge, maxBackups, maxSizeMB := auditRuntimeConfig()
	path := strings.TrimSpace(os.Getenv("AUDIT_LOG_FILE"))
	if path == "" {
		path = "/tmp/kcloude-audit/audit.log"
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return
	}
	if err := auditlog.WriteRotatingFile(path, raw, int64(maxSizeMB)*1024*1024, maxBackups, maxAge); err != nil {
		logger.Printf("[security] 写入审计文件失败: %v", err)
	}
}

func fetchSettingRaw(ctx context.Context, key string) string {
	target := strings.TrimRight(config.Get("SVC_SYSTEM", "http://127.0.0.1:9011"), "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target+"/internal/settings?key="+url.QueryEscape(key), nil)
	if err != nil {
		return ""
	}
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return ""
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<10))
	var parsed struct {
		Data struct {
			Value any `json:"value"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return ""
	}
	if b, ok := parsed.Data.Value.(bool); ok {
		if b {
			return "true"
		}
		return "false"
	}
	return strings.TrimSpace(fmt.Sprint(parsed.Data.Value))
}

func currentAuditForwardConfig() (enabled bool, forwardType, forwardURL string) {
	forwardCache.mu.Lock()
	if time.Since(forwardCache.checkedAt) < 30*time.Second {
		enabled, forwardType, forwardURL = forwardCache.enabled, forwardCache.forwardType, forwardCache.forwardURL
		forwardCache.mu.Unlock()
		return
	}
	forwardCache.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	enabledRaw := strings.ToLower(fetchSettingRaw(ctx, "auditForward"))
	enabled = enabledRaw == "true" || enabledRaw == "1"
	forwardType = fetchSettingRaw(ctx, "auditForwardType")
	if forwardType == "" {
		forwardType = "SIEM"
	}
	forwardURL = fetchSettingRaw(ctx, "auditForwardUrl")
	forwardCache.mu.Lock()
	forwardCache.enabled = enabled
	forwardCache.forwardType = forwardType
	forwardCache.forwardURL = forwardURL
	forwardCache.checkedAt = time.Now()
	forwardCache.mu.Unlock()
	return
}

// ForwardAuditEntry 按系统设置异步转发审计日志（Webhook/SIEM 通过 HTTP POST，Syslog 通过 UDP）。
func ForwardAuditEntry(entry map[string]any) {
	forwardAuditEntry(entry)
}

// forwardAuditEntry 按系统设置异步转发审计日志（Webhook/SIEM 通过 HTTP POST，Syslog 通过 UDP）。
func forwardAuditEntry(entry map[string]any) {
	enabled, forwardType, forwardURL := currentAuditForwardConfig()
	if !enabled || strings.TrimSpace(forwardURL) == "" {
		return
	}
	if strings.EqualFold(forwardType, "Kafka") {
		// Kafka 审计事件已由 Producer.Publish 发布到 kcloudde.audit，无需重复处理。
		return
	}
	go func() {
		payload, err := json.Marshal(entry)
		if err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if strings.EqualFold(forwardType, "Syslog") {
			addr := strings.TrimSpace(forwardURL)
			if strings.HasPrefix(addr, "udp://") {
				addr = strings.TrimPrefix(addr, "udp://")
			} else if strings.HasPrefix(addr, "tcp://") {
				addr = strings.TrimPrefix(addr, "tcp://")
			}
			if !strings.Contains(addr, ":") {
				logger.Printf("[security] Syslog 转发地址缺少端口: %s", forwardURL)
				return
			}
			conn, err := net.DialTimeout("udp", addr, 3*time.Second)
			if err != nil {
				logger.Printf("[security] Syslog 转发失败: %v", err)
				return
			}
			defer conn.Close()
			_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
			if _, err := conn.Write(payload); err != nil {
				logger.Printf("[security] Syslog 写入失败: %v", err)
			}
			return
		}
		if _, err := netguard.ValidateURL(ctx, forwardURL); err != nil {
			logger.Printf("[security] 审计转发地址被拒绝: %v", err)
			return
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, forwardURL, bytes.NewReader(payload))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-KubeMan-Event", "audit")
		req.Header.Set("User-Agent", "KubeMan-AuditForwarder/1.0")
		resp, err := netguard.SafeHTTPClient(4 * time.Second).Do(req)
		if err != nil {
			logger.Printf("[security] 审计转发失败: %v", err)
			return
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		if resp.StatusCode >= 300 {
			logger.Printf("[security] 审计转发返回 HTTP %d", resp.StatusCode)
		}
	}()
}
