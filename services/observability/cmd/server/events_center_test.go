package main

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sfake "k8s.io/client-go/kubernetes/fake"

	kubeclient "kcloude/kcloude-common/k8s"
)

func TestEventRowFromKubePreservesRealFieldsAndTimes(t *testing.T) {
	first := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	last := first.Add(2 * time.Minute)
	event := corev1.Event{
		ObjectMeta: metav1.ObjectMeta{Name: "api-0.123", Namespace: "team-a"},
		InvolvedObject: corev1.ObjectReference{
			Kind: "Pod", Name: "api-0", Namespace: "team-a", UID: "uid-1",
			APIVersion: "v1", ResourceVersion: "42", FieldPath: "spec.containers{app}",
		},
		Type:           "Warning",
		Reason:         "BackOff",
		Message:        "Back-off restarting failed container",
		Count:          3,
		FirstTimestamp: metav1.NewTime(first),
		LastTimestamp:  metav1.NewTime(last),
		Source:         corev1.EventSource{Component: "kubelet", Host: "orbstack"},
	}
	row := eventRowFromKube(event, "local")
	wantLast := last.Local().Format("2006-01-02 15:04:05")
	wantFirst := first.Local().Format("2006-01-02 15:04:05")
	for key, want := range map[string]any{
		"id": "team-a/api-0.123", "type": "Warning", "reason": "BackOff",
		"message": "Back-off restarting failed container", "cluster": "local",
		"namespace": "team-a", "resourceKind": "Pod", "resourceName": "api-0",
		"resourceUid": "uid-1", "count": int32(3), "firstTime": wantFirst,
		"lastTime": wantLast, "source": "kubelet",
	} {
		if got := row[key]; got != want {
			t.Fatalf("row[%s] = %#v, want %#v", key, got, want)
		}
	}
	object, ok := row["object"].(map[string]any)
	if !ok || object["kind"] != "Pod" || object["name"] != "api-0" || object["fieldPath"] != "spec.containers{app}" {
		t.Fatalf("involved object = %#v", row["object"])
	}
	if alerts, ok := row["relatedAlerts"].([]map[string]any); !ok || len(alerts) != 0 {
		t.Fatalf("relatedAlerts = %#v", row["relatedAlerts"])
	}
	logs, ok := row["relatedLogs"].(map[string]any)
	if !ok || logs["count"] != 0 {
		t.Fatalf("relatedLogs = %#v", row["relatedLogs"])
	}
}

func TestListKubernetesEventsFiltersAndSortsByLastTime(t *testing.T) {
	t0 := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	makeEvent := func(namespace, name, kind, object, reason, eventType, message string, at time.Time) *corev1.Event {
		return &corev1.Event{
			ObjectMeta:     metav1.ObjectMeta{Name: name, Namespace: namespace},
			InvolvedObject: corev1.ObjectReference{Kind: kind, Name: object, Namespace: namespace},
			Type:           eventType, Reason: reason, Message: message,
			LastTimestamp:  metav1.NewTime(at),
			FirstTimestamp: metav1.NewTime(at),
			Count:          1,
			Source:         corev1.EventSource{Component: "kubelet"},
		}
	}
	kube := k8sfake.NewSimpleClientset(
		makeEvent("default", "old", "Pod", "api-0", "BackOff", "Warning", "first backoff", t0),
		makeEvent("team-a", "new", "Pod", "web-0", "Pulled", "Normal", "image pulled", t0.Add(2*time.Minute)),
		makeEvent("team-b", "last", "Pod", "api-0", "Failed", "Warning", "last failure", t0.Add(3*time.Minute)),
	)
	clients := &kubeclient.Clients{Kube: kube}
	ctx := context.Background()
	rows, total, err := listKubernetesEvents(ctx, nil, clients, "local", map[string]string{}, nil, false, 1, 2)
	if err != nil {
		t.Fatalf("unfiltered list: %v", err)
	}
	if total != 3 || len(rows) != 2 || rows[0]["namespace"] != "team-b" || rows[1]["namespace"] != "team-a" {
		t.Fatalf("sorted page total=%d rows=%#v", total, rows)
	}
	rows, total, err = listKubernetesEvents(ctx, nil, clients, "local", map[string]string{
		"resourceKind": "Pod", "resourceName": "api-0", "type": "Warning",
		"keyword": "backoff", "start": t0.Add(-time.Minute).Local().Format("2006-01-02 15:04:05"),
		"end": t0.Add(time.Minute).Local().Format("2006-01-02 15:04:05"),
	}, nil, false, 1, 20)
	if err != nil || total != 1 || len(rows) != 1 || rows[0]["namespace"] != "default" {
		t.Fatalf("filtered list total=%d rows=%#v err=%v", total, rows, err)
	}
	rows, total, err = listKubernetesEvents(ctx, nil, clients, "local", map[string]string{}, map[string]bool{"team-a": true}, true, 1, 20)
	if err != nil || total != 1 || len(rows) != 1 || rows[0]["namespace"] != "team-a" {
		t.Fatalf("restricted list total=%d rows=%#v err=%v", total, rows, err)
	}
	if _, _, err := listKubernetesEvents(ctx, nil, clients, "local", map[string]string{"namespace": "team-b"}, map[string]bool{"team-a": true}, true, 1, 20); err != errEventNamespaceOutOfScope {
		t.Fatalf("out-of-scope namespace error = %v", err)
	}
}

