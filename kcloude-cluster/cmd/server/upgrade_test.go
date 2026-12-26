package main

import (
	"strings"
	"testing"
)

func TestKubernetesUpgradeOnlySupportsK3sAndRKE2(t *testing.T) {
	for _, version := range []string{"v1.36.5+k3s1", "v1.36.5+rke2r1"} {
		distro, err := validateKubernetesUpgrade(version, "v1.37.0")
		if err != nil {
			t.Errorf("%s should support controlled upgrade: %v", version, err)
		}
		if distro != "k3s" && distro != "rke2" {
			t.Errorf("distribution = %q", distro)
		}
	}
	_, err := validateKubernetesUpgrade("v1.36.5+orb1", "v1.37.0")
	if err == nil || !strings.Contains(err.Error(), "OrbStack") || !strings.Contains(err.Error(), "不支持") {
		t.Fatalf("OrbStack error = %v, want explicit unsupported boundary", err)
	}
	if _, err := validateKubernetesUpgrade("v1.36.5+k3s1", "v1.36.5"); err == nil {
		t.Fatal("same Kubernetes version must not start an upgrade")
	}
	if _, err := validateKubernetesUpgrade("v1.36.5+k3s1", "v1.35.0"); err == nil {
		t.Fatal("downgrade must be rejected")
	}
}

func TestBuildRKE2UpgradePlansMatchesRancherShape(t *testing.T) {
	plans, err := buildKubernetesUpgradePlans("rke2", "v1.37.0+rke2r1", 1, 1, true, true)
	if err != nil {
		t.Fatalf("build plans: %v", err)
	}
	if len(plans) != 2 {
		t.Fatalf("plans = %d, want 2", len(plans))
	}
	master := plans[0]
	worker := plans[1]
	if master["apiVersion"] != "upgrade.cattle.io/v1" || master["kind"] != "Plan" {
		t.Fatalf("master api/kind = %v/%v", master["apiVersion"], master["kind"])
	}
	metadata := master["metadata"].(map[string]any)
	if metadata["name"] != "rke2-master-plan" || metadata["namespace"] != "cattle-system" {
		t.Fatalf("master metadata = %#v", metadata)
	}
	spec := master["spec"].(map[string]any)
	if spec["serviceAccountName"] != "system-upgrade-controller" || spec["version"] != "v1.37.0+rke2r1" {
		t.Fatalf("master spec = %#v", spec)
	}
	upgrade := spec["upgrade"].(map[string]any)
	if upgrade["image"] != "rancher/rke2-upgrade" {
		t.Fatalf("master image = %#v", upgrade)
	}
	workerSpec := worker["spec"].(map[string]any)
	prepare := workerSpec["prepare"].(map[string]any)
	if prepare["image"] != "rancher/rke2-upgrade:v1.37.0-rke2r1" {
		t.Fatalf("worker prepare image = %#v", prepare)
	}
	args := prepare["args"].([]string)
	if len(args) != 2 || args[0] != "prepare" || args[1] != "rke2-master-plan" {
		t.Fatalf("worker prepare args = %#v", args)
	}
	selector := spec["nodeSelector"].(map[string]any)
	exprs := selector["matchExpressions"].([]any)
	if len(exprs) != 2 {
		t.Fatalf("selector expressions = %#v", exprs)
	}
}
