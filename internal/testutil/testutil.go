// Package testutil has the small helpers the packages' tests share.
package testutil

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Write writes a file under root, making its folders, and returns its path.
func Write(t testing.TB, root, path, text string) string {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return full
}

// JSON is a value as JSON text.
func JSON(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(data)
}
