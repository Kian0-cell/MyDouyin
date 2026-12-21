package app

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"douyin/internal/dy"
)

// Personalized on-device recommendation & taste-profile engine for XoDouyin.
// Learns implicitly from user playback behavior (completion, dwell, quick-skip,
// like, collect, comment/profile engagement, explicit not-interested) and
// re-ranks incoming Douyin recommend feed batches with MMR diversity and
// exploration slots, persisted per account in taste-profile.json.

const (
	tasteMaxAuthors     = 240
	tasteMaxTags        = 320
	tasteHalfLifeDays   = 14.0
	tasteMuteAuthorDays = 7.0
)

type tasteSignalKind uint8

const (
	signalQuickSkip tasteSignalKind = iota
	signalDwell
	signalComplete
	signalLike
	signalCollect
	signalEngage // opened comments or author profile
	signalNotInterested
)

type tasteWeight struct {
	Score   float64   `json:"s"`
	Updated time.Time `json:"u"`
}

type accountTaste struct {
	Authors     map[string]tasteWeight `json:"authors,omitempty"`
	Tags        map[string]tasteWeight `json:"tags,omitempty"`
	MutedUntil  map[string]time.Time   `json:"mutedUntil,omitempty"`
	DurShort    float64                `json:"durShort,omitempty"`  // < 30s
	DurMedium   float64                `json:"durMedium,omitempty"` // 30s..180s
	DurLong     float64                `json:"durLong,omitempty"`   // > 180s
	TotalEvents int                    `json:"events,omitempty"`
}

type tasteStore struct {
	Version  int                      `json:"version"`
	Accounts map[string]*accountTaste `json:"accounts,omitempty"`
}

func (a *app) tasteProfileFile() string {
	if a.settingsFile == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(a.settingsFile), "taste-profile.json")
}

func (a *app) currentTaste() *accountTaste {
	if a.taste == nil {
		a.taste = &tasteStore{Version: 1, Accounts: map[string]*accountTaste{}}
		if file := a.tasteProfileFile(); file != "" {
			if b, err := os.ReadFile(file); err == nil {
				var loaded tasteStore
				if json.Unmarshal(b, &loaded) == nil && loaded.Accounts != nil {
					a.taste = &loaded
				}
			}
		}
	}
	cur := a.accounts.Current
	if cur == "" {
		cur = "_guest"
	}
	at := a.taste.Accounts[cur]
	if at == nil {
		at = &accountTaste{
			Authors:    map[string]tasteWeight{},
			Tags:       map[string]tasteWeight{},
			MutedUntil: map[string]time.Time{},
		}
		a.taste.Accounts[cur] = at
	}
	if at.Authors == nil {
		at.Authors = map[string]tasteWeight{}
	}
	if at.Tags == nil {
		at.Tags = map[string]tasteWeight{}
	}
	if at.MutedUntil == nil {
		at.MutedUntil = map[string]time.Time{}
	}
	return at
}

func (a *app) saveTasteProfile() {
	if a.taste == nil || a.incognito {
		return
	}
	file := a.tasteProfileFile()
	if file == "" {
		return
	}
	b, err := json.Marshal(a.taste)
	if err != nil {
		return
	}
	a.saveInBackground(file, "taste profile", b)
}

func decayScore(w tasteWeight, now time.Time) float64 {
	if w.Score == 0 {
		return 0
	}
	days := now.Sub(w.Updated).Hours() / 24.0
	if days <= 0 {
		return w.Score
	}
	return w.Score * math.Pow(0.5, days/tasteHalfLifeDays)
}

func updateTasteWeight(m map[string]tasteWeight, key string, delta float64, now time.Time) {
	if key == "" || delta == 0 {
		return
	}
	prev := decayScore(m[key], now)
	next := math.Max(-12, math.Min(15, prev+delta))
	m[key] = tasteWeight{Score: next, Updated: now}
}

func pruneTasteMap(m map[string]tasteWeight, limit int, now time.Time) {
	if len(m) <= limit {
		return
	}
	type entry struct {
		k   string
		mag float64
	}
	list := make([]entry, 0, len(m))
	for k, w := range m {
		d := math.Abs(decayScore(w, now))
		if d < 0.05 {
			delete(m, k)
			continue
		}
		list = append(list, entry{k: k, mag: d})
	}
	if len(m) <= limit {
		return
	}
	sort.Slice(list, func(i, j int) bool { return list[i].mag > list[j].mag })
	for _, e := range list[limit:] {
		delete(m, e.k)
	}
}

