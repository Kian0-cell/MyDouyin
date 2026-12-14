package media

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const proxyCopyBufSize = 128 << 10 // 128 KiB pooled copy buffer for high-bitrate 4K/2K streams

var proxyCopyBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, proxyCopyBufSize)
		return &b
	},
}

func copyPooled(dst io.Writer, src io.Reader) (int64, error) {
	bp := proxyCopyBufPool.Get().(*[]byte)
	defer proxyCopyBufPool.Put(bp)
	return io.CopyBuffer(dst, src, *bp)
}

const (
	directRangeBlockSize = 2 << 20 // 2 MiB aligned read-ahead blocks for direct 4K/2K MP4 Range streams
	directRangeKeep      = 2       // at most 2 blocks (4 MiB) retained per route
)

type directRangeBlock struct {
	done       chan struct{}
	data       []byte
	err        error
	prefetched bool
	cancel     context.CancelFunc
}

// directRangeCache provides a bounded 4 MiB x 2 sliding read-ahead window for
// direct VOD Range passthrough routes (e.g. Douyin 4K, Bilibili single-file,
// Netdisk/TVBox MP4) so Media Foundation's sequential sub-range reads hit RAM
// without paying an upstream RTT per chunk, while canceling stale prefetches
// immediately on seek.
type directRangeCache struct {
	route  *proxyRoute
	mu     sync.Mutex
	blocks map[int64]*directRangeBlock
	recent []int64
}

func newDirectRangeCache(r *proxyRoute) *directRangeCache {
	return &directRangeCache{route: r, blocks: make(map[int64]*directRangeBlock, directRangeKeep+1)}
}

// close cancels any in-flight prefetch goroutines and drops all cached blocks
// immediately so swiping away from a video releases RAM right away.
func (c *directRangeCache) close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	for idx, b := range c.blocks {
		if b != nil {
			if b.cancel != nil {
				b.cancel()
			}
			b.data = nil
		}
		delete(c.blocks, idx)
	}
	c.recent = nil
	c.mu.Unlock()
}

// serve handles a single byte-range GET when the route already has verified
// headTotal and Accept-Ranges support (headRanges == true). Returns false to
// fall back to direct upstream passthrough on unsupported Range shapes or errors.
func (c *directRangeCache) serve(ctx context.Context, w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet || !c.route.headRanges || c.route.headTotal <= directRangeBlockSize {
		return false
	}
	rng := r.Header.Get("Range")
	if rng == "" {
		return false
	}
	start, end, ok := parseDirectByteRange(rng, c.route.headTotal)
	if !ok || end < start {
		return false
	}
	// Only intercept bounded player Range reads (up to 2 blocks); huge open-ended
	// ranges ("bytes=0-") stream directly through copyPooled without buffering.
	if end-start+1 > 2*directRangeBlockSize {
		return false
	}

	total := c.route.headTotal
	firstIdx := start / directRangeBlockSize
	blk, err := c.getBlock(ctx, firstIdx)
	if err != nil {
		return false
	}
	if ct := c.route.headType; ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
	w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusPartialContent)

	cur := start
	for cur <= end && ctx.Err() == nil {
		idx := cur / directRangeBlockSize
		var data []byte
		if idx == firstIdx {
			data = blk
		} else {
			data, err = c.getBlock(ctx, idx)
			if err != nil {
				return true
			}
		}
		blkStart := idx * directRangeBlockSize
		off := cur - blkStart
		if off < 0 || off >= int64(len(data)) {
			return true
		}
		n := min(end-cur+1, int64(len(data))-off)
		if (idx+1)*directRangeBlockSize < total && (off+n >= directRangeBlockSize/2 || end >= (idx+1)*directRangeBlockSize) {
			c.prefetch(idx + 1)
		}
		if _, err := w.Write(data[off : off+n]); err != nil {
			return true
		}
		cur += n
	}
	return true
}

