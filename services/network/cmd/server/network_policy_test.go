package main

import (
	"testing"

	networkingv1 "k8s.io/api/networking/v1"
)

func TestPolicyExplicitDenyRequiresConfirmation(t *testing.T) {
	ingress := []networkingv1.NetworkPolicyIngressRule{}
	egress := []networkingv1.NetworkPolicyEgressRule{}
	if err := validatePolicyExplicitDeny([]networkingv1.PolicyType{networkingv1.PolicyTypeIngress}, ingress, egress, false); err == nil {
		t.Fatal("Ingress 方向为空且未确认时必须拒绝")
	}
	if err := validatePolicyExplicitDeny([]networkingv1.PolicyType{networkingv1.PolicyTypeEgress}, ingress, egress, false); err == nil {
		t.Fatal("Egress 方向为空且未确认时必须拒绝")
	}
	if err := validatePolicyExplicitDeny([]networkingv1.PolicyType{networkingv1.PolicyTypeIngress}, ingress, egress, true); err != nil {
		t.Fatalf("明确确认后应允许默认拒绝: %v", err)
	}
	withIngress := []networkingv1.NetworkPolicyIngressRule{{}}
	if err := validatePolicyExplicitDeny([]networkingv1.PolicyType{networkingv1.PolicyTypeIngress}, withIngress, egress, false); err != nil {
		t.Fatalf("已有放行规则时不应要求确认: %v", err)
	}
}
