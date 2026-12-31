package main

import (
	"testing"
	"time"

	"kcloude/kcloude-common/tunnel"
)

func TestAgentRegistryReplacesOldSessionAndIgnoresStaleClose(t *testing.T) {
	registry := newAgentRegistry()
	oldSession := &tunnel.Session{}
	newSession := &tunnel.Session{}
	now := time.Now()
	if previous := registry.Replace("c-1111111111111111", oldSession, "agent-cluster", agentConnectionInfo{AgentVersion: "v1"}); previous != nil {
		t.Fatal("first connection should not replace anything")
	}
	previous := registry.Replace("c-1111111111111111", newSession, "agent-cluster", agentConnectionInfo{AgentVersion: "v2"})
	if previous == nil || previous.session != oldSession {
		t.Fatalf("replacement must return old session, got %#v", previous)
	}
	registry.RemoveIfCurrent("c-1111111111111111", oldSession)
	connection := registry.Get("c-1111111111111111")
	if connection == nil || connection.session != newSession {
		t.Fatal("closing the replaced old session must not remove the latest session")
	}
	if !registry.Touch("c-1111111111111111", newSession, now) {
		t.Fatal("touching the current session should succeed")
	}
	if connection.lastHeartbeat.Before(now) {
		t.Fatalf("lastHeartbeat = %v, want >= %v", connection.lastHeartbeat, now)
	}
}

func TestAgentRegistryExpiresSilentSessionAfterCutoff(t *testing.T) {
	registry := newAgentRegistry()
	session := &tunnel.Session{}
	now := time.Now()
	registry.Replace("c-2222222222222222", session, "silent", agentConnectionInfo{})
	registry.Touch("c-2222222222222222", session, now.Add(-46*time.Second))
	stale := registry.Expire(now.Add(-45 * time.Second))
	if len(stale) != 1 || stale[0].clusterID != "c-2222222222222222" {
		t.Fatalf("stale = %#v", stale)
	}
	if got := registry.Get("c-2222222222222222"); got != nil {
		t.Fatal("expired session must be removed from the registry")
	}
	if registry.Touch("c-2222222222222222", session, now) {
		t.Fatal("an expired session must not be revived by a late heartbeat")
	}
}

func TestDisconnectAgentSessionRemovesAndClosesCurrentConnection(t *testing.T) {
	registry := newAgentRegistry()
	session := &tunnel.Session{}
	registry.Replace("c-3333333333333333", session, "reset", agentConnectionInfo{})
	disconnectAgentSession(registry, "c-3333333333333333")
	if registry.Get("c-3333333333333333") != nil {
		t.Fatal("disconnectAgentSession must remove the active session")
	}
}
