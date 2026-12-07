package dy

import (
	"testing"
	"time"
)

func TestOptimizeRecommendBatch(t *testing.T) {
	in := []Video{
		{ID: "ad1", Ad: true, AuthorID: "a0", Likes: 99999},
		{ID: "v1", AuthorID: "a1", Likes: 5000, Comments: 200, W: 1080, H: 1920, Duration: 30 * time.Second},
		{ID: "v2", AuthorID: "a1", Likes: 4800, Comments: 180, W: 1080, H: 1920, Duration: 25 * time.Second},
		{ID: "v1", AuthorID: "a1", Likes: 5000}, // duplicate ID
		{ID: "v3", AuthorID: "a2", Likes: 3000, Comments: 90, W: 1080, H: 1920, Duration: 20 * time.Second},
	}
	out := OptimizeRecommendBatch(in)
	if len(out) != 3 {
		t.Fatalf("got %d items, want 3 (ad and duplicate dropped)", len(out))
	}
	for _, v := range out {
		if v.Ad {
			t.Fatalf("ad should have been dropped: %+v", v)
		}
	}
	if out[0].AuthorID == out[1].AuthorID {
		t.Fatalf("consecutive items have same author %q: %+v", out[0].AuthorID, out)
	}
}
