package main

import (
	"strings"
	"testing"
	"time"

	"helm.sh/helm/v3/pkg/release"
)

func TestClusterToolCatalogAndChartSpecs(t *testing.T) {
	if len(clusterToolCatalog) != 7 {
		t.Fatalf("expected 7 cluster tools, got %d", len(clusterToolCatalog))
	}
	wantIDs := []string{"monitoring", "logging", "alerting-drivers", "istio", "gatekeeper", "neuvector", "longhorn"}
	for index, id := range wantIDs {
		tool, ok := clusterToolByID(id)
		if !ok {
			t.Fatalf("missing tool %s", id)
		}
		if clusterToolCatalog[index].ID != id {
			t.Fatalf("tool order mismatch at %d: %s", index, clusterToolCatalog[index].ID)
		}
		specs := clusterToolChartSpecs(tool, "")
		if len(specs) == 0 {
			t.Fatalf("%s has no chart specs", id)
		}
		main := specs[len(specs)-1]
		if main.Name != tool.ChartName || main.Version != tool.DefaultVersion || main.Namespace != tool.Namespace {
			t.Fatalf("%s main chart mismatch: %+v", id, main)
		}
		if !strings.HasPrefix(main.URL, "https://charts.rancher.io/assets/"+tool.ChartName+"/") {
			t.Fatalf("%s chart URL unexpected: %s", id, main.URL)
		}
		if tool.CRDChartName != "" {
			if specs[0].Name != tool.CRDChartName {
				t.Fatalf("%s CRD chart must be installed first", id)
			}
		}
	}
	monitoring, _ := clusterToolByID("monitoring")
	specs := clusterToolChartSpecs(monitoring, "106.0.0+up66.7.1-rancher.2")
	if len(specs) != 2 || specs[0].Name != "rancher-monitoring-crd" || specs[1].Name != "rancher-monitoring" {
		t.Fatalf("monitoring chart specs mismatch: %+v", specs)
	}
	if _, ok := clusterToolByID("unknown"); ok {
		t.Fatal("unknown tool must not resolve")
	}
}

func TestClusterToolValuesAndOverrides(t *testing.T) {
	monitoring, _ := clusterToolByID("monitoring")
	values, err := clusterToolValues(monitoring, "orbstack", map[string]any{
		"grafana.enabled":                     false,
		"prometheus.prometheusSpec.retention": "5d",
		"alertmanager.config":                 "route:\n  receiver: default\n",
	})
	if err != nil {
		t.Fatalf("monitoring values failed: %v", err)
	}
	grafana := values["grafana"].(map[string]any)
	if grafana["enabled"] != false {
		t.Fatalf("grafana.enabled override not applied: %#v", grafana["enabled"])
	}
	server := grafana["grafana.ini"].(map[string]any)["server"].(map[string]any)
	if server["root_url"] != "%(protocol)s://%(domain)s:/v1/tool-proxy/orbstack/" {
		t.Fatalf("grafana entrance not applied: %v", server["root_url"])
	}
	prometheus := values["prometheus"].(map[string]any)["prometheusSpec"].(map[string]any)
	if prometheus["retention"] != "5d" {
		t.Fatalf("retention override not applied: %v", prometheus["retention"])
	}
	marker := values["kcloude"].(map[string]any)["overrides"].(map[string]any)
	if marker["alertmanager.config"] == nil {
		t.Fatalf("overrides marker missing: %#v", marker)
	}

	logging, _ := clusterToolByID("logging")
	loggingValues, err := clusterToolValues(logging, "orbstack", map[string]any{"disablePvc": false})
	if err != nil || loggingValues["disablePvc"] != false {
		t.Fatalf("logging override failed: %v %#v", err, loggingValues["disablePvc"])
	}

	alerting, _ := clusterToolByID("alerting-drivers")
	alertValues, err := clusterToolValues(alerting, "orbstack", map[string]any{"prom2teams.enabled": false})
	if err != nil {
		t.Fatalf("alerting values failed: %v", err)
	}
	if alertValues["prom2teams"].(map[string]any)["enabled"] != false || alertValues["sachet"].(map[string]any)["enabled"] != true {
		t.Fatalf("alerting override mismatch: %#v", alertValues)
	}

	istio, _ := clusterToolByID("istio")
	if _, err := clusterToolValues(istio, "orbstack", map[string]any{"unknown.key": true}); err == nil {
		t.Fatal("unsupported override key must be rejected")
	}
	if err := sanitizeClusterToolOverrides(istio, map[string]any{"kiali.enabled": ""}); err == nil {
		t.Fatal("empty string override must be rejected")
	}
	if err := sanitizeClusterToolOverrides(istio, map[string]any{"kiali.enabled": nil}); err == nil {
		t.Fatal("nil override must be rejected")
	}
	if !setClusterToolValuePath(map[string]any{}, "a.b.c", 1) {
		t.Fatal("nested value path must be writable")
	}
}

