package main

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/smtp"
	"os"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/netguard"
	"kcloude/kcloude-common/response"
)

// sendMessage 按渠道类型实际发送一条通知；返回 (0,"") 表示成功。
func sendMessage(ctx context.Context, channelType, channelName, target, subject, content string) (int, string) {
	switch channelType {
	case "Webhook":
		if _, err := netguard.ValidateURL(ctx, target); err != nil {
			return http.StatusBadRequest, "Webhook 目标地址不被允许: " + err.Error()
		}
		payload, _ := json.Marshal(map[string]any{
			"event":     "notification",
			"channel":   channelName,
			"title":     subject,
			"message":   content,
			"timestamp": crud.Now(),
		})
		return postNotifyJSON(ctx, target, payload)
	case "企业微信":
		if _, err := netguard.ValidateURL(ctx, target); err != nil {
			return http.StatusBadRequest, "企业微信 Webhook 地址不被允许: " + err.Error()
		}
		payload, _ := json.Marshal(map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": subject + "\n" + content},
		})
		return postNotifyJSON(ctx, target, payload)
	case "邮件":
		if !strings.Contains(target, "@") {
			return http.StatusBadRequest, "邮件通知目标格式无效"
		}
		if err := sendEmail(ctx, target, subject, content); err != nil {
			if err == errSMTPNotConfigured {
				return http.StatusNotImplemented, err.Error()
			}
			return http.StatusBadGateway, "邮件发送失败: " + err.Error()
		}
		return 0, ""
	case "短信":
		return http.StatusNotImplemented, "短信渠道需要接入短信服务商，当前未配置"
	default:
		return http.StatusNotImplemented, "暂不支持的通知渠道类型: " + channelType
	}
}

// sendNotificationTest 实际发送一条测试通知。
func sendNotificationTest(ctx context.Context, channelType, name, target string) (int, string) {
	return sendMessage(ctx, channelType, name, target, "KubeMan 通知渠道测试", "这是一条来自 KubeMan 平台的通知渠道测试消息（渠道："+name+"）。")
}

// sendConfiguredNotifications 向系统设置中所有启用的通知渠道发送消息。
func sendConfiguredNotifications(ctx context.Context, conn *sql.DB, title, content, channelFilter string) map[string]any {
	channels, err := readListSetting(ctx, conn, "notifyChannels")
	if err != nil {
		return map[string]any{"sent": 0, "failed": 0, "errors": []string{"读取通知渠道失败: " + err.Error()}}
	}
	sent := 0
	failed := 0
	errs := make([]string, 0)
	for _, item := range channels {
		enabled := true
		if v, ok := item["enabled"].(bool); ok {
			enabled = v
		}
		if !enabled {
			continue
		}
		name := valueString(item["name"])
		channelType := valueString(item["type"])
		target := valueString(item["target"])
		if name == "" || channelType == "" || target == "" {
			continue
		}
		if channelFilter != "" && name != channelFilter && channelType != channelFilter {
			continue
		}
		if status, msg := sendMessage(ctx, channelType, name, target, title, content); status != 0 {
			failed++
			errs = append(errs, fmt.Sprintf("%s(%s): %s", name, channelType, msg))
		} else {
			sent++
		}
	}
	return map[string]any{"sent": sent, "failed": failed, "errors": errs}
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
		result := sendConfiguredNotifications(ctx, conn, title, content, valueString(body["channel"]))
		response.OK(c, result)
	}
}

func postNotifyJSON(ctx context.Context, target string, payload []byte) (int, string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(string(payload)))
	if err != nil {
		return http.StatusBadRequest, "通知目标地址无效"
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "KubeMan-Webhook/1.0")
	resp, err := netguard.SafeHTTPClient(5 * time.Second).Do(req)
	if err != nil {
		return http.StatusBadGateway, "通知发送失败: " + err.Error()
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return http.StatusBadGateway, fmt.Sprintf("通知目标返回状态 %d", resp.StatusCode)
	}
	return 0, ""
}

var errSMTPNotConfigured = fmt.Errorf("未配置 SMTP 邮件服务（需要设置 SMTP_HOST/SMTP_PORT/SMTP_USER/SMTP_PASSWORD/SMTP_FROM）")

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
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
	addr := net.JoinHostPort(host, port)
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	var conn net.Conn
	var err error
	if port == "465" {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{ServerName: host})
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return err
	}
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer c.Close()
	if ok, _ := c.Extension("STARTTLS"); ok && port != "465" {
		if err := c.StartTLS(&tls.Config{ServerName: host}); err != nil {
			return err
		}
	}
	if user != "" {
		if ok, _ := c.Extension("AUTH"); ok {
			if err := c.Auth(smtp.PlainAuth("", user, password, host)); err != nil {
				return err
			}
		}
	}
	if err := c.Mail(from); err != nil {
		return err
	}
	if err := c.Rcpt(to); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nDate: %s\r\n\r\n%s\r\n",
		from, to, subject, time.Now().Format(time.RFC1123Z), body)
	if _, err := w.Write([]byte(msg)); err != nil {
		_ = w.Close()
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}
