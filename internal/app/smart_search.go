package app

import (
	"sort"
	"strconv"
	"strings"
	"time"

	"douyin/internal/hub"
)

// parsedSmartQuery represents an advanced search query supporting:
//   - Multi-word AND terms:           "聊斋 动画"
//   - Author filter (@name):          "@古卷残灯"
//   - Exclusion terms (-word):        "-解说"
//   - Source filter (site:/来源:):    "site:bili", "来源:抖音"
//   - Duration filter (>3m, <60s):    ">3m", "dur:>10m", "<2m"
type parsedSmartQuery struct {
	Raw          string
	PlainQuery   string // cleaned query sent to remote platform search APIs
	Include      []string
	Exclude      []string
	Authors      []string
	SourceFilter hub.Source
	MinDur       time.Duration
	MaxDur       time.Duration
}

func parseSmartQuery(raw string) parsedSmartQuery {
	pq := parsedSmartQuery{Raw: raw}
	fields := strings.Fields(strings.TrimSpace(raw))
	var plain []string
	for _, f := range fields {
		low := strings.ToLower(f)
		switch {
		case strings.HasPrefix(f, "@") && len(f) > 1:
			author := strings.ToLower(strings.TrimPrefix(f, "@"))
			pq.Authors = append(pq.Authors, author)
			plain = append(plain, strings.TrimPrefix(f, "@"))
		case strings.HasPrefix(f, "-") && len(f) > 1:
			pq.Exclude = append(pq.Exclude, strings.ToLower(strings.TrimPrefix(f, "-")))
		case strings.HasPrefix(low, "site:") || strings.HasPrefix(low, "来源:") || strings.HasPrefix(low, "来源："):
			val := strings.TrimPrefix(low, "site:")
			val = strings.TrimPrefix(val, "来源:")
			val = strings.TrimPrefix(val, "来源：")
			if src := resolveSmartSourceAlias(val); src != "" {
				pq.SourceFilter = src
			}
		case strings.HasPrefix(low, "dur:") || strings.HasPrefix(low, ">") || strings.HasPrefix(low, "<"):
			expr := strings.TrimPrefix(low, "dur:")
			if strings.HasPrefix(expr, ">") {
				if d, ok := parseCompactDuration(expr[1:]); ok {
					pq.MinDur = d
					continue
				}
			} else if strings.HasPrefix(expr, "<") {
				if d, ok := parseCompactDuration(expr[1:]); ok {
					pq.MaxDur = d
					continue
				}
			}
			pq.Include = append(pq.Include, low)
			plain = append(plain, f)
		default:
			pq.Include = append(pq.Include, low)
			plain = append(plain, f)
		}
	}
	pq.PlainQuery = strings.TrimSpace(strings.Join(plain, " "))
	if pq.PlainQuery == "" {
		pq.PlainQuery = strings.TrimSpace(raw)
	}
	return pq
}

func resolveSmartSourceAlias(s string) hub.Source {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "dy", "douyin", "抖音":
		return hub.Douyin
	case "bili", "bilibili", "b站", "哔哩哔哩":
		return hub.Bili
	case "yt", "youtube", "油管":
		return hub.YouTube
	case "hg", "hongguo", "红果":
		return hub.Hongguo
	case "tt", "tiktok":
		return hub.TikTok
	case "rr", "renren", "人人", "人人视频":
		return hub.Renren
	case "tv", "tvbox", "影视":
		return hub.TVBox
	case "fq", "fanqie", "番茄":
		return hub.Fanqie
	case "live", "直播":
		return hub.Live
	case "xm", "ximalaya", "喜马拉雅":
		return hub.Ximalaya
	default:
		return ""
	}
}

func parseCompactDuration(s string) (time.Duration, bool) {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return 0, false
	}
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return d, true
	}
	// Support bare minutes or Chinese suffixes like "3分", "1小时", "30秒"
	s = strings.ReplaceAll(s, "小时", "h")
	s = strings.ReplaceAll(s, "分钟", "m")
	s = strings.ReplaceAll(s, "分", "m")
	s = strings.ReplaceAll(s, "秒", "s")
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return d, true
	}
	if n, err := strconv.Atoi(s); err == nil && n > 0 {
		return time.Duration(n) * time.Minute, true
	}
	return 0, false
}

