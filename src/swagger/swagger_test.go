package swagger

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestSpecHandler covers the OpenAPI JSON endpoint: content type, valid
// JSON body, version substitution, and the empty-version fallback to "dev".
func TestSpecHandler(t *testing.T) {
	tests := []struct {
		name        string
		version     string
		wantVersion string
	}{
		{"explicit version", "1.2.3", "1.2.3"},
		{"empty version falls back to dev", "", "dev"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := SpecHandler(tt.version, "v1")
			req := httptest.NewRequest(http.MethodGet, "/api/swagger", nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			ct := rec.Header().Get("Content-Type")
			if ct != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", ct)
			}

			var spec map[string]interface{}
			if err := json.Unmarshal(rec.Body.Bytes(), &spec); err != nil {
				t.Fatalf("body is not valid JSON: %v", err)
			}
			info, ok := spec["info"].(map[string]interface{})
			if !ok {
				t.Fatal("spec missing info object")
			}
			if info["version"] != tt.wantVersion {
				t.Errorf("info.version = %v, want %v", info["version"], tt.wantVersion)
			}
			if !strings.HasSuffix(rec.Body.String(), "\n") {
				t.Error("response body does not end with a trailing newline")
			}
		})
	}
}

// TestSpecHandler_Idempotent verifies repeated calls to the same handler
// return identical bytes — the spec is built once and reused per request.
func TestSpecHandler_Idempotent(t *testing.T) {
	h := SpecHandler("9.9.9", "v1")

	req1 := httptest.NewRequest(http.MethodGet, "/api/swagger", nil)
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)

	req2 := httptest.NewRequest(http.MethodGet, "/api/swagger", nil)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)

	if rec1.Body.String() != rec2.Body.String() {
		t.Error("SpecHandler produced different bodies for identical requests")
	}
}
