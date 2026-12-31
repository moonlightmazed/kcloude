package auditlog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRedactBodyAndHeaders(t *testing.T) {
	raw := []byte(`{"password":"p@ss","nested":{"token":"t0ken","ok":"value"},"items":[{"secret":"s3cret"}]}`)
	redacted, ok := RedactBody(raw).(map[string]any)
	if !ok {
		t.Fatalf("redacted body type = %T", RedactBody(raw))
	}
	data, _ := json.Marshal(redacted)
	text := string(data)
	for _, leaked := range []string{"p@ss", "t0ken", "s3cret"} {
		if strings.Contains(text, leaked) {
			t.Fatalf("redacted body leaked %q: %s", leaked, text)
		}
	}
	if !strings.Contains(text, "value") {
		t.Fatalf("non-sensitive value lost: %s", text)
	}
	headers := RedactHeaders(map[string][]string{"Authorization": {"Bearer x"}, "Cookie": {"a=b"}, "X-Api-Key": {"k"}, "Content-Type": {"application/json"}})
	if headers["Authorization"] != "***" || headers["Cookie"] != "***" || headers["X-Api-Key"] != "***" {
		t.Fatalf("headers not redacted: %#v", headers)
	}
	if headers["Content-Type"] != "application/json" {
		t.Fatalf("content-type = %q", headers["Content-Type"])
	}
}

func TestWriteRotatingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	for i := 0; i < 5; i++ {
		line, _ := json.Marshal(map[string]any{"i": i, "msg": strings.Repeat("x", 80)})
		if err := WriteRotatingFile(path, line, 120, 2, 10); err != nil {
			t.Fatalf("WriteRotatingFile: %v", err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 || len(entries) > 3 {
		t.Fatalf("rotated files = %d, want 1..3", len(entries))
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"i":4`) {
		t.Fatalf("current file missing latest entry: %s", raw)
	}
}