func (pq parsedSmartQuery) Empty() bool {
	return len(pq.Include) == 0 && len(pq.Exclude) == 0 && len(pq.Authors) == 0 &&
		pq.SourceFilter == "" && pq.MinDur == 0 && pq.MaxDur == 0
}

func (pq parsedSmartQuery) MatchesItem(it hub.Item) bool {
	if pq.SourceFilter != "" && it.Source != pq.SourceFilter {
		return false
	}
	if pq.MinDur > 0 && it.Duration > 0 && it.Duration < pq.MinDur {
		return false
	}
	if pq.MinDur > 0 && it.Duration <= 0 {
		return false
	}
	if pq.MaxDur > 0 && it.Duration > pq.MaxDur {
		return false
	}
	titleL := strings.ToLower(it.Title)
	authorL := strings.ToLower(it.Author)
	srcL := strings.ToLower(it.Source.Label())
	for _, a := range pq.Authors {
		if !strings.Contains(authorL, a) {
			return false
		}
	}
	for _, ex := range pq.Exclude {
		if strings.Contains(titleL, ex) || strings.Contains(authorL, ex) {
			return false
		}
	}
	for _, inc := range pq.Include {
		if !strings.Contains(titleL, inc) && !strings.Contains(authorL, inc) && !strings.Contains(srcL, inc) {
			return false
		}
	}
	return true
}

// filterAndRankSearchItems enriches search results with local watch history
// progress (so already-watched items show their progress badge), filters by
// parsedSmartQuery operators (@author, -exclude, >dur), and ranks by relevance.
func filterAndRankSearchItems(items []hub.Item, pq parsedSmartQuery, hlog *hub.Log) []hub.Item {
	if len(items) == 0 {
		return nil
	}
	type scored struct {
		it    hub.Item
		score int
	}
	out := make([]scored, 0, len(items))
	plainL := strings.ToLower(pq.PlainQuery)
	for _, it := range items {
		if hlog != nil && !hlog.Paused() {
			if rec, ok := hlog.Get(it.Source, it.ID); ok {
				if it.Progress == 0 && rec.Progress > 0 {
					it.Progress = rec.Progress
				}
				if it.Duration == 0 && rec.Duration > 0 {
					it.Duration = rec.Duration
				}
				if it.WatchedAt.IsZero() {
					it.WatchedAt = rec.WatchedAt
				}
			}
		}
		// Apply strict operator filters (@author, -exclude, duration) even on
		// remote search results, while letting remote fuzzy keyword hits survive
		// if no explicit exclude/author/dur rule rejects them.
		if pq.MinDur > 0 && (it.Duration <= 0 || it.Duration < pq.MinDur) {
			continue
		}
		if pq.MaxDur > 0 && it.Duration > pq.MaxDur {
			continue
		}
		titleL := strings.ToLower(it.Title)
		authorL := strings.ToLower(it.Author)
		reject := false
		for _, a := range pq.Authors {
			if !strings.Contains(authorL, a) {
				reject = true
				break
			}
		}
		if reject {
			continue
		}
		for _, ex := range pq.Exclude {
			if strings.Contains(titleL, ex) || strings.Contains(authorL, ex) {
				reject = true
				break
			}
		}
		if reject {
			continue
		}

		sc := 0
		if plainL != "" {
			if titleL == plainL {
				sc += 100
			} else if strings.HasPrefix(titleL, plainL) {
				sc += 60
			} else if strings.Contains(titleL, plainL) {
				sc += 40
			}
			if authorL == plainL {
				sc += 70
			} else if strings.Contains(authorL, plainL) {
				sc += 25
			}
		}
		for _, inc := range pq.Include {
			if strings.Contains(titleL, inc) {
				sc += 15
			}
			if strings.Contains(authorL, inc) {
				sc += 10
			}
		}
		out = append(out, scored{it: it, score: sc})
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].score > out[j].score
	})
	res := make([]hub.Item, len(out))
	for i, s := range out {
		res[i] = s.it
	}
	return res
}
