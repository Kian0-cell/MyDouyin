package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSyncXoCoreDLLReplacesValidPayloadAndRejectsCorrupt(t *testing.T) {
	validPayload := append([]byte{'M', 'Z'}, make([]byte, 4096)...)
	corruptPayload := []byte("NOT-A-PE-BINARY-CORRUPT")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok/xo_core.dll":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(validPayload)
		case "/bad/xo_core.dll":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(corruptPayload)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	livePath := filepath.Join(dir, "xo_core.dll")
	if err := os.WriteFile(livePath, []byte("MZold"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Valid PE payload replaces existing xo_core.dll atomically.
	err := syncXoCoreDLL(context.Background(), srv.Client(), "", "xo_core.dll", srv.URL+"/ok/xo_core.dll", int64(len(validPayload)), dir)
	if err != nil {
		t.Fatalf("syncXoCoreDLL valid failed: %v", err)
	}
	got, err := os.ReadFile(livePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(validPayload) || got[0] != 'M' || got[1] != 'Z' {
		t.Fatalf("unexpected synced xo_core.dll: len=%d", len(got))
	}

	// 2. Corrupt non-MZ payload must be rejected on Windows without touching existing xo_core.dll.
	if runtime.GOOS == "windows" {
		err = syncXoCoreDLL(context.Background(), srv.Client(), "", "xo_core.dll", srv.URL+"/bad/xo_core.dll", int64(len(corruptPayload)), dir)
		if err == nil {
			t.Fatal("expected corrupt non-MZ payload to fail PE verification")
		}
		gotAfter, err := os.ReadFile(livePath)
		if err != nil || len(gotAfter) != len(validPayload) {
			t.Fatalf("existing xo_core.dll must remain intact after failed sync: len=%d err=%v", len(gotAfter), err)
		}
	}
}
