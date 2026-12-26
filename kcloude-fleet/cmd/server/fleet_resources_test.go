package main

import (
	"context"
	"errors"
	"net/http"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8sfake "k8s.io/client-go/kubernetes/fake"

	kubeclient "kcloude/kcloude-common/k8s"
)

func TestValidateGitRepoRequestRequiresTargetAndSafePolling(t *testing.T) {
	valid := map[string]any{
		"workspace":       "team-a",
		"repo":            "https://git.example.com/team/apps.git",
		"paths":           []any{"apps"},
		"pollingInterval": "30s",
		"targets": []any{
			map[string]any{"clusterSelector": map[string]any{"matchLabels": map[string]any{"env": "prod"}}},
		},
	}
	if err := validateGitRepoRequest(valid); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
	invalid := []map[string]any{
		{"repo": "https://git.example.com/team/apps.git", "targets": []any{map[string]any{"clusterName": "local"}}},
		{"workspace": "team-a", "repo": "file:///tmp/repo", "targets": []any{map[string]any{"clusterName": "local"}}},
		{"workspace": "team-a", "repo": "https://git.example.com/team/apps.git"},
		{"workspace": "team-a", "repo": "https://git.example.com/team/apps.git", "paths": []any{"../secret"}, "targets": []any{map[string]any{"clusterName": "local"}}},
		{"workspace": "team-a", "repo": "https://git.example.com/team/apps.git", "paths": []any{"/etc"}, "targets": []any{map[string]any{"clusterName": "local"}}},
		{"workspace": "team-a", "repo": "https://git.example.com/team/apps.git", "pollingInterval": "soon", "targets": []any{map[string]any{"clusterName": "local"}}},
		{"workspace": "team-a", "repo": "https://git.example.com/team/apps.git", "targets": []any{map[string]any{}}},
	}
	for _, body := range invalid {
		if err := validateGitRepoRequest(body); err == nil {
			t.Errorf("validateGitRepoRequest(%#v) should fail", body)
		}
	}
}

func TestFleetResourceViewUsesRealGitRepoStatus(t *testing.T) {
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "fleet.cattle.io/v1alpha1",
		"kind":       "GitRepo",
		"metadata": map[string]any{
			"name":      "apps",
			"namespace": "fleet-default",
			"uid":       "gitrepo-uid",
		},
		"spec": map[string]any{
			"repo":    "https://git.example.com/apps.git",
			"targets": []any{map[string]any{"clusterName": "local"}},
		},
		"status": map[string]any{
			"commit":               "abc123",
			"readyClusters":        int64(1),
			"desiredReadyClusters": int64(2),
			"display": map[string]any{
				"state":                  "WaitForApplied",
				"message":                "waiting for cluster",
				"readyBundleDeployments": "1/2",
				"error":                  true,
			},
			"conditions": []any{
				map[string]any{"type": "Ready", "status": "False", "reason": "Pending", "message": "waiting"},
			},
		},
	}}
	view := fleetResourceView("GitRepo", obj)
	if view["commit"] != "abc123" || view["readyClusters"] != int64(1) || view["desiredReadyClusters"] != int64(2) {
		t.Fatalf("GitRepo status view = %#v", view)
	}
	if view["state"] != "WaitForApplied" || view["message"] != "waiting for cluster" {
		t.Fatalf("GitRepo display view = %#v", view)
	}
	conditions, ok := view["conditions"].([]map[string]any)
	if !ok || len(conditions) != 1 || conditions[0]["type"] != "Ready" {
		t.Fatalf("conditions = %#v", view["conditions"])
	}
}

func TestFleetForceSyncIncrementsGeneration(t *testing.T) {
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "fleet.cattle.io/v1alpha1",
		"kind":       "GitRepo",
		"metadata": map[string]any{
			"name":      "apps",
			"namespace": "fleet-default",
		},
		"spec": map[string]any{"repo": "https://git.example.com/apps.git", "forceSyncGeneration": int64(0)},
	}}
	client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		gvrFleetGitRepos: "GitRepoList",
	}, obj)
	clients := &kubeclient.Clients{Dynamic: client}
	view, err := fleetSyncGitRepo(context.Background(), clients, "fleet-default", "apps")
	if err != nil {
		t.Fatalf("fleetSyncGitRepo: %v", err)
	}
	generation, _, _ := unstructured.NestedInt64(obj.Object, "spec", "forceSyncGeneration")
	if generation != 0 {
		t.Fatalf("fixture mutated: %d", generation)
	}
	updated, err := client.Resource(gvrFleetGitRepos).Namespace("fleet-default").Get(context.Background(), "apps", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	actual, _, _ := unstructured.NestedInt64(updated.Object, "spec", "forceSyncGeneration")
	if actual != 1 {
		t.Fatalf("forceSyncGeneration = %d, want 1", actual)
	}
	spec, _ := view["spec"].(map[string]any)
	if spec["forceSyncGeneration"] != int64(1) {
		t.Fatalf("returned view spec = %#v", spec)
	}
}