func tasteAuthorKey(v dy.Video) string {
	if v.AuthorUID != "" {
		return v.AuthorUID
	}
	if v.AuthorID != "" {
		return v.AuthorID
	}
	return strings.TrimSpace(v.Author)
}

// recordTasteSignal updates the on-device personalized interest profile from
// an implicit or explicit user action on video v. Ignored in incognito mode.
func (a *app) recordTasteSignal(v dy.Video, kind tasteSignalKind) {
	if a.incognito || a.mode != modeDouyin || v.ID == "" || v.Live != nil || isLocalVideo(v) {
		return
	}
	now := a.clockNow()
	at := a.currentTaste()

	var authorDelta, tagDelta, durDelta float64
	switch kind {
	case signalQuickSkip:
		authorDelta, tagDelta, durDelta = -0.85, -0.55, -0.25
	case signalDwell:
		authorDelta, tagDelta, durDelta = +1.00, +0.65, +0.45
	case signalComplete:
		authorDelta, tagDelta, durDelta = +1.85, +1.20, +0.85
	case signalLike:
		authorDelta, tagDelta, durDelta = +2.40, +1.50, +0.60
	case signalCollect:
		authorDelta, tagDelta, durDelta = +3.00, +1.90, +0.90
	case signalEngage:
		authorDelta, tagDelta, durDelta = +1.20, +0.75, +0.30
	case signalNotInterested:
		authorDelta, tagDelta, durDelta = -6.00, -2.80, -0.50
	default:
		return
	}

	akey := tasteAuthorKey(v)
	updateTasteWeight(at.Authors, akey, authorDelta, now)
	if kind == signalNotInterested && akey != "" {
		at.MutedUntil[akey] = now.Add(time.Duration(tasteMuteAuthorDays*24) * time.Hour)
	}
	for _, tag := range dy.ExtractHashtags(v.Desc) {
		updateTasteWeight(at.Tags, tag, tagDelta, now)
	}
	if v.Duration > 0 && !v.IsAlbum() {
		sec := v.Duration.Seconds()
		switch {
		case sec < 30:
			at.DurShort = math.Max(-8, math.Min(12, at.DurShort*0.97+durDelta))
		case sec <= 180:
			at.DurMedium = math.Max(-8, math.Min(12, at.DurMedium*0.97+durDelta))
		default:
			at.DurLong = math.Max(-8, math.Min(12, at.DurLong*0.97+durDelta))
		}
	}
	at.TotalEvents++

	pruneTasteMap(at.Authors, tasteMaxAuthors, now)
	pruneTasteMap(at.Tags, tasteMaxTags, now)
	for k, until := range at.MutedUntil {
		if now.After(until) {
			delete(at.MutedUntil, k)
		}
	}
	a.saveTasteProfile()
}

// recordSlotExitSignal evaluates how long the user watched s before leaving it
// and feeds a quick-skip / dwell / completion signal into the taste profile.
func (a *app) recordSlotExitSignal(s *slot) {
	if s == nil || s.v.ID == "" || s.v.Live != nil || s.v.IsAlbum() || isLocalVideo(s.v) {
		return
	}
	if s.tasteDone {
		return
	}
	at := s.lastAt
	if pos := s.at(); pos > at {
		at = pos
	}
	dur := slotDuration(s)
	switch {
	case dur > 0 && at >= 5*time.Second && float64(at)/float64(dur) >= 0.80:
		s.tasteDone = true
		a.recordTasteSignal(s.v, signalComplete)
	case at >= 15*time.Second:
		s.tasteDone = true
		a.recordTasteSignal(s.v, signalDwell)
	case at > 300*time.Millisecond && at < 2500*time.Millisecond && (dur <= 0 || dur >= 6*time.Second):
		s.tasteDone = true
		a.recordTasteSignal(s.v, signalQuickSkip)
	}
}

