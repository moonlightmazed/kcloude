package main

import (
	"testing"
	"time"
)

func TestInformerResourcesCoverP2Domains(t *testing.T) {
	got := map[string]bool{}
	for _, gvr := range informerGVRs() {
		got[gvr.Resource] = true
	}
	for _, resource := range []string{
		"nodes", "pods", "deployments", "statefulsets", "daemonsets", "jobs", "cronjobs",
		"replicasets", "services", "ingresses", "networkpolicies",
		"configmaps", "secrets", "persistentvolumeclaims", "persistentvolumes", "storageclasses",
		"volumesnapshots", "volumesnapshotclasses", "horizontalpodautoscalers",
		"poddisruptionbudgets", "limitranges", "resourcequotas",
		"namespaces", "serviceaccounts", "endpoints",
	} {
		if !got[resource] {
			t.Errorf("missing informer for %s", resource)
		}
	}
}

func TestAgentEventSenderThrottlesRepeatedWatchErrors(t *testing.T) {
	sender := newAgentEventSender(nil)
	now := time.Unix(1000, 0)
	sender.now = func() time.Time { return now }
	sender.Notify("watch-error", "volumesnapshots")
	sender.Notify("watch-error", "volumesnapshots")
	if len(sender.events) != 1 {
		t.Fatalf("queued watch errors = %d, want 1 within one minute", len(sender.events))
	}
	now = now.Add(61 * time.Second)
	sender.Notify("watch-error", "volumesnapshots")
	if len(sender.events) != 2 {
		t.Fatalf("queued watch errors after minute = %d, want 2", len(sender.events))
	}
}

func TestInformerResyncPeriodIsConfigured(t *testing.T) {
	if informerResyncPeriod <= 0 || informerResyncPeriod != 5*time.Minute {
		t.Fatalf("informer resync period = %v, want 5m", informerResyncPeriod)
	}
}
