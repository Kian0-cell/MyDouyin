package dy

import (
	"math"
	"sort"
	"strings"
	"time"
	"unicode"
)

// OptimizeRecommendBatch refines a raw Douyin recommend feed batch for both
// desktop and mobile:
//  1. Drops paid ads (v.Ad) and duplicate video IDs within the batch;
//  2. Scores candidates by multi-signal engagement quality (likes, comments,
//     collects, shares, interaction density), HD/2K/4K stream bonus, healthy
//     duration, recency freshness, soft-commerce demotion, and followed-creator
//     boost while keeping an exploration blend so fresh content is not drowned out;
//  3. Interleaves creators and dominant hashtags so neither the same author nor
//     the same topic appears back-to-back.
func OptimizeRecommendBatch(vs []Video) []Video {
	if len(vs) <= 1 {
		return vs
	}
	now := time.Now()
	seenID := make(map[string]struct{}, len(vs))
	type scored struct {
		v        Video
		score    float64
		idx      int
		mainTag  string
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
		// rewarding genuine engagement, high-value saves/shares, HD/4K streams,
		// and healthy duration.
		s := float64(len(vs)-i) * 0.32
		if v.Likes > 0 {
			s += math.Log10(float64(v.Likes)+1) * 1.05
		}
		if v.Comments > 0 {
			s += math.Log10(float64(v.Comments)+1) * 0.60
		}
		if v.Collects > 0 {
			// Saves strongly correlate with lasting value / rewatchability.
			s += math.Log10(float64(v.Collects)+1) * 0.85
		}
		if v.Shares > 0 {
			s += math.Log10(float64(v.Shares)+1) * 0.55
		}
		// High save-to-like ratio indicates genuinely informative / replayable content.
		if v.Likes >= 100 && v.Collects > 0 {
			ratio := float64(v.Collects) / float64(v.Likes)
			if ratio > 0.15 {
				s += math.Min(0.85, ratio*1.6)
			}
		}

		// Resolution tier bonus (720p -> 1080p -> 2K/4K).
		longEdge := max(v.W, v.H)
		switch {
		case longEdge >= 2160:
			s += 0.95
		case longEdge >= 1440:
			s += 0.75
		case longEdge >= 1080:
			s += 0.55
		case longEdge >= 720:
			s += 0.30
		}

		// Healthy duration curve (penalize <4s clickbait flashes; reward rich clips).
		if v.Live == nil && !v.IsAlbum() {
			sec := v.Duration.Seconds()
			switch {
			case sec >= 10 && sec <= 300:
				s += 0.50
			case sec > 300 && sec <= 1800:
				s += 0.35
			case sec > 0 && sec < 4:
				s -= 0.75
			}
		}

		// Gentle freshness bonus for recent uploads (<7 days).
		if !v.Created.IsZero() {
			ageHours := now.Sub(v.Created).Hours()
			if ageHours >= 0 && ageHours <= 48 {
				s += 0.45
			} else if ageHours > 48 && ageHours <= 168 {
				s += 0.20
			}
		}

		// Mild boost for followed creators, mild demotion for untagged commerce promos.
		if v.AuthorFollow > 0 {
			s += 0.45
		}
		if v.Commerce {
			s -= 0.85
		}

		tags := ExtractHashtags(v.Desc)
		mainTag := ""
		if len(tags) > 0 {
			mainTag = tags[0]
		}
		pool = append(pool, scored{v: v, score: s, idx: i, mainTag: mainTag})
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

	// Diversity-aware interleaving: avoid placing the same author within a 3-item
	// window and avoid placing the same dominant hashtag back-to-back.
	out := make([]Video, 0, len(pool))
	used := make([]bool, len(pool))
	recentAuthors := make([]string, 0, 4)
	lastTag := ""
	hasRecentAuthor := func(aid string) bool {
		if aid == "" {
			return false
		}
		start := max(0, len(recentAuthors)-3)
		for _, a := range recentAuthors[start:] {
			if a == aid {
				return true
			}
		}
		return false
	}

	for len(out) < len(pool) {
		pick := -1
		// Pass 1: fresh author (window=3) AND distinct primary hashtag.
		for i := range pool {
			if used[i] {
				continue
			}
			if hasRecentAuthor(pool[i].v.AuthorID) {
				continue
			}
			if lastTag != "" && pool[i].mainTag != "" && pool[i].mainTag == lastTag {
				continue
			}
			pick = i
			break
		}
		// Pass 2: at least avoid back-to-back same author.
		if pick == -1 {
			lastAuthor := ""
			if len(recentAuthors) > 0 {
				lastAuthor = recentAuthors[len(recentAuthors)-1]
			}
			for i := range pool {
				if used[i] {
					continue
				}
				if pool[i].v.AuthorID == "" || pool[i].v.AuthorID != lastAuthor {
					pick = i
					break
				}
			}
		}
		// Pass 3: take highest remaining score.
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
		recentAuthors = append(recentAuthors, pool[pick].v.AuthorID)
		lastTag = pool[pick].mainTag
	}
	return out
}

// ExtractHashtags extracts normalized #topic tags from a video description.
func ExtractHashtags(desc string) []string {
	if !strings.Contains(desc, "#") {
		return nil
	}
	var out []string
	seen := make(map[string]struct{}, 4)
	for i := 0; i < len(desc); {
		idx := strings.IndexByte(desc[i:], '#')
		if idx < 0 {
			break
		}
		start := i + idx + 1
		end := start
		for end < len(desc) {
			r := rune(desc[end])
			if r == '#' || r == '@' || r == ' ' || r == '\t' || r == '\n' || r == '\r' ||
				r == ',' || r == '.' || r == '!' || r == '?' || r == ';' || r == ':' {
				break
			}
			end++
		}
		tag := strings.TrimSpace(desc[start:end])
		tag = strings.TrimFunc(tag, func(r rune) bool {
			return unicode.IsPunct(r) || unicode.IsSpace(r)
		})
		tag = strings.ToLower(tag)
		if len([]rune(tag)) >= 2 && len([]rune(tag)) <= 20 {
			if _, ok := seen[tag]; !ok {
				seen[tag] = struct{}{}
				out = append(out, tag)
				if len(out) >= 6 {
					break
				}
			}
		}
		i = end
	}
	return out
}
