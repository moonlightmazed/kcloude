package main

import (
	"testing"
)

func TestParseManifestsFile(t *testing.T) {
	yaml := `apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  namespace: default
spec:
  replicas: 1
---
apiVersion: v1
kind: List
items:
- apiVersion: v1
  kind: Service
  metadata:
    name: web
  spec:
    ports:
    - port: 80
`
	items, err := parseManifestsFile([]byte(yaml))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 manifests, got %d", len(items))
	}
	if items[0].GetKind() != "Deployment" || items[1].GetKind() != "Service" {
		t.Fatalf("unexpected kinds: %s %s", items[0].GetKind(), items[1].GetKind())
	}
}

func TestAllowedGitRepo(t *testing.T) {
	t.Setenv("GITOPS_ALLOW_LOCAL", "")
	if allowedGitRepo("file:///tmp/repo") || allowedGitRepo("/tmp/repo") {
		t.Fatal("local repo should be rejected by default")
	}
	if !allowedGitRepo("https://github.com/example/repo.git") {
		t.Fatal("https repo should be allowed")
	}
	if allowedGitRepo("-u evil") {
		t.Fatal("option-like repo should be rejected")
	}
	t.Setenv("GITOPS_ALLOW_LOCAL", "1")
	if !allowedGitRepo("/tmp/repo") {
		t.Fatal("local repo should be allowed with override")
	}
}
