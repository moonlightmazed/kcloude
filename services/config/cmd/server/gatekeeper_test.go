package main

import (
	"encoding/json"
	"net/http"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestGatekeeperTemplateSummaryAndConstraintRow(t *testing.T) {
	template := map[string]any{
		"spec": map[string]any{
			"target":  map[string]any{"kind": "K8sRequiredLabels", "group": "constraints.gatekeeper.sh"},
			"targets": []any{map[string]any{"target": "admission.k8s.gatekeeper.sh", "rego": "package x"}},
		},
		"status": map[string]any{"created": true},
	}
	summary := gatekeeperTemplateSummary(template, "orbstack")
	if summary["targetKind"] != "K8sRequiredLabels" || summary["targetGroup"] != "constraints.gatekeeper.sh" || summary["hasRego"] != true || summary["createdTemplates"] != true {
		t.Fatalf("template summary mismatch: %#v", summary)
	}
	v1beta1 := map[string]any{
		"spec": map[string]any{
			"crd":     map[string]any{"spec": map[string]any{"names": map[string]any{"kind": "K8sAllowedRepos"}}},
			"targets": []any{map[string]any{"target": "admission.k8s.gatekeeper.sh", "rego": "package k8sallowedrepos"}},
		},
		"status": map[string]any{"created": true},
	}
	v1Summary := gatekeeperTemplateSummary(v1beta1, "docker-desktop")
	if v1Summary["targetKind"] != "K8sAllowedRepos" || v1Summary["targetGroup"] != "constraints.gatekeeper.sh" || v1Summary["hasRego"] != true {
		t.Fatalf("v1beta1 template summary mismatch: %#v", v1Summary)
	}
	object := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "constraints.gatekeeper.sh/v1beta1", "kind": "P10RequiredLabels",
		"metadata": map[string]any{"name": "require-owner"},
		"spec":     map[string]any{"enforcementAction": "dryrun"},
		"status":   map[string]any{"violations": []any{map[string]any{"msg": "missing"}}},
	}}
	row := gatekeeperConstraintRow(object, "orbstack")
	if row["kind"] != "P10RequiredLabels" || row["name"] != "require-owner" || row["enforcementAction"] != "dryrun" || row["violations"] != 1 {
		t.Fatalf("constraint row mismatch: %#v", row)
	}
	if row["_id"] != "P10RequiredLabels/require-owner" {
		t.Fatalf("constraint row id mismatch: %v", row["_id"])
	}
}

func TestGatekeeperUnstructuredFromBody(t *testing.T) {
	body := map[string]any{
		"name": "require-owner", "kind": "P10RequiredLabels",
		"match":      map[string]any{"kinds": []any{map[string]any{"apiVersion": "v1", "kinds": []any{"Pod"}}}},
		"parameters": map[string]any{"labels": []any{"owner"}},
	}
	object, err := gatekeeperUnstructuredFromBody(body, "P10RequiredLabels", "require-owner", "")
	if err != nil {
		t.Fatalf("decode body failed: %v", err)
	}
	if object.GetAPIVersion() != "constraints.gatekeeper.sh/v1beta1" || object.GetKind() != "P10RequiredLabels" || object.GetName() != "require-owner" {
		t.Fatalf("object metadata mismatch: %#v", object.Object)
	}
	spec, _ := object.Object["spec"].(map[string]any)
	if spec["parameters"] == nil || spec["match"] == nil {
		t.Fatalf("spec mismatch: %#v", spec)
	}
	normalized := normalizeGatekeeperJSON(map[string]any{"n": json.Number("3"), "f": json.Number("1.5")}).(map[string]any)
	if normalized["n"] != int64(3) || normalized["f"] != 1.5 {
		t.Fatalf("json normalization mismatch: %#v", normalized)
	}
	if liveKubeErrorStatus(assertKubeNotFound(t)) != http.StatusNotFound {
		t.Fatal("kube error status must map NotFound to 404")
	}
}

func assertKubeNotFound(t *testing.T) error {
	t.Helper()
	return apierrors.NewNotFound(schema.GroupResource{Group: "constraints.gatekeeper.sh", Resource: "p10requiredlabels"}, "require-owner")
}
