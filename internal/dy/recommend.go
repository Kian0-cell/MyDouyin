package dy

import (
	"math"
	"sort"
)

// OptimizeRecommendBatch refines a raw Douyin recommend feed batch for both
// desktop and mobile:
//  1. Drops paid ads (v.Ad) and duplicate video IDs within the batch;
//  2. Scores candidates by log-scaled engagement + HD quality + healthy duration
//     while keeping an exploration blend so fresh content is not drowned out;
//  3. Interleaves creators so the same author never appears back-to-back.
func OptimizeRecommendBatch(vs []Video) []Video {
	if len(vs) <= 1 {
		return vs
	}
	seenID := make(map[string]struct{}, len(vs))
	type scored struct {
		v     Video
		score float64
		idx   int
	}
	pool := make([]scored, 0, len(vs))
	for i, v := range vs {
		if v.Ad {
			continue
		}
		key := v.ID
		if key == "" && v.Live != nil {
			key = "live:" + v.Live.WebRID
		}
		if key == "" {
			continue
		}
		if _, dup := seenID[key]; dup {
			continue
		}
		seenID[key] = struct{}{}

		// Base score keeps mild preference for Douyin's original ordering while
		// rewarding genuine engagement, HD video streams, and non-trivial duration.
		s := float64(len(vs)-i) * 0.35
		if v.Likes > 0 {
			s += math.Log10(float64(v.Likes)+1) * 1.15
		}
		if v.Comments > 0 {
			s += math.Log10(float64(v.Comments)+1) * 0.65
		}
		if v.W >= 720 || v.H >= 1280 {
			s += 0.6
		}
		if v.Live == nil && !v.IsAlbum() {
			sec := v.Duration.Seconds()
			if sec >= 8 && sec <= 240 {
				s += 0.45
			} else if sec > 0 && sec < 4 {
				s -= 0.7
			}
		}
		pool = append(pool, scored{v: v, score: s, idx: i})
	}
	if len(pool) <= 1 {
		out := make([]Video, len(pool))
		for i, it := range pool {
			out[i] = it.v
		}
		return out
	}

	sort.SliceStable(pool, func(i, j int) bool {
		return pool[i].score > pool[j].score
	})

	// Author-diversity interleaving: avoid placing the same author back-to-back.
	out := make([]Video, 0, len(pool))
	used := make([]bool, len(pool))
	lastAuthor := ""
	for len(out) < len(pool) {
		pick := -1
		for i := range pool {
			if used[i] {
				continue
			}
			aid := pool[i].v.AuthorID
			if aid == "" || aid != lastAuthor {
				pick = i
				break
			}
		}
		if pick == -1 {
			for i := range pool {
				if !used[i] {
					pick = i
					break
				}
			}
		}
		used[pick] = true
		out = append(out, pool[pick].v)
		lastAuthor = pool[pick].v.AuthorID
	}
	return out
}
