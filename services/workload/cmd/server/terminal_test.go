package main

import "testing"

func TestPodTerminalTicketIsOneTime(t *testing.T) {
	store := newPodTerminalTicketStore()
	ticket, err := store.issue(podTerminalTicket{cluster: "c1", namespace: "ns", pod: "p", container: "c", username: "alice"})
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if _, ok := store.consume(ticket); !ok {
		t.Fatal("first consume must succeed")
	}
	if _, ok := store.consume(ticket); ok {
		t.Fatal("ticket must be one-time")
	}
}
