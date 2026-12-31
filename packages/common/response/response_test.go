package response

import (
	"encoding/json"
	"testing"
)

func TestListEnvelopeSerializesFallback(t *testing.T) {
	raw, err := json.Marshal(ListEnvelope{
		Code: 0, Message: "ok", Data: []map[string]any{}, Total: 0,
		Page: 1, PageSize: 20, Fallback: "mysql",
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(raw) == "" || !json.Valid(raw) || !containsJSONField(string(raw), `"fallback":"mysql"`) {
		t.Fatalf("fallback missing from response: %s", raw)
	}
}

func containsJSONField(raw, field string) bool {
	for i := 0; i+len(field) <= len(raw); i++ {
		if raw[i:i+len(field)] == field {
			return true
		}
	}
	return false
}
