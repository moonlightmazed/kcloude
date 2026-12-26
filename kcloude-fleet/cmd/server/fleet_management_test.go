package main

import (
	"errors"
	"strings"
	"testing"
)

func TestFleetChartSpecsPinRancherV211Version(t *testing.T) {
	specs := fleetChartSpecs()
	if len(specs) != 2 {
		t.Fatalf("fleetChartSpecs len = %d, want 2", len(specs))
	}
	wantNames := []string{"fleet-crd", "fleet"}
	for i, spec := range specs {
		if spec.Name != wantNames[i] {
			t.Errorf("spec[%d].Name = %q, want %q", i, spec.Name, wantNames[i])
		}
		if spec.Version != "106.0.0+up0.12.0" {
			t.Errorf("spec[%d].Version = %q", i, spec.Version)
		}
		if spec.URL == "" {
			t.Errorf("spec[%d].URL is empty", i)
		}
	}
}

func TestPrepareFleetSettingDefaultsAndRejectsMissingCluster(t *testing.T) {
	body := map[string]any{"managementCluster": " orbstack-p4 "}
	if err := prepareFleetSetting(body); err != nil {
		t.Fatalf("prepareFleetSetting: %v", err)
	}
	if body["name"] != "default" {
		t.Fatalf("name = %#v, want default", body["name"])
	}
	if body["defaultWorkspace"] != "fleet-default" {
		t.Fatalf("defaultWorkspace = %#v", body["defaultWorkspace"])
	}
	if body["fleetVersion"] != "106.0.0+up0.12.0" {
		t.Fatalf("fleetVersion = %#v", body["fleetVersion"])
	}
	if body["managementCluster"] != "orbstack-p4" {
		t.Fatalf("managementCluster = %#v", body["managementCluster"])
	}

	if err := prepareFleetSetting(map[string]any{"name": "default"}); err == nil {
		t.Fatal("missing managementCluster should fail")
	}
	if err := prepareFleetSetting(map[string]any{
		"managementCluster": "orbstack-p4",
		"defaultWorkspace":  "fleet-local",
	}); err == nil {
		t.Fatal("fleet-local must not be used as the default workspace")
	}
}

func TestFleetChartValuesUseBootstrapLocalCluster(t *testing.T) {
	values := fleetChartValues()
	bootstrap, ok := values["bootstrap"].(map[string]any)
	if !ok {
		t.Fatalf("bootstrap values = %#v", values["bootstrap"])
	}
	if enabled, _ := bootstrap["enabled"].(bool); !enabled {
		t.Fatalf("bootstrap.enabled = %#v", bootstrap["enabled"])
	}
	if bootstrap["namespace"] != "fleet-local" {
		t.Fatalf("bootstrap.namespace = %#v", bootstrap["namespace"])
	}
	if bootstrap["agentNamespace"] != "cattle-fleet-local-system" {
		t.Fatalf("bootstrap.agentNamespace = %#v", bootstrap["agentNamespace"])
	}
}

func TestFleetChartSpecsUseConfiguredMirrorBaseURL(t *testing.T) {
	t.Setenv("FLEET_CHART_BASE_URL", "http://mirror.example.com/charts/")
	specs := fleetChartSpecs()
	for _, spec := range specs {
		if !strings.HasPrefix(spec.URL, "http://mirror.example.com/charts/") {
			t.Errorf("mirror URL for %s = %q", spec.Name, spec.URL)
		}
	}
}

func TestFleetReleaseNotFoundMeansNotInstalled(t *testing.T) {
	if !isFleetReleaseNotFound(errors.New("release: not found")) {
		t.Fatal("Helm release: not found must be treated as not installed")
	}
	if isFleetReleaseNotFound(errors.New("cluster unreachable")) {
		t.Fatal("unrelated Helm errors must not be treated as not installed")
	}
}

func TestRemoveFleetCRDCleanupFinalizer(t *testing.T) {
	got := removeFleetCRDCleanupFinalizer([]string{"customresourcecleanup.apiextensions.k8s.io", "other.example/finalizer"})
	if len(got) != 1 || got[0] != "other.example/finalizer" {
		t.Fatalf("remaining finalizers = %#v", got)
	}
}
