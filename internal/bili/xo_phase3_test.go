package bili

import (
	"context"
	"testing"
	"time"
)

func TestExternalWBISignerHookAndFallback(t *testing.T) {
	orig := ExternalWBISigner
	t.Cleanup(func() { ExternalWBISigner = orig })

	params := map[string]string{"keyword": "黑神话 悟空!()*'", "page": "1"}
	mixin := "ea1db124af3c7062474693fa704f4ff8"
	ts := time.Unix(1702204169, 0)

	ExternalWBISigner = nil
	goSigned := SignWBI(params, mixin, ts)

	called := false
	ExternalWBISigner = func(p map[string]string, m string, wts int64) (string, bool) {
		called = true
		if m != mixin || wts != 1702204169 || p["page"] != "1" {
			t.Errorf("unexpected signer args: p=%v m=%q wts=%d", p, m, wts)
		}
		return "0123456789abcdef0123456789abcdef", true
	}
	extSigned := SignWBI(params, mixin, ts)
	if !called || extSigned["w_rid"] != "0123456789abcdef0123456789abcdef" || extSigned["wts"] != "1702204169" {
		t.Fatalf("external WBI signer not used: called=%v got=%+v", called, extSigned)
	}

	// Returning ok=false must transparently fall back to Go MD5 digest.
	ExternalWBISigner = func(map[string]string, string, int64) (string, bool) {
		return "", false
	}
	fallbackSigned := SignWBI(params, mixin, ts)
	if fallbackSigned["w_rid"] != goSigned["w_rid"] {
		t.Fatalf("fallback w_rid mismatch: got %q want %q", fallbackSigned["w_rid"], goSigned["w_rid"])
	}
}

func TestExternalSponsorFetcherHook(t *testing.T) {
	orig := ExternalSponsorFetcher
	t.Cleanup(func() { ExternalSponsorFetcher = orig })

	want := []SponsorSegment{{
		UUID:     "xo-seg-1",
		CID:      999,
		Category: "sponsor",
		Action:   "skip",
		Start:    10 * time.Second,
		End:      35 * time.Second,
	}}
	ExternalSponsorFetcher = func(_ context.Context, base, bvid string) ([]SponsorSegment, bool) {
		if base != "https://bsbsb.example" || bvid != "BV1test" {
			t.Errorf("unexpected args: base=%q bvid=%q", base, bvid)
		}
		return want, true
	}

	sc := &SponsorClient{}
	got, err := sc.Segments(context.Background(), "https://bsbsb.example/api", "BV1test")
	if err != nil {
		t.Fatalf("Segments via ExternalSponsorFetcher failed: %v", err)
	}
	if len(got) != 1 || got[0].UUID != "xo-seg-1" || got[0].Start != 10*time.Second {
		t.Fatalf("unexpected segments: %+v", got)
	}
}

func TestExternalDanmakuFetcherHookAndGuard(t *testing.T) {
	orig := ExternalDanmakuFetcher
	t.Cleanup(func() { ExternalDanmakuFetcher = orig })

	called := false
	ExternalDanmakuFetcher = func(_ context.Context, cid int64, dur time.Duration) ([]Danmaku, bool) {
		called = true
		if cid != 123456 || dur != 5*time.Minute {
			t.Errorf("unexpected args: cid=%d dur=%v", cid, dur)
		}
		return []Danmaku{
			{ID: 2, At: 20 * time.Second, Mode: 1, Color: 0xFFFFFF, Text: "second"},
			{ID: 1, At: 5 * time.Second, Mode: 1, Color: 0xFF0000, Text: "first"},
		}, true
	}

	c := New(Config{})
	got, err := c.Danmaku(context.Background(), 123456, 5*time.Minute)
	if err != nil {
		t.Fatalf("Danmaku via ExternalDanmakuFetcher failed: %v", err)
	}
	if !called || len(got) != 2 || got[0].Text != "first" || got[1].Text != "second" {
		t.Fatalf("unexpected danmaku result: called=%v got=%+v", called, got)
	}
}