func TestAttachEventAssociationsLinksAlertsAndLogsWithinWindow(t *testing.T) {
	now := time.Date(2026, 1, 2, 5, 0, 0, 0, time.UTC)
	eventA := eventRowFromKube(corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "a", Namespace: "team-a"},
		InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "api-0", Namespace: "team-a"},
		Type:           "Warning", Reason: "Unhealthy", Message: "probe failed",
		LastTimestamp: metav1.NewTime(now),
	}, "local")
	eventB := eventRowFromKube(corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "b", Namespace: "team-b"},
		InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "api-0", Namespace: "team-b"},
		Type:           "Warning", Reason: "Unhealthy", Message: "probe failed",
		LastTimestamp: metav1.NewTime(now),
	}, "local")
	store := &memoryEventAssociationStore{
		alerts: []map[string]any{
			{"id": "a1", "cluster": "local", "namespace": "team-a", "pod": "api-0", "target": "api-0", "rule": "PodUnhealthy", "status": "Firing", "time": now.Add(-time.Minute).Local().Format("2006-01-02 15:04:05")},
			{"id": "a2", "cluster": "local", "namespace": "team-a", "pod": "other-0", "target": "other-0", "rule": "Other", "status": "Firing", "time": now.Local().Format("2006-01-02 15:04:05")},
			{"id": "a3", "cluster": "local", "namespace": "team-b", "pod": "api-0", "target": "api-0", "rule": "PodUnhealthy", "status": "Firing", "time": now.Local().Format("2006-01-02 15:04:05")},
			{"id": "a4", "cluster": "local", "namespace": "team-a", "pod": "api-0", "target": "api-0", "rule": "Old", "status": "Firing", "time": now.Add(-time.Hour).Local().Format("2006-01-02 15:04:05")},
		},
		logs: []map[string]any{
			{"id": "l1", "cluster": "local", "namespace": "team-a", "pod": "api-0", "msg": "panic in api-0", "time": now.Add(-time.Minute).Local().Format("2006-01-02 15:04:05")},
			{"id": "l2", "cluster": "local", "namespace": "team-a", "pod": "other-0", "msg": "other", "time": now.Local().Format("2006-01-02 15:04:05")},
			{"id": "l3", "cluster": "local", "namespace": "team-b", "pod": "api-0", "msg": "same name other namespace", "time": now.Local().Format("2006-01-02 15:04:05")},
			{"id": "l4", "cluster": "local", "namespace": "team-a", "pod": "api-0", "msg": "old", "time": now.Add(-time.Hour).Local().Format("2006-01-02 15:04:05")},
		},
	}
	rows := []map[string]any{eventA, eventB}
	if err := attachEventAssociationsWithStore(context.Background(), store, "local", rows); err != nil {
		t.Fatalf("attach: %v", err)
	}
	alertsA := rows[0]["relatedAlerts"].([]map[string]any)
	if len(alertsA) != 1 || alertsA[0]["id"] != "a1" {
		t.Fatalf("team-a alerts = %#v", alertsA)
	}
	logsA := rows[0]["relatedLogs"].(map[string]any)
	if logsA["count"] != 1 {
		t.Fatalf("team-a logs = %#v", logsA)
	}
	samplesA := logsA["samples"].([]map[string]any)
	if len(samplesA) != 1 || samplesA[0]["id"] != "l1" {
		t.Fatalf("team-a log samples = %#v", samplesA)
	}
	alertsB := rows[1]["relatedAlerts"].([]map[string]any)
	if len(alertsB) != 1 || alertsB[0]["id"] != "a3" {
		t.Fatalf("team-b alerts = %#v", alertsB)
	}
	logsB := rows[1]["relatedLogs"].(map[string]any)
	if logsB["count"] != 1 {
		t.Fatalf("team-b logs = %#v", logsB)
	}
}

func TestEventsCenterRejectsOutOfScopeNamespace(t *testing.T) {
	if _, _, err := eventNamespacePlan("team-b", map[string]bool{"team-a": true}, true); err != errEventNamespaceOutOfScope {
		t.Fatalf("out-of-scope error = %v", err)
	}
	namespaces, all, err := eventNamespacePlan("", map[string]bool{"team-a": true, "team-b": true}, true)
	if err != nil || all || len(namespaces) != 2 || namespaces[0] != "team-a" {
		t.Fatalf("restricted namespace plan = %#v all=%v err=%v", namespaces, all, err)
	}
	namespaces, all, err = eventNamespacePlan("", nil, false)
	if err != nil || !all || len(namespaces) != 0 {
		t.Fatalf("admin namespace plan = %#v all=%v err=%v", namespaces, all, err)
	}
}

type memoryEventAssociationStore struct {
	alerts []map[string]any
	logs   []map[string]any
}

func (s *memoryEventAssociationStore) ListRecentAlerts(_ context.Context, cluster, start, end string) ([]map[string]any, error) {
	out := make([]map[string]any, 0)
	for _, item := range s.alerts {
		if textOr(item["cluster"], "") != cluster {
			continue
		}
		at := textOr(item["time"], "")
		if at < start || at > end {
			continue
		}
		out = append(out, item)
	}
	return out, nil
}

func (s *memoryEventAssociationStore) ListRecentLogs(_ context.Context, cluster, start, end string) ([]map[string]any, error) {
	out := make([]map[string]any, 0)
	for _, item := range s.logs {
		if textOr(item["cluster"], "") != cluster {
			continue
		}
		at := textOr(item["time"], "")
		if at < start || at > end {
			continue
		}
		out = append(out, item)
	}
	return out, nil
}
