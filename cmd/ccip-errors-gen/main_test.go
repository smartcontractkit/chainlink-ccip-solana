package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestGeneratedFileUpToDate(t *testing.T) {
	src, err := generate("../../" + idlDir)
	if err != nil {
		t.Fatal(err)
	}
	cur, err := os.ReadFile("../../" + outPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(cur, src) {
		t.Fatal("ccip_errors.go is out of date: run go run ./cmd/ccip-errors-gen")
	}
}

func TestGenerateRejectsBadIDL(t *testing.T) {
	for name, errs := range map[string]string{
		"duplicate name": `[{"code":1,"name":"A"},{"code":2,"name":"A"}]`,
		"duplicate code": `[{"code":1,"name":"A"},{"code":1,"name":"B"}]`,
		"malformed":      `[{`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "ccip_router.json"), []byte(`{"errors":`+errs+`}`), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := generate(dir); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}
