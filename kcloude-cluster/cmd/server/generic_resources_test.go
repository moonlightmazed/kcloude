package main

import (
	"testing"

	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestParseGenericManifestsRequiresIdentity(t *testing.T) {
	docs, err := parseGenericManifests(`
apiVersion: v1
kind: ConfigMap
metadata:
  name: demo
  namespace: team-a
data:
  a: b
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  namespace: team-a
`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(docs) != 2 || docs[0].Kind != "ConfigMap" || docs[1].Group != "apps" || docs[1].ResourceHint != "deployment" {
		t.Fatalf("docs = %#v", docs)
	}
	if _, err := parseGenericManifests("apiVersion: v1\nmetadata:\n  name: x\n"); err == nil {
		t.Fatal("manifest without kind must be rejected")
	}
}

func TestGenericManifestAllowedProtectsSystemNamespaceAndAdminKinds(t *testing.T) {
	if err := genericManifestAllowed("ConfigMap", "team-a", false); err != nil {
		t.Fatalf("ordinary namespaced object should be allowed: %v", err)
	}
	if err := genericManifestAllowed("ConfigMap", "kube-system", false); err == nil {
		t.Fatal("non-admin system namespace write must be rejected")
	}
	if err := genericManifestAllowed("CustomResourceDefinition", "", false); err == nil {
		t.Fatal("non-admin CRD write must be rejected")
	}
	if err := genericManifestAllowed("CustomResourceDefinition", "", true); err != nil {
		t.Fatalf("admin CRD write should be allowed: %v", err)
	}
}

func TestDiffGenericObjectsReportsNestedChanges(t *testing.T) {
	before := map[string]any{"spec": map[string]any{"replicas": float64(1), "image": "nginx:1"}}
	after := map[string]any{"spec": map[string]any{"replicas": float64(2), "image": "nginx:1"}}
	changes := diffGenericObjects(before, after, "")
	if len(changes) != 1 || changes[0]["path"] != "spec.replicas" || changes[0]["before"] != float64(1) || changes[0]["after"] != float64(2) {
		t.Fatalf("changes = %#v", changes)
	}
}

func TestGenericProjectPolicyGuardProtectsControllerOwnedPolicies(t *testing.T) {
	quotaMeta := genericResourceMeta{GVR: schema.GroupVersionResource{Version: "v1", Resource: "resourcequotas"}, Kind: "ResourceQuota", Namespaced: true}
	managed := map[string]any{
		"metadata": map[string]any{
			"name":   "team-quota",
			"labels": map[string]any{"kcloude.io/project-id": "7"},
		},
	}
	if err := genericProjectPolicyWriteAllowed(quotaMeta, managed); err == nil {
		t.Fatal("通用资源 API 必须拒绝修改由 Project 配额控制器管理的 ResourceQuota")
	}
	limitMeta := genericResourceMeta{GVR: schema.GroupVersionResource{Version: "v1", Resource: "limitranges"}, Kind: "LimitRange", Namespaced: true}
	managedLimit := map[string]any{
		"metadata": map[string]any{
			"name": "kcloude-container-default-7",
		},
	}
	if err := genericProjectPolicyWriteAllowed(limitMeta, managedLimit); err == nil {
		t.Fatal("通用资源 API 必须拒绝修改保留名称的托管 LimitRange")
	}
	custom := map[string]any{"metadata": map[string]any{"name": "team-limits"}}
	if err := genericProjectPolicyWriteAllowed(limitMeta, custom); err != nil {
		t.Fatalf("用户自定义 LimitRange 应允许写入: %v", err)
	}
	cmMeta := genericResourceMeta{GVR: schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}, Kind: "ConfigMap", Namespaced: true}
	if err := genericProjectPolicyWriteAllowed(cmMeta, managed); err != nil {
		t.Fatalf("非策略资源不应被此规则拦截: %v", err)
	}
}

func TestGenericProtectedNamespacesCannotBeDeleted(t *testing.T) {
	for _, name := range []string{"local", "fleet-local", "LOCAL"} {
		if !genericProtectedNamespaceName(name) {
			t.Errorf("%s 应受删除保护", name)
		}
	}
	for _, name := range []string{"default", "kube-system", "team-a"} {
		if genericProtectedNamespaceName(name) {
			t.Errorf("%s 不应被命名空间删除保护拦截", name)
		}
	}
}
