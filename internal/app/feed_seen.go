package app

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sync"
)

// 推荐 leaves out what it showed the account before, in this run or an
// earlier one (#192). Douyin's feed leaves out only what it served lately and
// what it was told was watched: a video scrolled past before it counted as
// watched (watchedAfter), or told in a batch that failed, came back hours
// later, after a refresh or a restart.
const feedSeenKeep = 3000 // per account, the last this many shown

// feedSeenWriter serializes feed-seen.json writes on a single background
// goroutine and coalesces rapid batches so the UI thread never blocks on
// JSON marshaling or atomic file replacement.
type feedSeenWriter struct {
	mu      sync.Mutex
	file    string
	pending map[string][]string
	running bool
	done    chan struct{}
}

func (w *feedSeenWriter) enqueue(file string, snap map[string][]string) {
	w.mu.Lock()
	w.file = file
	w.pending = snap
	if !w.running {
		w.running = true
		w.done = make(chan struct{})
		go w.drain()
	}
	w.mu.Unlock()
}

func (w *feedSeenWriter) drain() {
	for {
		w.mu.Lock()
		file, snap := w.file, w.pending
		if snap == nil {
			w.running = false
			close(w.done)
			w.mu.Unlock()
			return
		}
		w.pending = nil
		w.mu.Unlock()

		b, err := json.Marshal(snap)
		if err != nil {
			log.Printf("douyin: 推荐 shown not marshaled: %v", err)
			continue
		}
		if err := writeFileAtomic(filepath.Dir(file), file, b); err != nil {
			log.Printf("douyin: 推荐 shown not kept: %v", err)
		}
	}
}

func (w *feedSeenWriter) flush() {
	w.mu.Lock()
	done := w.done
	w.mu.Unlock()
	if done != nil {
		<-done
	}
}

// feedSeenFile is where the IDs 推荐 showed are kept: per account session
// (dy.Accounts.Current), oldest first.
func (a *app) feedSeenFile() string {
	if a.settingsFile == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(a.settingsFile), "feed-seen.json")
}

// shownInFeed is the IDs 推荐 showed the account in use, read from disk the
// first time.
func (a *app) shownInFeed() []string {
	if a.feedSeen == nil {
		if file := a.feedSeenFile(); file != "" {
			if b, err := os.ReadFile(file); err == nil {
				json.Unmarshal(b, &a.feedSeen)
			}
		}
		if a.feedSeen == nil {
			a.feedSeen = map[string][]string{}
		}
	}
	return a.feedSeen[a.accounts.Current]
}

// keepShownInFeed adds ids to what 推荐 showed the account in use, keeping
// the last feedSeenKeep, and queues an asynchronous atomic write of all
// accounts' records; accounts no longer kept are dropped.
func (a *app) keepShownInFeed(ids []string) {
	cur := a.accounts.Current
	shown := append(a.shownInFeed(), ids...)
	if len(shown) > feedSeenKeep {
		cut := len(shown) - feedSeenKeep
		n := copy(shown, shown[cut:])
		clear(shown[n:])
		shown = shown[:n]
	}
	a.feedSeen[cur] = shown
	for s := range a.feedSeen {
		if s != cur && !a.accounts.Saved(s) {
			delete(a.feedSeen, s)
		}
	}
	file := a.feedSeenFile()
	if file == "" {
		return
	}
	snap := make(map[string][]string, len(a.feedSeen))
	for k, v := range a.feedSeen {
		snap[k] = slices.Clone(v)
	}
	a.feedSeenSave.enqueue(file, snap)
}

func (a *app) flushFeedSeen() {
	a.feedSeenSave.flush()
}
