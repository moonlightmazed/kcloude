package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/adaptor"

	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
	"kcloude/kcloude-common/tunnel"
)

type clusterEvent struct {
	Type      string `json:"type"`
	Resource  string `json:"resource,omitempty"`
	Reason    string `json:"reason,omitempty"`
	ClusterID string `json:"clusterId,omitempty"`
	Timestamp string `json:"timestamp"`
}

type eventTicket struct {
	clusterID string
	username  string
	expiresAt time.Time
}

type clusterEventHub struct {
	mu          sync.RWMutex
	subscribers map[string]map[chan clusterEvent]struct{}
	tickets     map[string]eventTicket
}

var clusterEventHubInstance = newClusterEventHub()

func newClusterEventHub() *clusterEventHub {
	return &clusterEventHub{
		subscribers: map[string]map[chan clusterEvent]struct{}{},
		tickets:     map[string]eventTicket{},
	}
}

func (h *clusterEventHub) Subscribe(clusterID string) (<-chan clusterEvent, func()) {
	ch := make(chan clusterEvent, 64)
	h.mu.Lock()
	if h.subscribers[clusterID] == nil {
		h.subscribers[clusterID] = map[chan clusterEvent]struct{}{}
	}
	h.subscribers[clusterID][ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		if set := h.subscribers[clusterID]; set != nil {
			delete(set, ch)
			if len(set) == 0 {
				delete(h.subscribers, clusterID)
			}
		}
		h.mu.Unlock()
	}
}

func (h *clusterEventHub) Publish(clusterID, reason, resource string) {
	event := clusterEvent{
		Type: "resource-changed", Resource: strings.TrimSpace(resource),
		Reason: strings.TrimSpace(reason), ClusterID: clusterID,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for ch := range h.subscribers[clusterID] {
		select {
		case ch <- event:
		default:
			// A slow browser must not block Agent events or other subscribers.
			// The frontend still refreshes after reconnect/poll.
		}
	}
}

func (h *clusterEventHub) IssueTicket(clusterID, username string) (string, error) {
	ticket, err := generateSecret("ket_")
	if err != nil {
		return "", err
	}
	h.mu.Lock()
	now := time.Now()
	for key, value := range h.tickets {
		if !now.Before(value.expiresAt) {
			delete(h.tickets, key)
		}
	}
	h.tickets[ticket] = eventTicket{clusterID: clusterID, username: username, expiresAt: now.Add(time.Minute)}
	h.mu.Unlock()
	return ticket, nil
}

func (h *clusterEventHub) ConsumeTicket(ticket string) (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	value, ok := h.tickets[strings.TrimSpace(ticket)]
	if !ok {
		return "", false
	}
	delete(h.tickets, ticket)
	if !time.Now().Before(value.expiresAt) {
		return "", false
	}
	return value.clusterID, true
}

func clusterEventsTicketHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		ref := strings.TrimSpace(string(c.Query("cluster")))
		if ref == "" {
			ref = strings.TrimSpace(string(c.Query("clusterId")))
		}
		_, cluster, err := resolveClusterRef(ctx, conn, ref)
		if err != nil {
			response.Fail(c, http.StatusNotFound, err.Error())
			return
		}
		clusterID := targetName(cluster["clusterId"])
		username := strings.TrimSpace(string(c.GetHeader(middleware.HeaderAuthUser)))
		ticket, err := clusterEventHubInstance.IssueTicket(clusterID, username)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "签发事件订阅 ticket 失败")
			return
		}
		path := "/v1/k8s-events?ticket=" + ticket
		wsBase := publicManifestBaseURL()
		if strings.HasPrefix(strings.ToLower(wsBase), "https://") {
			wsBase = "wss://" + wsBase[len("https://"):]
		} else if strings.HasPrefix(strings.ToLower(wsBase), "http://") {
			wsBase = "ws://" + wsBase[len("http://"):]
		}
		c.Response.Header.Set("Cache-Control", manifestNoCacheHeader)
		response.OK(c, map[string]any{
			"clusterId": clusterID, "ticket": ticket, "wsPath": path, "wsUrl": wsBase + path,
			"expiresAt": time.Now().UTC().Add(time.Minute).Format(time.RFC3339),
		})
	}
}

func clusterEventsWSHandler() app.HandlerFunc {
	return adaptor.HertzHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clusterID, ok := clusterEventHubInstance.ConsumeTicket(r.URL.Query().Get("ticket"))
		if !ok {
			http.Error(w, "event ticket 无效、已使用或已过期", http.StatusUnauthorized)
			return
		}
		ws, err := tunnel.AcceptConn(w, r)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		events, unsubscribe := clusterEventHubInstance.Subscribe(clusterID)
		defer unsubscribe()
		connected, _ := json.Marshal(clusterEvent{Type: "connected", ClusterID: clusterID, Timestamp: time.Now().UTC().Format(time.RFC3339)})
		if err := tunnel.WriteText(context.Background(), ws, connected); err != nil {
			return
		}
		ticker := time.NewTicker(25 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case event := <-events:
				raw, _ := json.Marshal(event)
				writeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				err := tunnel.WriteText(writeCtx, ws, raw)
				cancel()
				if err != nil {
					return
				}
			case <-ticker.C:
				ping, _ := json.Marshal(clusterEvent{Type: "ping", ClusterID: clusterID, Timestamp: time.Now().UTC().Format(time.RFC3339)})
				writeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				err := tunnel.WriteText(writeCtx, ws, ping)
				cancel()
				if err != nil {
					return
				}
			}
		}
	}))
}
