package main

import "testing"

func TestDownstreamSubjectForBindingSupportsServiceAccount(t *testing.T) {
	subject, err := downstreamSubjectForBinding(map[string]any{"serviceAccount": "apps/runner"})
	if err != nil || subject.Kind != "ServiceAccount" || subject.Namespace != "apps" || subject.Name != "runner" {
		t.Fatalf("serviceAccount subject = %#v, err=%v", subject, err)
	}
	subject, err = downstreamSubjectForBinding(map[string]any{"serviceAccountName": "runner", "serviceAccountNamespace": "apps"})
	if err != nil || subject.Kind != "ServiceAccount" || subject.Namespace != "apps" || subject.Name != "runner" {
		t.Fatalf("serviceAccountName subject = %#v, err=%v", subject, err)
	}
	if _, err := downstreamSubjectForBinding(map[string]any{"serviceAccount": "runner"}); err == nil {
		t.Fatal("serviceAccount without namespace must fail")
	}
	subject, err = downstreamSubjectForBinding(map[string]any{"userName": "alice"})
	if err != nil || subject.Kind != "User" || subject.Name != "alice" {
		t.Fatalf("user subject = %#v, err=%v", subject, err)
	}
}
