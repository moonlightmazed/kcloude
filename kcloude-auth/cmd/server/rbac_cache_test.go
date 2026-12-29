package main

import (
	"testing"
	"time"
)

func TestParseRBACCacheTTL(t *testing.T) {
	if got := parseRBACCacheTTL("30"); got != 30*time.Second {
		t.Fatalf("30 => %s", got)
	}
	if got := parseRBACCacheTTL("0"); got != 0 {
		t.Fatalf("0 => %s", got)
	}
	if got := parseRBACCacheTTL("-1"); got != 0 {
		t.Fatalf("-1 => %s", got)
	}
	if got := parseRBACCacheTTL("bad"); got != 0 {
		t.Fatalf("bad => %s", got)
	}
}