func TestFleetBundleDeploymentDriftComesFromModifiedStatus(t *testing.T) {
	drifted := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "fleet.cattle.io/v1alpha1",
		"kind":       "BundleDeployment",
		"metadata": map[string]any{
			"name":      "apps-local",
			"namespace": "cluster-fleet-local-local-abc",
			"labels": map[string]any{
				"fleet.cattle.io/bundle-name":      "apps",
				"fleet.cattle.io/bundle-namespace": "fleet-local",
				"fleet.cattle.io/cluster":          "local",
			},
		},
		"status": map[string]any{
			"ready":       false,
			"nonModified": false,
			"modifiedStatus": []any{
				map[string]any{"kind": "ConfigMap", "name": "apps-config", "namespace": "fleet-demo"},
			},
			"display": map[string]any{"state": "NotReady"},
		},
	}}
	view := fleetResourceView("BundleDeployment", drifted)
	if view["drift"] != true || view["state"] != "OutOfSync" {
		t.Fatalf("drifted view = %#v", view)
	}
	clean := drifted.DeepCopy()
	clean.Object["status"] = map[string]any{
		"ready":          true,
		"nonModified":    true,
		"modifiedStatus": []any{},
		"display":        map[string]any{"state": "Ready"},
	}
	view = fleetResourceView("BundleDeployment", clean)
	if view["drift"] != false || view["state"] != "Ready" {
		t.Fatalf("clean view = %#v", view)
	}
}

func TestFleetListBundleDeploymentsUsesBundleNamespaceLabel(t *testing.T) {
	makeBD := func(name, namespace, workspace string) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "fleet.cattle.io/v1alpha1",
			"kind":       "BundleDeployment",
			"metadata": map[string]any{
				"name":      name,
				"namespace": namespace,
				"labels": map[string]any{
					"fleet.cattle.io/bundle-namespace": workspace,
					"fleet.cattle.io/bundle-name":      "apps",
					"fleet.cattle.io/cluster":          "local",
				},
			},
			"status": map[string]any{"ready": true, "nonModified": true, "display": map[string]any{"state": "Ready"}},
		}}
	}
	client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		gvrFleetBundleDeployments: "BundleDeploymentList",
	}, makeBD("a", "cluster-a", "team-a"), makeBD("b", "cluster-b", "team-b"))
	clients := &kubeclient.Clients{Dynamic: client}
	rows, err := listFleetBundleDeployments(context.Background(), clients, "team-a")
	if err != nil {
		t.Fatalf("listFleetBundleDeployments: %v", err)
	}
	if len(rows) != 1 || rows[0]["name"] != "a" || rows[0]["workspace"] != "team-a" {
		t.Fatalf("workspace bundle deployments = %#v", rows)
	}
}

func TestFleetBundleDeploymentCorrectDriftUsesParentGitRepo(t *testing.T) {
	gitRepo := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "fleet.cattle.io/v1alpha1",
		"kind":       "GitRepo",
		"metadata": map[string]any{
			"name":      "apps",
			"namespace": "fleet-local",
		},
		"spec": map[string]any{"repo": "git://host.docker.internal:19418/apps.git", "correctDrift": map[string]any{"enabled": false}},
	}}
	bd := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "fleet.cattle.io/v1alpha1",
		"kind":       "BundleDeployment",
		"metadata": map[string]any{
			"name":      "apps-apps",
			"namespace": "cluster-fleet-local-local-a",
			"labels": map[string]any{
				"fleet.cattle.io/bundle-name":      "apps-apps",
				"fleet.cattle.io/bundle-namespace": "fleet-local",
				"fleet.cattle.io/repo-name":        "apps",
			},
		},
	}}
	client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		gvrFleetGitRepos:          "GitRepoList",
		gvrFleetBundleDeployments: "BundleDeploymentList",
	}, gitRepo, bd)
	clients := &kubeclient.Clients{Dynamic: client}
	if _, err := fleetCorrectBundleDeploymentDrift(context.Background(), clients, bd.GetNamespace(), bd.GetName(), true); err != nil {
		t.Fatalf("fleetCorrectBundleDeploymentDrift: %v", err)
	}
	updated, err := client.Resource(gvrFleetGitRepos).Namespace("fleet-local").Get(context.Background(), "apps", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	enabled, _, _ := unstructured.NestedBool(updated.Object, "spec", "correctDrift", "enabled")
	if !enabled {
		t.Fatalf("parent GitRepo correctDrift.enabled = %v, want true", enabled)
	}
}

