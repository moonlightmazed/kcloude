package main

import "testing"

func TestSyncProvenancePreservesSnapshotSource(t *testing.T) {
	if got := syncProvenanceKey("storage_snapshots"); got != "origin" {
		t.Fatalf("snapshot provenance key = %q, want origin", got)
	}
	if got := syncProvenanceKey("storage_volumes"); got != "source" {
		t.Fatalf("regular provenance key = %q, want source", got)
	}
	if !syncRowOwnedByK8s(map[string]any{"source": "k8s"}) {
		t.Fatal("legacy source=k8s marker should remain recognized")
	}
	if !syncRowOwnedByK8s(map[string]any{"origin": "k8s"}) {
		t.Fatal("new origin=k8s marker should be recognized")
	}
	if syncRowOwnedByK8s(map[string]any{"source": "pvc-a"}) {
		t.Fatal("PVC source must not make a row K8s-owned")
	}
}
