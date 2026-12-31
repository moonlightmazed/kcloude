package main

import (
	"strings"
	"sync"
	"time"

	"kcloude/kcloude-common/tunnel"
)

type agentConnectionInfo struct {
	AgentVersion      string   `json:"agentVersion"`
	KubernetesVersion string   `json:"kubernetesVersion"`
	NodeCount         int      `json:"nodeCount"`
	Capabilities      []string `json:"capabilities"`
	APIServerURL      string   `json:"apiServerURL,omitempty"`
	CAData            string   `json:"caData,omitempty"`
}

type agentConnection struct {
	session       *tunnel.Session
	clusterID     string
	clusterName   string
	info          agentConnectionInfo
	connectedAt   time.Time
	lastHeartbeat time.Time
}

type agentRegistry struct {
	mu          sync.RWMutex
	byClusterID map[string]*agentConnection
}

var clusterAgentRegistry = newAgentRegistry()

func newAgentRegistry() *agentRegistry {
	return &agentRegistry{byClusterID: map[string]*agentConnection{}}
}

func (r *agentRegistry) Replace(clusterID string, session *tunnel.Session, clusterName string, info agentConnectionInfo) *agentConnection {
	now := time.Now()
	connection := &agentConnection{
		session:       session,
		clusterID:     clusterID,
		clusterName:   clusterName,
		info:          info,
		connectedAt:   now,
		lastHeartbeat: now,
	}
	r.mu.Lock()
	previous := r.byClusterID[clusterID]
	r.byClusterID[clusterID] = connection
	r.mu.Unlock()
	return previous
}

func (r *agentRegistry) Get(clusterID string) *agentConnection {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.byClusterID[clusterID]
}

func (r *agentRegistry) RemoveIfCurrent(clusterID string, session *tunnel.Session) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	current := r.byClusterID[clusterID]
	if current == nil || current.session != session {
		return false
	}
	delete(r.byClusterID, clusterID)
	return true
}

func (r *agentRegistry) Touch(clusterID string, session *tunnel.Session, at time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	current := r.byClusterID[clusterID]
	if current == nil || current.session != session {
		return false
	}
	current.lastHeartbeat = at
	return true
}

func (r *agentRegistry) UpdateInfo(clusterID string, session *tunnel.Session, info agentConnectionInfo) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	current := r.byClusterID[clusterID]
	if current == nil || current.session != session {
		return false
	}
	current.info.AgentVersion = info.AgentVersion
	current.info.KubernetesVersion = info.KubernetesVersion
	current.info.NodeCount = info.NodeCount
	current.info.Capabilities = cleanCapabilities(info.Capabilities)
	return true
}

func (r *agentRegistry) Expire(cutoff time.Time) []*agentConnection {
	r.mu.Lock()
	defer r.mu.Unlock()
	stale := make([]*agentConnection, 0)
	for clusterID, connection := range r.byClusterID {
		if connection.lastHeartbeat.Before(cutoff) {
			delete(r.byClusterID, clusterID)
			stale = append(stale, connection)
		}
	}
	return stale
}

func (r *agentRegistry) Resolver(clusterID string) func() (*tunnel.Session, error) {
	return func() (*tunnel.Session, error) {
		connection := r.Get(clusterID)
		if connection == nil || connection.session == nil {
			return nil, errAgentOffline
		}
		return connection.session, nil
	}
}

func disconnectAgentSession(registry *agentRegistry, clusterID string) {
	if registry == nil {
		return
	}
	connection := registry.Get(clusterID)
	if connection == nil {
		return
	}
	if registry.RemoveIfCurrent(clusterID, connection.session) && connection.session != nil {
		go func() { _ = connection.session.Close() }()
	}
}

type agentOfflineError struct{}

func (agentOfflineError) Error() string { return "集群 Agent 未连接" }

var errAgentOffline = agentOfflineError{}

func bearerToken(header string) string {
	header = strings.TrimSpace(header)
	if len(header) >= 7 && strings.EqualFold(header[:7], "Bearer ") {
		return strings.TrimSpace(header[7:])
	}
	return ""
}
