package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/smtp"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/netguard"
	"kcloude/kcloude-common/response"
)

const (
	defaultPagerDutyEventsURL = "https://events.pagerduty.com/v2/enqueue"
	notificationAttempts      = 3
	defaultNotificationRetry  = 200 * time.Millisecond
)

type notificationAudit struct {
	Actor       string
	Action      string
	ChannelType string
	Name        string
	Target      string
	Cluster     string
	Result      string
	Retries     int
}

type notifyDispatcher struct {
	httpClient   *http.Client
	auditHook    func(context.Context, notificationAudit)
	retryDelay   time.Duration
	pagerDutyURL string
}

var defaultNotifyDispatcher = &notifyDispatcher{
	retryDelay:   defaultNotificationRetry,
	pagerDutyURL: defaultPagerDutyEventsURL,
}

type notificationMetadata struct {
	Actor   string
	Cluster string
	EventID string
}

type notificationMetadataKey struct{}

func withNotificationMetadata(ctx context.Context, actor, cluster, eventID string) context.Context {
	return context.WithValue(ctx, notificationMetadataKey{}, notificationMetadata{
		Actor: strings.TrimSpace(actor), Cluster: strings.TrimSpace(cluster), EventID: strings.TrimSpace(eventID),
	})
}

func notificationContext(ctx context.Context) notificationMetadata {
	meta, _ := ctx.Value(notificationMetadataKey{}).(notificationMetadata)
	if meta.Actor == "" {
		meta.Actor = middleware.ActorFromContext(ctx)
	}
	if meta.Actor == "" {
		meta.Actor = "system"
	}
	return meta
}

func normalizeChannelType(channelType string) string {
	switch strings.ToLower(strings.TrimSpace(channelType)) {
	case "邮件", "email", "e-mail", "mail":
		return "邮件"
	case "webhook":
		return "Webhook"
	case "企业微信", "wecom", "wechat", "weixin":
		return "企业微信"
	case "slack":
		return "Slack"
	case "pagerduty", "pager-duty", "pager duty":
		return "PagerDuty"
	case "短信", "sms":
		return "短信"
	default:
		return strings.TrimSpace(channelType)
	}
}

func redactNotificationTarget(channelType, target string) string {
	channelType = normalizeChannelType(channelType)
	target = strings.TrimSpace(target)
	switch channelType {
	case "邮件":
		at := strings.LastIndex(target, "@")
		if at <= 0 || at == len(target)-1 {
			return "***"
		}
		return target[:1] + "***" + target[at:]
	case "PagerDuty", "短信":
		return "***"
	case "Webhook", "企业微信", "Slack":
		parsed, err := url.Parse(target)
		if err != nil || parsed.Scheme == "" || parsed.Host == "" {
			return "***"
		}
		return parsed.Scheme + "://" + parsed.Host + "/***"
	default:
		return "***"
	}
}

func (d *notifyDispatcher) client() *http.Client {
	if d != nil && d.httpClient != nil {
		return d.httpClient
	}
	return netguard.SafeHTTPClient(5 * time.Second)
}

func (d *notifyDispatcher) delay(attempt int) time.Duration {
	base := defaultNotificationRetry
	if d != nil && d.retryDelay > 0 {
		base = d.retryDelay
	}
	delay := base
	for i := 1; i < attempt; i++ {
		delay *= 2
	}
	return delay
}

func (d *notifyDispatcher) sleep(ctx context.Context, duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// postNotifyJSON 发送单次 JSON POST，保留旧调用语义并使用统一脱敏错误。
func postNotifyJSON(ctx context.Context, target string, payload []byte) (int, string) {
	return defaultNotifyDispatcher.postJSON(ctx, target, payload, nil, 1)
}

func postNotifyJSONWithRetry(ctx context.Context, target string, payload []byte, maxAttempts int) (int, string) {
	return defaultNotifyDispatcher.postJSON(ctx, target, payload, nil, maxAttempts)
}

func (d *notifyDispatcher) postJSON(ctx context.Context, target string, payload []byte, headers map[string]string, maxAttempts int) (int, string) {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	if _, err := netguard.ValidateURL(ctx, target); err != nil {
		return http.StatusBadRequest, "通知目标地址不被允许: " + err.Error()
	}
	redacted := redactNotificationTarget("Webhook", target)
	lastStatus := 0
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(payload))
		if err != nil {
			return http.StatusBadRequest, "通知目标地址无效（" + redacted + "）"
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "Kcloude-Webhook/1.0")
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		resp, requestErr := d.client().Do(req)
		if requestErr != nil {
			lastStatus = http.StatusBadGateway
			if attempt < maxAttempts && !d.sleep(ctx, d.delay(attempt)) {
				return http.StatusGatewayTimeout, "通知发送已取消（目标 " + redacted + "）"
			}
			continue
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		_ = resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return 0, ""
		}
		lastStatus = resp.StatusCode
		retryable := resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		if !retryable || attempt == maxAttempts {
			return http.StatusBadGateway, fmt.Sprintf("通知目标返回状态 %d", resp.StatusCode)
		}
		if !d.sleep(ctx, d.delay(attempt)) {
			return http.StatusGatewayTimeout, "通知发送已取消（目标 " + redacted + "）"
		}
	}
	if lastStatus == http.StatusBadGateway {
		return http.StatusBadGateway, "通知发送失败（目标 " + redacted + "）"
	}
	return http.StatusGatewayTimeout, "通知发送失败（目标 " + redacted + "）"
}

