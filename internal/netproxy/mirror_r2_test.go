package netproxy

import (
	"strings"
	"testing"
)

func TestCustomR2ReleaseBasePrioritizedFirst(t *testing.T) {
	t.Setenv(envReleaseBase, "")
	SetCustomReleaseBase("https://xodouyin.pages.dev/r2")
	defer SetCustomReleaseBase("")

	urls := ReleaseBaseURLs("https://mydouyin.pages.dev/mydouyin/update-windows-amd64.json")
	if len(urls) == 0 {
		t.Fatal("ReleaseBaseURLs returned empty")
	}
	want := "https://xodouyin.pages.dev/r2/update-windows-amd64.json"
	if urls[0] != want {
		t.Fatalf("first release URL = %q, want %q (all=%v)", urls[0], want, urls)
	}
	if !strings.HasPrefix(urls[0], "https://xodouyin.pages.dev/r2/") {
		t.Fatalf("R2 custom base not prioritized first: %v", urls)
	}
}
