package main

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestParseRetentionDays(t *testing.T) {
	cases := map[string]int{
		"": 0, "-": 0, "<nil>": 0,
		"永久": 0, "永久保留": 0, "永不": 0, "永不删除": 0,
		"7 天": 7, "30天": 30, "14 日": 14, "30d": 30, "90 D": 90,
		"1 周": 7, "2周": 14, "4 星期": 28, "3w": 21, "12": 12,
		"保留 45 天": 45,
		"无法识别":    0, "abc": 0,
	}
	for raw, want := range cases {
		if got := parseRetentionDays(raw); got != want {
			t.Errorf("parseRetentionDays(%q) = %d, 期望 %d", raw, got, want)
		}
	}
}

func TestBackupNamespaceScope(t *testing.T) {
	cases := []struct {
		raw string
		ns  string
		all bool
	}{
		{"", "default", false},
		{"<nil>", "default", false},
		{"prod-team", "prod-team", false},
		{" prod-team ", "prod-team", false},
		{"全部", metav1.NamespaceAll, true},
		{"all", metav1.NamespaceAll, true},
	}
	for _, c := range cases {
		ns, all := backupNamespaceScope(c.raw)
		if ns != c.ns || all != c.all {
			t.Errorf("backupNamespaceScope(%q) = (%q, %v), 期望 (%q, %v)", c.raw, ns, all, c.ns, c.all)
		}
	}
}
