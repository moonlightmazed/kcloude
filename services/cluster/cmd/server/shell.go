package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/adaptor"

	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/tunnel"
)

const shellTicketTTL = 60 * time.Second

type shellTicketRecord struct {
	ClusterID   string
	ClusterName string
	Username    string
	Groups      []string
	ExpiresAt   time.Time
}

type shellTicketStore struct {
	mu      sync.Mutex
	tickets map[string]shellTicketRecord
	now     func() time.Time
}

func newShellTicketStore() *shellTicketStore {
	return &shellTicketStore{tickets: map[string]shellTicketRecord{}, now: time.Now}
}

var clusterShellTickets = newShellTicketStore()

func (s *shellTicketStore) Issue(clusterID, clusterName, username string, groups []string, ttl time.Duration) (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	ticket := "kst_" + hex.EncodeToString(buf)
	now := s.now()
	cleanGroups := make([]string, 0, len(groups))
	seen := map[string]bool{}
	for _, group := range groups {
		group = strings.TrimSpace(group)
		if group == "" || seen[group] {
			continue
		}
		seen[group] = true
		cleanGroups = append(cleanGroups, group)
	}
	s.mu.Lock()
	// Opportunistically remove expired tickets so a long-running service
	// cannot accumulate unused entries.
	for key, record := range s.tickets {
		if !now.Before(record.ExpiresAt) {
			delete(s.tickets, key)
		}
	}
	s.tickets[ticket] = shellTicketRecord{
		ClusterID: clusterID, ClusterName: clusterName, Username: username,
		Groups: cleanGroups, ExpiresAt: now.Add(ttl),
	}
	s.mu.Unlock()
	return ticket, nil
}

func (s *shellTicketStore) Consume(ticket string) (shellTicketRecord, bool) {
	ticket = strings.TrimSpace(ticket)
	if ticket == "" {
		return shellTicketRecord{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.tickets[ticket]
	if !ok {
		return shellTicketRecord{}, false
	}
	delete(s.tickets, ticket)
	if !s.now().Before(record.ExpiresAt) {
		return shellTicketRecord{}, false
	}
	return record, true
}

func shellTicketAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	clusterID := crud.TextField(a.Current, "clusterId")
	clusterName := crud.TextField(a.Current, "name")
	username := middleware.ActorFromContext(ctx)
	if clusterID == "" || username == "" {
		return nil, fmt.Errorf("缺少集群标识或当前用户")
	}
	groups := []string{"system:authenticated"}
	if identity := middleware.IdentityFromContext(ctx); identity != nil {
		groups = append(groups, identity.Groups...)
	}
	if middleware.IsAdminContext(ctx) {
		groups = append(groups, "system:masters")
	}
	ticket, err := clusterShellTickets.Issue(clusterID, clusterName, username, groups, shellTicketTTL)
	if err != nil {
		return nil, err
	}
	if a.Request != nil {
		a.Request.Response.Header.Set("Cache-Control", manifestNoCacheHeader)
		a.Request.Response.Header.Set("Pragma", "no-cache")
	}
	wsPath := "/v1/cluster-shell?ticket=" + ticket
	wsBase := publicManifestBaseURL()
	if strings.HasPrefix(strings.ToLower(wsBase), "https://") {
		wsBase = "wss://" + wsBase[len("https://"):]
	} else if strings.HasPrefix(strings.ToLower(wsBase), "http://") {
		wsBase = "ws://" + wsBase[len("http://"):]
	}
	return map[string]any{
		"clusterId":   clusterID,
		"clusterName": clusterName,
		"ticket":      ticket,
		"wsPath":      wsPath,
		"wsUrl":       wsBase + wsPath,
		"expiresAt":   time.Now().UTC().Add(shellTicketTTL).Format(time.RFC3339),
		"expiresIn":   60,
	}, nil
}

func clusterShellHandler(conn *sql.DB, registry *agentRegistry) app.HandlerFunc {
	return adaptor.HertzHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		record, ok := clusterShellTickets.Consume(r.URL.Query().Get("ticket"))
		if !ok {
			http.Error(w, "shell ticket 无效、已使用或已过期", http.StatusUnauthorized)
			return
		}
		connection := registry.Get(record.ClusterID)
		if connection == nil || connection.session == nil {
			http.Error(w, "集群 Agent 未连接", http.StatusServiceUnavailable)
			return
		}
		ws, err := tunnel.AcceptConn(w, r)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		transport := tunnel.NewTransport(func() (*tunnel.Session, error) {
			return connection.session, nil
		})
		client := &http.Client{Transport: transport, Timeout: 65 * time.Second}
		for {
			_, data, err := tunnel.ReadMessage(context.Background(), ws)
			if err != nil {
				return
			}
			command := strings.TrimSpace(string(data))
			if strings.HasPrefix(command, "{") {
				var input struct {
					Command string `json:"command"`
				}
				if json.Unmarshal(data, &input) == nil && strings.TrimSpace(input.Command) != "" {
					command = strings.TrimSpace(input.Command)
				}
			}
			payload, _ := json.Marshal(map[string]any{
				"command": command, "asUser": record.Username, "asGroups": record.Groups,
			})
			ctx, cancel := context.WithTimeout(context.Background(), 65*time.Second)
			req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://agent.internal/__kcloude/kubectl", bytes.NewReader(payload))
			req.Header.Set("Content-Type", "application/json")
			resp, requestErr := client.Do(req)
			result := map[string]any{"type": "result"}
			if requestErr != nil {
				cancel()
				result["error"] = "集群 Agent 执行失败: " + requestErr.Error()
				result["exitCode"] = -1
			} else {
				body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
				_ = resp.Body.Close()
				cancel()
				_ = json.Unmarshal(body, &result)
				result["type"] = "result"
				if resp.StatusCode >= 300 {
					if targetName(result["error"]) == "" {
						result["error"] = fmt.Sprintf("kubectl 请求失败: HTTP %d", resp.StatusCode)
					}
					result["exitCode"] = -1
				}
			}
			encoded, _ := json.Marshal(result)
			if err := tunnel.WriteText(context.Background(), ws, encoded); err != nil {
				return
			}
		}
	}))
}
