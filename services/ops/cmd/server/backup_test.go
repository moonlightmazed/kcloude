package main

import (
	"regexp"
	"testing"
)

func TestParseSizeGiB(t *testing.T) {
	cases := map[string]float64{
		"10 Gi":  10,
		"512 Mi": 0.5,
		"1 Ti":   1024,
		"1.5 Gi": 1.5,
	}
	for raw, want := range cases {
		if got := parseSizeGiB(raw); got != want {
			t.Errorf("parseSizeGiB(%q)=%v want %v", raw, got, want)
		}
	}
}

func TestBackupLabelValue(t *testing.T) {
	re := regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	for _, name := range []string{"每日备份", "prod daily backup", "a-very-long-backup-policy-name-that-exceeds-the-kubernetes-limit"} {
		value := backupLabelValue(name)
		if len(value) > 63 || !re.MatchString(value) {
			t.Errorf("invalid label value %q for %q", value, name)
		}
	}
	if backupLabelValue("每日备份") == backupLabelValue("每周备份") {
		t.Error("different Chinese backup names should not collide")
	}
}