func TestClusterToolOverridesFromReleaseAndValidation(t *testing.T) {
	rel := &release.Release{Config: map[string]any{"kcloude": map[string]any{"overrides": map[string]any{"disablePvc": false}}}}
	overrides := clusterToolOverridesFromRelease(rel)
	if overrides["disablePvc"] != false {
		t.Fatalf("release overrides not read: %#v", overrides)
	}
	if len(clusterToolOverridesFromRelease(nil)) != 0 {
		t.Fatal("nil release must return empty overrides")
	}
	for _, version := range []string{"106.0.0+up1.22.1", "104.0.1+up3.13.0", "1.0.0-rc1"} {
		if !clusterToolVersionValid(version) {
			t.Fatalf("version %s must be valid", version)
		}
	}
	for _, version := range []string{"", "../x", "1.0/../../x", "1.0 y"} {
		if clusterToolVersionValid(version) {
			t.Fatalf("version %s must be invalid", version)
		}
	}
	if clusterToolPathSegment("orbstack") != "orbstack" || clusterToolPathSegment("../x") != "" || clusterToolPathSegment("") != "" {
		t.Fatal("path segment validation mismatch")
	}
}

func TestClusterToolTicketsAndSessions(t *testing.T) {
	id, err := newClusterToolTicket()
	if err != nil || len(id) != 64 {
		t.Fatalf("ticket generation failed: %v %q", err, id)
	}
	session := clusterToolSession{Actor: "alice", Cluster: "orbstack", Tool: "longhorn", ExpiresAt: 4102444800}
	clusterToolTicketsMu.Lock()
	clusterToolTickets[id] = clusterToolTicket{cluster: "orbstack", tool: "longhorn", session: session, expiresAt: time.Now().Add(time.Minute)}
	clusterToolTicketsMu.Unlock()
	if _, ok := consumeClusterToolTicket("orbstack", "neuvector", id); ok {
		t.Fatal("ticket must not be consumed by another tool")
	}
	clusterToolTicketsMu.Lock()
	clusterToolTickets[id] = clusterToolTicket{cluster: "orbstack", tool: "longhorn", session: session, expiresAt: time.Now().Add(time.Minute)}
	clusterToolTicketsMu.Unlock()
	got, ok := consumeClusterToolTicket("orbstack", "longhorn", id)
	if !ok || got.Actor != "alice" {
		t.Fatalf("ticket consume failed: %v %#v", ok, got)
	}
	if _, ok := consumeClusterToolTicket("orbstack", "longhorn", id); ok {
		t.Fatal("ticket must be single-use")
	}
	cookie, err := signClusterToolSession("longhorn", session)
	if err != nil {
		t.Fatalf("session sign failed: %v", err)
	}
	verified, err := verifyClusterToolSession("longhorn", cookie, "orbstack")
	if err != nil || verified.Actor != "alice" {
		t.Fatalf("session verify failed: %v %#v", err, verified)
	}
	if _, err := verifyClusterToolSession("neuvector", cookie, "orbstack"); err == nil {
		t.Fatal("session must bind to tool")
	}
	if _, err := verifyClusterToolSession("longhorn", cookie, "other"); err == nil {
		t.Fatal("session must bind to cluster")
	}
	expired := session
	expired.ExpiresAt = 1
	expiredCookie, _ := signClusterToolSession("longhorn", expired)
	if _, err := verifyClusterToolSession("longhorn", expiredCookie, "orbstack"); err == nil {
		t.Fatal("expired session must be rejected")
	}
}