func (c *directRangeCache) getBlock(ctx context.Context, idx int64) ([]byte, error) {
	c.mu.Lock()
	for k, b := range c.blocks {
		if b.prefetched && b.cancel != nil && k != idx && k != idx+1 {
			b.cancel()
			b.cancel = nil
			delete(c.blocks, k)
			c.recent = slices.DeleteFunc(c.recent, func(v int64) bool { return v == k })
		}
	}
	b := c.blocks[idx]
	if b == nil {
		b = &directRangeBlock{done: make(chan struct{})}
		c.blocks[idx] = b
		c.touchLocked(idx)
		go c.fetchBlock(c.route.ctx, nil, idx, b)
	} else {
		b.prefetched = false
		c.touchLocked(idx)
	}
	c.mu.Unlock()

	select {
	case <-b.done:
		return b.data, b.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *directRangeCache) prefetch(idx int64) {
	if c.route.ctx.Err() != nil || idx*directRangeBlockSize >= c.route.headTotal {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.blocks[idx] != nil {
		return
	}
	pctx, cancel := context.WithCancel(c.route.ctx)
	b := &directRangeBlock{done: make(chan struct{}), prefetched: true, cancel: cancel}
	c.blocks[idx] = b
	c.touchLocked(idx)
	go c.fetchBlock(pctx, cancel, idx, b)
}

func (c *directRangeCache) touchLocked(idx int64) {
	c.recent = append(slices.DeleteFunc(c.recent, func(v int64) bool { return v == idx }), idx)
	for len(c.recent) > directRangeKeep {
		evict := c.recent[0]
		c.recent = c.recent[1:]
		if old := c.blocks[evict]; old != nil && old.prefetched && old.cancel != nil {
			old.cancel()
			old.cancel = nil
		}
		delete(c.blocks, evict)
	}
}

func (c *directRangeCache) fetchBlock(parentCtx context.Context, cancelFn context.CancelFunc, idx int64, b *directRangeBlock) {
	if cancelFn != nil {
		defer cancelFn()
	}
	from := idx * directRangeBlockSize
	end := min(from+directRangeBlockSize, c.route.headTotal) - 1
	ctx, cancel := context.WithTimeout(parentCtx, 20*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.route.source, nil)
	if err == nil {
		c.route.applyHeaders(req.Header, req.URL)
		req.Header.Set("Accept-Encoding", "identity")
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", from, end))
		if c.route.headETag != "" && !strings.HasPrefix(c.route.headETag, "W/") {
			req.Header.Set("If-Range", c.route.headETag)
		}
		var resp *http.Response
		resp, err = fetch(c.route.client, req)
		if err == nil {
			defer resp.Body.Close()
			want := fmt.Sprintf("bytes %d-%d/%d", from, end, c.route.headTotal)
			if resp.StatusCode != http.StatusPartialContent || resp.Header.Get("Content-Range") != want || resp.Header.Get("Content-Encoding") != "" {
				err = fmt.Errorf("media: direct range unexpected HTTP %d %q", resp.StatusCode, resp.Header.Get("Content-Range"))
			} else {
				var data []byte
				data, err = io.ReadAll(io.LimitReader(resp.Body, end-from+2))
				if err == nil && int64(len(data)) != end-from+1 {
					err = fmt.Errorf("media: direct range short read %d/%d", len(data), end-from+1)
				}
				if err == nil {
					b.data = data
				}
			}
		}
	}
	b.err = err
	if err != nil {
		c.mu.Lock()
		if c.blocks[idx] == b {
			delete(c.blocks, idx)
			c.recent = slices.DeleteFunc(c.recent, func(v int64) bool { return v == idx })
		}
		c.mu.Unlock()
	}
	close(b.done)
}

func parseDirectByteRange(h string, total int64) (start, end int64, ok bool) {
	if !strings.HasPrefix(h, "bytes=") {
		return 0, 0, false
	}
	spec := strings.TrimSpace(strings.TrimPrefix(h, "bytes="))
	if spec == "" || strings.Contains(spec, ",") {
		return 0, 0, false
	}
	lo, hi, found := strings.Cut(spec, "-")
	if !found || lo == "" {
		return 0, 0, false
	}
	s, err := strconv.ParseInt(strings.TrimSpace(lo), 10, 64)
	if err != nil || s < 0 || s >= total {
		return 0, 0, false
	}
	if strings.TrimSpace(hi) == "" {
		return s, total - 1, true
	}
	e, err := strconv.ParseInt(strings.TrimSpace(hi), 10, 64)
	if err != nil || e < s {
		return 0, 0, false
	}
	if e >= total {
		e = total - 1
	}
	return s, e, true
}
