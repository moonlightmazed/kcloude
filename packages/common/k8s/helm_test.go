package k8s

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"testing"
)

func TestDecodeHelmRelease(t *testing.T) {
	raw := []byte(`{"name":"demo","namespace":"default","version":2,"info":{"status":"deployed","last_deployed":"2026-01-02T15:04:05Z"},"chart":{"metadata":{"name":"nginx","version":"1.0.0","appVersion":"1.25"}},"config":{"replicaCount":2}}`)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	encoded := []byte(base64.StdEncoding.EncodeToString(buf.Bytes()))
	rel, err := DecodeHelmRelease(encoded)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if rel.Name != "demo" || rel.Namespace != "default" || rel.Version != 2 ||
		rel.Chart.Metadata.Name != "nginx" || rel.Chart.Metadata.Version != "1.0.0" ||
		rel.Chart.Metadata.AppVersion != "1.25" || rel.Info.Status != "deployed" {
		t.Fatalf("unexpected release: %+v", rel)
	}
	if rel.Config["replicaCount"] != float64(2) {
		t.Fatalf("unexpected config: %+v", rel.Config)
	}
}
