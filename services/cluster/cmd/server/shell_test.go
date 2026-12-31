package main

import (
	"strings"
	"testing"
	"time"
)

func TestShellTicketIsOneTimeAndExpiresWithin60Seconds(t *testing.T) {
	store := newShellTicketStore()
	base := time.Now()
	store.now = func() time.Time { return base }
	ticket, err := store.Issue("c-0123456789abcdef", "orbstack", "alice", []string{"system:authenticated", "github:ops"}, 60*time.Second)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if !strings.HasPrefix(ticket, "kst_") || len(ticket) < 40 {
		t.Fatalf("ticket = %q", ticket)
	}
	record, ok := store.Consume(ticket)
	if !ok || record.ClusterID != "c-0123456789abcdef" || record.Username != "alice" {
		t.Fatalf("first consume = %#v %v", record, ok)
	}
	if _, ok := store.Consume(ticket); ok {
		t.Fatal("ticket must be one-time")
	}
	expiring, err := store.Issue("c-0123456789abcdef", "orbstack", "alice", nil, time.Second)
	if err != nil {
		t.Fatalf("issue expiring: %v", err)
	}
	store.now = func() time.Time { return base.Add(2 * time.Second) }
	if _, ok := store.Consume(expiring); ok {
		t.Fatal("expired shell ticket must be rejected")
	}
}
