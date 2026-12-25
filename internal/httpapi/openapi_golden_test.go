package httpapi

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestOpenAPIGolden forces every change to the public v1 contract to be
// deliberate. Additive changes still update this file. Anything removed or
// retyped must be treated as a breaking change (see docs/HTTP-API.md).
func TestOpenAPIGolden(t *testing.T) {
	reg := NewRegistry()

	RegisterStatusAction(reg, func(context.Context) (GetStatusResponse, error) {
		return GetStatusResponse{}, nil
	})

	got, err := OpenAPIJSON(reg, "golden")

	if err != nil {
		t.Fatal(err)
	}

	got = append(bytes.TrimSpace(got), '\n')

	path := filepath.Join("testdata", "openapi.golden.json")

	if os.Getenv("UPDATE_OPENAPI_GOLDEN") == "1" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}

		return
	}

	want, err := os.ReadFile(path)

	if err != nil {
		t.Fatalf("read golden (run UPDATE_OPENAPI_GOLDEN=1 go test ./internal/httpapi): %v", err)
	}

	if !bytes.Equal(got, want) {
		t.Fatalf("OpenAPI contract changed. Review compatibility, update docs/HTTP-API.md, then run UPDATE_OPENAPI_GOLDEN=1 go test ./internal/httpapi to accept the new schema.")
	}
}