func (d *notifyDispatcher) sendMessage(ctx context.Context, channelType, channelName, target, subject, content string) (int, string) {
	channelType = normalizeChannelType(channelType)
	meta := notificationContext(ctx)
	switch channelType {
	case "Webhook":
		payload, _ := json.Marshal(map[string]any{
			"event":     "notification",
			"channel":   channelName,
			"title":     subject,
			"message":   content,
			"timestamp": crud.Now(),
		})
		status, message := d.postJSON(ctx, target, payload, nil, notificationAttempts)
		d.emitAudit(ctx, meta.Actor, "通知发送", channelType, channelName, target, meta.Cluster, status, message, notificationAttempts)
		return status, message
	case "企业微信":
		payload, _ := json.Marshal(map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": subject + "\n" + content},
		})
		status, message := d.postJSON(ctx, target, payload, nil, notificationAttempts)
		d.emitAudit(ctx, meta.Actor, "通知发送", channelType, channelName, target, meta.Cluster, status, message, notificationAttempts)
		return status, message
	case "Slack":
		payload, _ := json.Marshal(map[string]any{"text": "*" + subject + "*\n" + content})
		status, message := d.postJSON(ctx, target, payload, nil, notificationAttempts)
		d.emitAudit(ctx, meta.Actor, "通知发送", channelType, channelName, target, meta.Cluster, status, message, notificationAttempts)
		return status, message
	case "PagerDuty":
		if strings.TrimSpace(target) == "" {
			d.emitAudit(ctx, meta.Actor, "通知发送", channelType, channelName, target, meta.Cluster, http.StatusBadRequest, "PagerDuty routing key 不能为空", 0)
			return http.StatusBadRequest, "PagerDuty routing key 不能为空"
		}
		destination := strings.TrimSpace(os.Getenv("PAGERDUTY_EVENTS_URL"))
		if destination == "" {
			destination = strings.TrimSpace(d.pagerDutyURL)
		}
		if destination == "" {
			destination = defaultPagerDutyEventsURL
		}
		payload, _ := json.Marshal(map[string]any{
			"routing_key":  target,
			"event_action": "trigger",
			"payload": map[string]any{
				"summary":  subject,
				"source":   "Kcloude",
				"severity": "error",
				"custom_details": map[string]any{
					"message":   content,
					"timestamp": crud.Now(),
				},
			},
		})
		status, message := d.postJSON(ctx, destination, payload, nil, notificationAttempts)
		d.emitAudit(ctx, meta.Actor, "通知发送", channelType, channelName, target, meta.Cluster, status, message, notificationAttempts)
		return status, message
	case "短信":
		webhook := strings.TrimSpace(os.Getenv("SMS_WEBHOOK_URL"))
		if webhook == "" {
			message := "短信渠道依赖未配置：需要设置 SMS_WEBHOOK_URL（可选 SMS_WEBHOOK_TOKEN）"
			d.emitAudit(ctx, meta.Actor, "通知发送", channelType, channelName, target, meta.Cluster, http.StatusNotImplemented, message, 0)
			return http.StatusNotImplemented, message
		}
		payload, _ := json.Marshal(map[string]any{
			"to":      strings.TrimSpace(target),
			"content": subject + "\n" + content,
		})
		headers := map[string]string{}
		if token := strings.TrimSpace(os.Getenv("SMS_WEBHOOK_TOKEN")); token != "" {
			headers["Authorization"] = "Bearer " + token
		}
		status, message := d.postJSON(ctx, webhook, payload, headers, notificationAttempts)
		d.emitAudit(ctx, meta.Actor, "通知发送", channelType, channelName, target, meta.Cluster, status, message, notificationAttempts)
		return status, message
	case "邮件":
		if !strings.Contains(target, "@") {
			d.emitAudit(ctx, meta.Actor, "通知发送", channelType, channelName, target, meta.Cluster, http.StatusBadRequest, "邮件通知目标格式无效", 0)
			return http.StatusBadRequest, "邮件通知目标格式无效"
		}
		if err := sendEmail(ctx, target, subject, content); err != nil {
			status := http.StatusBadGateway
			message := "邮件发送失败: " + err.Error()
			if err == errSMTPNotConfigured {
				status = http.StatusNotImplemented
				message = err.Error()
			}
			d.emitAudit(ctx, meta.Actor, "通知发送", channelType, channelName, target, meta.Cluster, status, message, 0)
			return status, message
		}
		d.emitAudit(ctx, meta.Actor, "通知发送", channelType, channelName, target, meta.Cluster, 0, "成功", 0)
		return 0, ""
	default:
		message := "暂不支持的通知渠道类型: " + channelType
		d.emitAudit(ctx, meta.Actor, "通知发送", channelType, channelName, target, meta.Cluster, http.StatusNotImplemented, message, 0)
		return http.StatusNotImplemented, message
	}
}

