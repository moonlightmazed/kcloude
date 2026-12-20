package main

import "testing"

func TestPasswordPolicyValidation(t *testing.T) {
	strong := passwordPolicyRule{name: "强", minLength: 8, needAlpha: true, needDigit: true}
	if err := validatePasswordAgainstPolicy("abcdefgh", strong); err == nil {
		t.Fatal("expected failure without digit")
	}
	if err := validatePasswordAgainstPolicy("12345678", strong); err == nil {
		t.Fatal("expected failure without letter")
	}
	if err := validatePasswordAgainstPolicy("abcd123", strong); err == nil {
		t.Fatal("expected failure when shorter than 8")
	}
	if err := validatePasswordAgainstPolicy("abcd1234", strong); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	basic := passwordPolicyRule{name: "基础", minLength: 6}
	if err := validatePasswordAgainstPolicy("123456", basic); err != nil {
		t.Fatalf("basic policy should accept 6 digits: %v", err)
	}
}
