package auth

import (
	"testing"
	"time"
)

func TestSignAndParseTokenVersion(t *testing.T) {
	token, err := Sign("secret", Claims{
		Username:     "alice",
		Roles:        []string{"developer"},
		TokenVersion: 3,
	}, time.Hour)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	claims, err := Parse("secret", token)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if claims.Username != "alice" || claims.TokenVersion != 3 {
		t.Fatalf("unexpected claims: %+v", claims)
	}
	if _, err := Parse("wrong-secret", token); err == nil {
		t.Fatal("expected parse failure with wrong secret")
	}
}