// rerankDouyinFeed applies personalized taste scoring + MMR diversity +
// exploration slots to an incoming Douyin recommend batch.
func (a *app) rerankDouyinFeed(vs []dy.Video) []dy.Video {
	if len(vs) <= 1 || a.incognito {
		return vs
	}
	now := a.clockNow()
	at := a.currentTaste()
	if at.TotalEvents == 0 && len(at.MutedUntil) == 0 {
		return vs
	}

	type cand struct {
		v         dy.Video
		score     float64
		muted     bool
		authorKey string
		tags      []string
		explore   bool
	}
	cands := make([]cand, 0, len(vs))
	for i, v := range vs {
		akey := tasteAuthorKey(v)
		muted := false
		if until, ok := at.MutedUntil[akey]; ok && now.Before(until) {
			muted = true
		}

		// Preserve upstream batch order as a mild prior (already optimized by
		// dy.OptimizeRecommendBatch).
		s := float64(len(vs)-i) * 0.28

		// Personal author affinity (bounded to prevent runaway lock-in).
		if w, ok := at.Authors[akey]; ok {
			s += math.Max(-4.5, math.Min(4.5, decayScore(w, now)*0.65))
		}

		// Personal hashtag affinity (average of top matched tags).
		tags := dy.ExtractHashtags(v.Desc)
		if len(tags) > 0 {
			tagSum, tagHits := 0.0, 0
			for _, t := range tags {
				if w, ok := at.Tags[t]; ok {
					tagSum += decayScore(w, now)
					tagHits++
				}
			}
			if tagHits > 0 {
				avg := tagSum / float64(tagHits)
				s += math.Max(-3.0, math.Min(3.5, avg*0.55))
			}
		}

		// Personal duration bucket preference.
		if v.Duration > 0 && !v.IsAlbum() {
			sec := v.Duration.Seconds()
			var pref float64
			switch {
			case sec < 30:
				pref = at.DurShort
			case sec <= 180:
				pref = at.DurMedium
			default:
				pref = at.DurLong
			}
			s += math.Max(-1.2, math.Min(1.5, pref*0.18))
		}

		if muted {
			s -= 25.0
		}

		// Mark unprofiled high-quality items as exploration candidates to avoid
		// filter bubbles (1 exploration slot every ~6 items).
		_, knownAuthor := at.Authors[akey]
		explore := !muted && !knownAuthor && (v.Likes >= 500 || v.Collects >= 50)
		cands = append(cands, cand{
			v:         v,
			score:     s,
			muted:     muted,
			authorKey: akey,
			tags:      tags,
			explore:   explore,
		})
	}

	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].muted != cands[j].muted {
			return !cands[i].muted
		}
		return cands[i].score > cands[j].score
	})

	// MMR-style greedy selection: penalize repeated authors within a 4-slot
	// window and repeated hashtags back-to-back; inject 1 exploration item
	// every 6 positions.
	out := make([]dy.Video, 0, len(cands))
	used := make([]bool, len(cands))
	recentAuthors := make([]string, 0, len(cands))
	lastTags := map[string]bool{}

	for pos := 0; pos < len(cands); pos++ {
		wantExplore := pos > 0 && pos%6 == 4
		bestIdx := -1
		bestVal := -1e9
		for i, c := range cands {
			if used[i] {
				continue
			}
			val := c.score
			if wantExplore && c.explore {
				val += 2.2
			}
			// Author window penalty (last 4 items).
			if c.authorKey != "" {
				start := max(0, len(recentAuthors)-4)
				for k := start; k < len(recentAuthors); k++ {
					if recentAuthors[k] == c.authorKey {
						dist := len(recentAuthors) - k
						val -= 4.0 / float64(dist)
					}
				}
			}
			// Back-to-back hashtag overlap penalty.
			for _, t := range c.tags {
				if lastTags[t] {
					val -= 1.1
				}
			}
			if val > bestVal {
				bestVal = val
				bestIdx = i
			}
		}
		if bestIdx < 0 {
			break
		}
		used[bestIdx] = true
		picked := cands[bestIdx]
		out = append(out, picked.v)
		recentAuthors = append(recentAuthors, picked.authorKey)
		clear(lastTags)
		for _, t := range picked.tags {
			lastTags[t] = true
		}
	}
	return out
}