func sendMessage(ctx context.Context, channelType, channelName, target, subject, content string) (int, string) {
	return defaultNotifyDispatcher.sendMessage(ctx, channelType, channelName, target, subject, content)
}

func (d *notifyDispatcher) emitAudit(ctx context.Context, actor, action, channelType, name, target, cluster string, status int, message string, retries int) {
	redacted := redactNotificationTarget(channelType, target)
	resultText := message
	if status == 0 {
		resultText = "成功"
	}
	audit := notificationAudit{
		Actor:       actor,
		Action:      action,
		ChannelType: channelType,
		Name:        name,
		Target:      redacted,
		Cluster:     cluster,
		Result:      fmt.Sprintf("target=%s; result=%s; retries=%d", redacted, resultText, retries),
		Retries:     retries,
	}
	if d != nil && d.auditHook != nil {
		d.auditHook(ctx, audit)
		return
	}
	go writeNotificationAudit(context.Background(), audit)
}

func auditNotificationSend(ctx context.Context, actor, action, channelType, name, cluster, result string) {
	defaultNotifyDispatcher.emitAudit(ctx, actor, action, channelType, name, "", cluster, 0, result, 0)
}

func writeNotificationAudit(ctx context.Context, event notificationAudit) {
	target := strings.TrimRight(config.Get("SVC_SECURITY", "http://127.0.0.1:9006"), "/")
	payload, _ := json.Marshal(map[string]any{
		"actor":       event.Actor,
		"user":        event.Actor,
		"action":      event.Action,
		"resource":    "notification:" + event.ChannelType,
		"result":      event.Result,
		"detail":      fmt.Sprintf("channel=%s; name=%s; cluster=%s; %s", event.ChannelType, event.Name, event.Cluster, event.Result),
		"channelType": event.ChannelType,
		"channelName": event.Name,
	})
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, target+"/internal/audit", bytes.NewReader(payload))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		logger.Printf("[system] 写入通知审计失败: %v", err)
		return
	}
	_ = resp.Body.Close()
}

// sendNotificationTest 实际发送一条测试通知。
func sendNotificationTest(ctx context.Context, channelType, name, target string) (int, string) {
	return sendMessage(ctx, channelType, name, target, "KubeMan 通知渠道测试", "这是一条来自 KubeMan 平台的通知渠道测试消息（渠道："+name+"）。")
}

func recordNotificationTestResult(ctx context.Context, conn *sql.DB, name, channelType, target string, enabled bool, status, message string) ([]map[string]any, error) {
	channels, err := readListSetting(ctx, conn, "notifyChannels")
	if err != nil {
		return nil, err
	}
	now := crud.Now()
	updated := map[string]any{
		"name":        name,
		"type":        channelType,
		"target":      target,
		"enabled":     enabled,
		"test":        status,
		"testedAt":    now,
		"testMessage": message,
	}
	found := false
	for i, item := range channels {
		if valueString(item["name"]) == name {
			if status != "成功" {
				updated["enabled"] = item["enabled"]
				updated["type"] = valueString(item["type"])
				updated["target"] = valueString(item["target"])
			}
			channels[i] = updated
			found = true
			break
		}
	}
	if !found && status == "成功" {
		channels = append(channels, updated)
		found = true
	}
	if !found {
		return channels, nil
	}
	if err := writeSetting(ctx, conn, "notifyChannels", "notify", channels); err != nil {
		return nil, err
	}
	return channels, nil
}

