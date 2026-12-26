package k8s

import (
	"errors"
	"net/http"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestDecodeLiveResourceObjectPreservesIntegerNumbers(t *testing.T) {
	object, cluster, namespace, err := decodeLiveResourceObject([]byte(`{
		"cluster":"local",
		"namespace":"apps",
		"name":"web-pdb",
		"spec":{"minAvailable":1,"maxUnavailable":"25%"}
	}`))
	if err != nil {
		t.Fatalf("decodeLiveResourceObject returned error: %v", err)
	}
	if cluster != "local" || namespace != "apps" {
		t.Fatalf("cluster/namespace = %q/%q, want local/apps", cluster, namespace)
	}
	spec, _ := object.Object["spec"].(map[string]any)
	if value, ok := spec["minAvailable"].(int64); !ok || value != 1 {
		t.Fatalf("minAvailable = %#v (%T), want int64(1)", spec["minAvailable"], spec["minAvailable"])
	}
	if spec["maxUnavailable"] != "25%" {
		t.Fatalf("maxUnavailable = %#v, want 25%%", spec["maxUnavailable"])
	}
}

func TestDecodeLiveResourceObjectAcceptsFullObject(t *testing.T) {
	object, cluster, namespace, err := decodeLiveResourceObject([]byte(`{
		"cluster":"local",
		"namespace":"apps",
		"object":{
			"apiVersion":"policy/v1",
			"kind":"PodDisruptionBudget",
			"metadata":{"name":"web-pdb","namespace":"apps","labels":{"app":"web"}},
			"spec":{"minAvailable":2}
		}
	}`))
	if err != nil {
		t.Fatalf("decodeLiveResourceObject returned error: %v", err)
	}
	if cluster != "local" || namespace != "apps" || object.GetName() != "web-pdb" {
		t.Fatalf("decoded identity = cluster=%q namespace=%q name=%q", cluster, namespace, object.GetName())
	}
	spec := object.Object["spec"].(map[string]any)
	if value, ok := spec["minAvailable"].(int64); !ok || value != 2 {
		t.Fatalf("minAvailable = %#v (%T), want int64(2)", spec["minAvailable"], spec["minAvailable"])
	}
}

func TestKubeErrorHTTPStatus(t *testing.T) {
	gvr := schema.GroupResource{Group: "apps", Resource: "deployments"}
	cases := []struct {
		err  error
		want int
	}{
		{apierrors.NewForbidden(gvr, "web", nil), http.StatusForbidden},
		{apierrors.NewNotFound(gvr, "web"), http.StatusNotFound},
		{apierrors.NewConflict(gvr, "web", nil), http.StatusConflict},
		{apierrors.NewBadRequest("bad"), http.StatusBadRequest},
		{apierrors.NewInternalError(errors.New("boom")), http.StatusBadGateway},
	}
	for _, tc := range cases {
		if got := kubeErrorHTTPStatus(tc.err); got != tc.want {
			t.Errorf("kubeErrorHTTPStatus(%v) = %d, want %d", tc.err, got, tc.want)
		}
	}
}