func TestVisibleFleetWorkspacesHidesReservedWorkspaceFromNonAdmin(t *testing.T) {
	rows := []map[string]any{
		{"name": "fleet-default"},
		{"name": "fleet-local", "reserved": true},
		{"name": "team-a"},
	}
	visible := visibleFleetWorkspaces(rows, false)
	if len(visible) != 2 || mapString(visible[0], "name", "") == "fleet-local" || mapString(visible[1], "name", "") == "fleet-local" {
		t.Fatalf("non-admin visible workspaces = %#v", visible)
	}
	if all := visibleFleetWorkspaces(rows, true); len(all) != 3 {
		t.Fatalf("admin should see all workspaces: %#v", all)
	}
}

func TestFleetValidationErrorsReturnBadRequest(t *testing.T) {
	if status := fleetErrorStatus(errors.New("fleet-local 不能手工绑定")); status != http.StatusBadRequest {
		t.Fatalf("validation status = %d, want 400", status)
	}
}

func TestFleetResourceViewDerivesReadyStateFromCondition(t *testing.T) {
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "fleet.cattle.io/v1alpha1",
		"kind":       "GitRepo",
		"metadata":   map[string]any{"name": "apps", "namespace": "fleet-local"},
		"status": map[string]any{
			"conditions": []any{map[string]any{"type": "Ready", "status": "True"}},
		},
	}}
	view := fleetResourceView("GitRepo", obj)
	if view["state"] != "Ready" {
		t.Fatalf("derived state = %#v, want Ready", view["state"])
	}
}

func TestDeleteFleetClusterRemovesRegistrationAndManagedSecret(t *testing.T) {
	cluster := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "fleet.cattle.io/v1alpha1",
		"kind":       "Cluster",
		"metadata": map[string]any{
			"name":      "remote",
			"namespace": "team-a",
			"labels":    map[string]any{fleetManagedLabel: "true"},
		},
		"spec": map[string]any{
			"kubeConfigSecret":          "remote-kubeconfig",
			"kubeConfigSecretNamespace": "team-a",
		},
	}}
	managedSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "remote-kubeconfig",
			Namespace: "team-a",
			Labels:    map[string]string{fleetManagedLabel: "true"},
			Annotations: map[string]string{
				"kcloude.io/fleet-cluster": "remote",
			},
		},
	}
	dynamicClient := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		gvrFleetClusters: "ClusterList",
	}, cluster)
	kubeClient := k8sfake.NewSimpleClientset(managedSecret)
	clients := &kubeclient.Clients{Kube: kubeClient, Dynamic: dynamicClient}

	result, err := deleteFleetCluster(context.Background(), clients, "team-a", "remote")
	if err != nil {
		t.Fatalf("deleteFleetCluster: %v", err)
	}
	if result["deleted"] != true {
		t.Fatalf("delete result = %#v", result)
	}
	if _, err := dynamicClient.Resource(gvrFleetClusters).Namespace("team-a").Get(context.Background(), "remote", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("Fleet Cluster should be deleted, err=%v", err)
	}
	if _, err := kubeClient.CoreV1().Secrets("team-a").Get(context.Background(), "remote-kubeconfig", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("managed kubeconfig Secret should be deleted, err=%v", err)
	}
}

func TestDeleteFleetClusterRejectsReservedWorkspace(t *testing.T) {
	if _, err := deleteFleetCluster(context.Background(), nil, fleetLocalNamespace, "local"); err == nil {
		t.Fatal("fleet-local bootstrap cluster must not be deletable through target removal")
	}
}
