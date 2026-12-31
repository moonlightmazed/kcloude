package k8s

import "testing"

func TestLiveResourceListNamespacesUsesAllowedNamespaceScopes(t *testing.T) {
	namespaces, all, err := liveResourceListNamespaces("", true, map[string]bool{"team-b": true, "team-a": true}, true)
	if err != nil || all || len(namespaces) != 2 || namespaces[0] != "team-a" || namespaces[1] != "team-b" {
		t.Fatalf("restricted scopes = %#v all=%v err=%v", namespaces, all, err)
	}
	namespaces, all, err = liveResourceListNamespaces("team-b", true, map[string]bool{"team-a": true, "team-b": true}, true)
	if err != nil || all || len(namespaces) != 1 || namespaces[0] != "team-b" {
		t.Fatalf("explicit namespace = %#v all=%v err=%v", namespaces, all, err)
	}
	if _, _, err := liveResourceListNamespaces("team-b", true, map[string]bool{"team-a": true}, true); err == nil {
		t.Fatal("out-of-scope namespace must fail")
	}
	namespaces, all, err = liveResourceListNamespaces("", true, nil, false)
	if err != nil || !all || len(namespaces) != 0 {
		t.Fatalf("admin scopes = %#v all=%v err=%v", namespaces, all, err)
	}
}