func channelMatchesFilter(channel map[string]any, filter string) bool {
	filter = strings.TrimSpace(filter)
	if filter == "" {
		return true
	}
	name := valueString(channel["name"])
	channelType := valueString(channel["type"])
	if strings.EqualFold(name, filter) || strings.EqualFold(channelType, filter) {
		return true
	}
	return strings.EqualFold(normalizeChannelType(channelType), normalizeChannelType(filter))
}

func sendConfiguredNotificationsFromList(ctx context.Context, channels []map[string]any, title, content, channelFilter string) map[string]any {
	sent := 0
	failed := 0
	failures := make([]string, 0)
	filter := strings.TrimSpace(channelFilter)
	for _, item := range channels {
		enabled := true
		if value, ok := item["enabled"].(bool); ok {
			enabled = value
		}
		if !enabled || !channelMatchesFilter(item, filter) {
			continue
		}
		name := valueString(item["name"])
		channelType := valueString(item["type"])
		target := valueString(item["target"])
		if name == "" || channelType == "" || target == "" {
			continue
		}
		if status, message := sendMessage(ctx, channelType, name, target, title, content); status != 0 {
			failed++
			failures = append(failures, fmt.Sprintf("%s(%s): %s", name, normalizeChannelType(channelType), message))
		} else {
			sent++
		}
	}
	return map[string]any{"sent": sent, "failed": failed, "errors": failures}
}

// sendConfiguredNotifications 向系统设置中所有启用的通知渠道发送消息。
func sendConfiguredNotifications(ctx context.Context, conn *sql.DB, title, content, channelFilter string) map[string]any {
	channels, err := readListSetting(ctx, conn, "notifyChannels")
	if err != nil {
		return map[string]any{"sent": 0, "failed": 0, "errors": []string{"读取通知渠道失败: " + err.Error()}}
	}
	return sendConfiguredNotificationsFromList(ctx, channels, title, content, channelFilter)
}

func notifyInternalHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		body, err := decodeBody(c)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		title := valueString(body["title"])
		content := valueString(body["content"])
		if title == "" {
			response.Fail(c, http.StatusBadRequest, "缺少通知标题")
			return
		}
		requestCtx := withNotificationMetadata(
			ctx,
			valueString(body["actor"]),
			valueString(body["cluster"]),
			valueString(body["eventId"]),
		)
		result := sendConfiguredNotifications(requestCtx, conn, title, content, valueString(body["channel"]))
		if notification, err := createUserNotification(ctx, conn, title, content, valueString(body["componentName"]), valueString(body["severity"]), valueString(body["eventId"]), valueString(body["cluster"]), valueString(body["actor"])); err != nil {
			logger.Printf("[system] 保存用户通知失败: %v", err)
		} else {
			result["notification"] = notification
		}
		response.OK(c, result)
	}
}

var errSMTPNotConfigured = fmt.Errorf("未配置 SMTP 邮件服务（需要设置 SMTP_HOST/SMTP_PORT/SMTP_USER/SMTP_PASSWORD/SMTP_FROM）")

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func sendEmail(ctx context.Context, to, subject, body string) error {
	host := envOr("SMTP_HOST", "")
	if host == "" {
		return errSMTPNotConfigured
	}
	port := envOr("SMTP_PORT", "587")
	user := envOr("SMTP_USER", "")
	password := envOr("SMTP_PASSWORD", "")
	from := envOr("SMTP_FROM", user)
	if from == "" {
		return fmt.Errorf("未配置 SMTP_FROM 发件人地址")
	}
	address := net.JoinHostPort(host, port)
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	var conn net.Conn
	var err error
	if port == "465" {
		conn, err = tls.DialWithDialer(dialer, "tcp", address, &tls.Config{ServerName: host})
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", address)
	}
	if err != nil {
		return err
	}
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer client.Close()
	if ok, _ := client.Extension("STARTTLS"); ok && port != "465" {
		if err := client.StartTLS(&tls.Config{ServerName: host}); err != nil {
			return err
		}
	}
	if user != "" {
		if ok, _ := client.Extension("AUTH"); ok {
			if err := client.Auth(smtp.PlainAuth("", user, password, host)); err != nil {
				return err
			}
		}
	}
	if err := client.Mail(from); err != nil {
		return err
	}
	if err := client.Rcpt(to); err != nil {
		return err
	}
	writer, err := client.Data()
	if err != nil {
		return err
	}
	encodedSubject := mime.QEncoding.Encode("utf-8", subject)
	message := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nDate: %s\r\n\r\n%s\r\n",
		from, to, encodedSubject, time.Now().Format(time.RFC1123Z), body)
	if _, err := writer.Write([]byte(message)); err != nil {
		_ = writer.Close()
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}
	return client.Quit()
}
