package main

import (
	"testing"
	"time"
)

func TestClusterEventHubPublishesAndConsumesTicket(t *testing.T) {
	hub := newClusterEventHub()
	ch, unsubscribe := hub.Subscribe("c-0123456789abcdef")
	defer unsubscribe()
	hub.Publish("c-0123456789abcdef", "resource-changed", "deployments")
	select {
	case event := <-ch:
		if event.Resource != "deployments" || event.Type != "resource-changed" {
			t.Fatalf("event = %#v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("subscriber did not receive event")
	}
	ticket, err := hub.IssueTicket("c-0123456789abcdef", "alice")
	if err != nil {
		t.Fatalf("issue ticket: %v", err)
	}
	if clusterID, ok := hub.ConsumeTicket(ticket); !ok || clusterID != "c-0123456789abcdef" {
		t.Fatalf("consume ticket = %q %v", clusterID, ok)
	}
	if _, ok := hub.ConsumeTicket(ticket); ok {
		t.Fatal("event ticket must be one-time")
	}
}
