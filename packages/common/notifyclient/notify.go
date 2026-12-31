package notifyclient

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/middleware"
)

type Event struct {
	Title     string `json:"title"`
	Content   string `json:"content"`
	Component string `json:"componentName,omitempty"`
	Severity  string `json:"severity,omitempty"`
	EventID   string `json:"eventId,omitempty"`
	Cluster   string `json:"cluster,omitempty"`
	Actor     string `json:"actor,omitempty"`
	Channel   string `json:"channel,omitempty"`
}

// Send posts a notification event to the system service. It returns the
// response error when the system service is unavailable or rejects the event.
func Send(ctx context.Context, event Event) error {
	if strings.TrimSpace(event.Title) == "" {
		return nil
	}
	if strings.TrimSpace(event.Actor) == "" {
		event.Actor = "system"
	}
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	target := strings.TrimRight(config.Get("SVC_SYSTEM", "http://127.0.0.1:9011"), "/") + "/internal/notify"
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return &httpStatusError{code: resp.StatusCode}
	}
	return nil
}

type httpStatusError struct{ code int }

func (e *httpStatusError) Error() string {
	return "通知服务返回 HTTP " + strings.TrimSpace(http.StatusText(e.code))
}
