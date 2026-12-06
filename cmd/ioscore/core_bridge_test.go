package main

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"douyin/internal/core"
)

func TestIOSCoreLifecycle(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	cacheDir := filepath.Join(t.TempDir(), "cache")
	raw := startCoreJSON(dataDir, cacheDir, `{"deviceName":"iPhone Test","appVersion":"0.2.93"}`)
	defer stopCore()

	var info core.Info
	if err := json.Unmarshal([]byte(raw), &info); err != nil {
		t.Fatalf("unmarshal info: %v (%s)", err, raw)
	}
	if info.Error != "" {
		t.Fatalf("startCoreJSON error: %s", info.Error)
	}
	if info.APIBaseURL == "" || info.Token == "" {
		t.Fatalf("expected non-empty apiBaseUrl and token, got %+v", info)
	}

	// Idempotent second call returns same running core info.
	raw2 := startCoreJSON(dataDir, cacheDir, "")
	if raw2 != raw {
		t.Fatalf("second startCoreJSON returned different info: %s vs %s", raw2, raw)
	}
	trimCore(2)
}
