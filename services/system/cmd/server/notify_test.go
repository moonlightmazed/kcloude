package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type capturedNotificationAudit struct {
	Actor       string
	Action      string
	ChannelType string
	Name        string
	Cluster     string
	Result      string
}

func useTestNotifyDispatcher(t *testing.T, server *httptest.Server, capture *[]capturedNotificationAudit) func() {
	t.Helper()
	old := defaultNotifyDispatcher
	defaultNotifyDispatcher = &notifyDispatcher{
		httpClient:   server.Client(),
		retryDelay:   time.Millisecond,
		pagerDutyURL: server.URL + "/pagerduty",
		auditHook: func(_ context.Context, event notificationAudit) {
			if capture != nil {
				*capture = append(*capture, capturedNotificationAudit{
					Actor: event.Actor, Action: event.Action, ChannelType: event.ChannelType,
					Name: event.Name, Cluster: event.Cluster, Result: event.Result,
				})
			}
		},
	}
	t.Setenv("ALLOW_PRIVATE_WEBHOOKS", "1")
	t.Setenv("SMS_WEBHOOK_URL", "")
	t.Setenv("SMS_WEBHOOK_TOKEN", "")
	return func() { defaultNotifyDispatcher = old }
}

func TestSendMessageSupportsExtendedChannels(t *testing.T) {
	var mu sync.Mutex
	requests := map[string]map[string]any{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		payload := map[string]any{}
		_ = json.Unmarshal(raw, &payload)
		mu.Lock()
		requests[r.URL.Path] = payload
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	defer useTestNotifyDispatcher(t, server, nil)()
	ctx := context.Background()

	if status, msg := sendMessage(ctx, "Slack", "ops-slack", server.URL+"/slack?token=slack-secret", "标题", "内容"); status != 0 {
		t.Fatalf("Slack send: %d %s", status, msg)
	}
	if status, msg := sendMessage(ctx, "PagerDuty", "ops-pd", "pd-routing-secret", "标题", "内容"); status != 0 {
		t.Fatalf("PagerDuty send: %d %s", status, msg)
	}
	if status, msg := sendMessage(ctx, "WeCom", "ops-wecom", server.URL+"/wecom", "标题", "内容"); status != 0 {
		t.Fatalf("WeCom send: %d %s", status, msg)
	}
	if status, msg := sendMessage(ctx, "Webhook", "ops-webhook", server.URL+"/webhook", "标题", "内容"); status != 0 {
		t.Fatalf("Webhook send: %d %s", status, msg)
	}

	mu.Lock()
	defer mu.Unlock()
	if text, _ := requests["/slack"]["text"].(string); !strings.Contains(text, "标题") {
		t.Fatalf("Slack payload = %#v", requests["/slack"])
	}
	pd := requests["/pagerduty"]
	if pd["routing_key"] != "pd-routing-secret" || pd["event_action"] != "trigger" {
		t.Fatalf("PagerDuty payload = %#v", pd)
	}
	if _, ok := pd["payload"].(map[string]any); !ok {
		t.Fatalf("PagerDuty payload missing payload object: %#v", pd)
	}
	wecom := requests["/wecom"]
	if wecom["msgtype"] != "text" {
		t.Fatalf("WeCom payload = %#v", wecom)
	}
	text, _ := wecom["text"].(map[string]any)
	if content, _ := text["content"].(string); !strings.Contains(content, "标题") || !strings.Contains(content, "内容") {
		t.Fatalf("WeCom text = %#v", text)
	}
	webhook := requests["/webhook"]
	if webhook["event"] != "notification" || webhook["title"] != "标题" || webhook["message"] != "内容" {
		t.Fatalf("Webhook payload = %#v", webhook)
	}

	status, msg := sendMessage(ctx, "短信", "ops-sms", "13800138000", "标题", "内容")
	if status != http.StatusNotImplemented || !strings.Contains(msg, "SMS_WEBHOOK_URL") {
		t.Fatalf("SMS unconfigured = %d %q", status, msg)
	}
}

func TestNotificationRetryRetriesFiveHundredAnd429ThenSucceeds(t *testing.T) {
	var mu sync.Mutex
	attempts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		attempts++
		current := attempts
		mu.Unlock()
		switch current {
		case 1:
			w.WriteHeader(http.StatusInternalServerError)
		case 2:
			w.WriteHeader(http.StatusTooManyRequests)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer server.Close()
	defer useTestNotifyDispatcher(t, server, nil)()

	status, msg := postNotifyJSONWithRetry(context.Background(), server.URL+"/retry?token=super-secret", []byte(`{"ok":true}`), 3)
	if status != 0 {
		t.Fatalf("retry result = %d %s", status, msg)
	}
	mu.Lock()
	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3", attempts)
	}
	attempts = 0
	mu.Unlock()

	badServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		attempts++
		mu.Unlock()
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer badServer.Close()
	status, msg = postNotifyJSONWithRetry(context.Background(), badServer.URL+"/bad", []byte(`{}`), 3)
	if status == 0 {
		t.Fatal("HTTP 400 must fail")
	}
	mu.Lock()
	if attempts != 1 {
		t.Fatalf("HTTP 400 attempts = %d, want 1", attempts)
	}
	mu.Unlock()
	if strings.Contains(msg, "super-secret") {
		t.Fatalf("error leaked secret: %s", msg)
	}
}

func TestNotificationAuditAndErrorsRedactSecrets(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	auditEvents := make([]capturedNotificationAudit, 0)
	defer useTestNotifyDispatcher(t, server, &auditEvents)()
	t.Setenv("SMS_WEBHOOK_URL", server.URL+"/sms?token=super-secret-sms-url")
	t.Setenv("SMS_WEBHOOK_TOKEN", "super-secret-sms-token")
	ctx := context.Background()

	status, msg := sendMessage(ctx, "Slack", "slack", server.URL+"/hook?token=super-secret-slack", "标题", "内容")
	if status == 0 || strings.Contains(msg, "super-secret") {
		t.Fatalf("Slack failure = %d %q", status, msg)
	}
	status, msg = sendMessage(ctx, "PagerDuty", "pd", "super-secret-pd-key", "标题", "内容")
	if status == 0 || strings.Contains(msg, "super-secret") {
		t.Fatalf("PagerDuty failure = %d %q", status, msg)
	}
	status, msg = sendMessage(ctx, "短信", "sms", "13800138000", "标题", "内容")
	if status == 0 || strings.Contains(msg, "super-secret") {
		t.Fatalf("SMS failure = %d %q", status, msg)
	}
	if len(auditEvents) != 3 {
		t.Fatalf("audit events = %#v", auditEvents)
	}
	for _, event := range auditEvents {
		if strings.Contains(event.Result, "super-secret") {
			t.Fatalf("audit leaked secret: %#v", event)
		}
		if !strings.Contains(event.Result, "***") {
			t.Fatalf("audit missing redacted target: %#v", event)
		}
	}
	if got := redactNotificationTarget("Slack", server.URL+"/hook?token=super-secret-slack"); strings.Contains(got, "super-secret") || !strings.Contains(got, "***") {
		t.Fatalf("Slack redaction = %q", got)
	}
	if got := redactNotificationTarget("PagerDuty", "super-secret-pd-key"); got != "***" {
		t.Fatalf("PagerDuty redaction = %q", got)
	}
	if got := redactNotificationTarget("邮件", "alice@example.com"); strings.Contains(got, "alice") || !strings.Contains(got, "@example.com") {
		t.Fatalf("email redaction = %q", got)
	}
}

func TestSendConfiguredNotificationsFiltersByChannelNameAndType(t *testing.T) {
	var mu sync.Mutex
	paths := make([]string, 0)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	defer useTestNotifyDispatcher(t, server, nil)()
	channels := []map[string]any{
		{"name": "ops-slack", "type": "Slack", "target": server.URL + "/slack", "enabled": true},
		{"name": "ops-wecom", "type": "企业微信", "target": server.URL + "/wecom", "enabled": true},
		{"name": "disabled-webhook", "type": "Webhook", "target": server.URL + "/disabled", "enabled": false},
	}
	ctx := context.Background()
	result := sendConfiguredNotificationsFromList(ctx, channels, "标题", "内容", "ops-slack")
	if result["sent"] != 1 || result["failed"] != 0 {
		t.Fatalf("name filter result = %#v", result)
	}
	result = sendConfiguredNotificationsFromList(ctx, channels, "标题", "内容", "wecom")
	if result["sent"] != 1 || result["failed"] != 0 {
		t.Fatalf("type alias filter result = %#v", result)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) != 2 || paths[0] != "/slack" || paths[1] != "/wecom" {
		t.Fatalf("sent paths = %#v", paths)
	}
}

func TestPagerDutyEndpointCanBeOverriddenForReachableTestOrSelfHostedTarget(t *testing.T) {
	var mu sync.Mutex
	paths := make([]string, 0)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	defer useTestNotifyDispatcher(t, server, nil)()
	t.Setenv("PAGERDUTY_EVENTS_URL", server.URL+"/custom-pagerduty")
	if status, msg := sendMessage(context.Background(), "PagerDuty", "pd", "routing-key", "标题", "内容"); status != 0 {
		t.Fatalf("PagerDuty override send: %d %s", status, msg)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) != 1 || paths[0] != "/custom-pagerduty" {
		t.Fatalf("PagerDuty paths = %#v", paths)
	}
}
