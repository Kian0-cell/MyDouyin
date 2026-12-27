//go:build windows && (amd64 || arm64)

package video

import (
	"bufio"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// A video at a URL of this computer, as an app's own server that relays it
// from the web, the engine reads through a stream of its own, by Range
// requests from Go, rather than through Media Foundation's network source.
// That source decides by itself whether the video can seek, and on Windows
// 11 26H2 (build 26300) it says no for every one (source flags 0x4,
// GetSeekable empty): SetCurrentTime is then taken and dropped, and the
// bar does nothing (#310). On 22621 the same source seeks an MP4 of this
// computer's server whatever the server answers: with Range or without,
// with a length or chunked, with its cache or without. The stream seeks
// wherever the server answers a Range, as a relaying one does. A video of
// no known length (a live stream) or an HLS or DASH manifest goes to the
// network source as before.

const (
	rangeReadBufSize    = 512 << 10 // 512 KiB read-ahead buffer over loopback HTTP
	rangeHeadCacheLimit = 256 << 10 // cache opening 256 KiB (ftyp + moov + opening GOP) in RAM
	rangeTailCacheLimit = 512 << 10 // cache trailing 512 KiB (tail moov atom) in RAM
	rangeHistWinLimit   = 256 << 10 // rolling 256 KiB backward-seek RAM window
	rangeForwardDrain   = 1 << 20   // drain forward skips up to 1 MiB without reopening HTTP
)

// rangeStream reads a video at a URL by Range requests with a 512 KiB
// read-ahead buffer plus head/tail/rolling RAM caches so MP4 moov parsing,
// split-audio interleaved reads, and rapid seeks avoid redundant HTTP reopens.
type rangeStream struct {
	url  string
	size int64
	ctx  context.Context
	stop context.CancelFunc

	mu   sync.Mutex
	pos  int64         // where the next Read reads
	body io.ReadCloser // the response being read, at at
	br   *bufio.Reader // 512 KiB buffered reader over body
	at   int64

	// Opening [0..len(head)) RAM cache (populated lazily on sequential reads from 0).
	head []byte
	// Trailing [tailStart..tailStart+len(tail)) RAM cache for tail-placed MP4 moov atoms.
	tailStart int64
	tail      []byte
	// Rolling backward-seek history window [histStart..histStart+len(hist)).
	histStart int64
	hist      []byte
}

// rangeClient reaches servers on this computer, so never through a proxy.
// Large read/write buffers cut loopback syscalls drastically on 2K/4K 60fps streams.
var rangeClient = &http.Client{Transport: &http.Transport{
	Proxy:                 nil,
	DisableCompression:    true,
	MaxIdleConnsPerHost:   16,
	ReadBufferSize:        512 << 10,
	WriteBufferSize:       64 << 10,
	IdleConnTimeout:       45 * time.Second,
	ResponseHeaderTimeout: 30 * time.Second,
}}

// openRangeStream asks rawURL for its bytes from the start and returns a
// stream over them where the answer tells their length and the server
// takes Range requests; nil where it does not, or for an HLS or DASH
// manifest.
func openRangeStream(rawURL string) *rangeStream {
	if !isLoopback(rawURL) {
		return nil
	}
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil
	}
	switch strings.ToLower(path.Ext(u.Path)) {
	case ".m3u8", ".m3u", ".mpd":
		return nil
	}
	ctx, stop := context.WithCancel(context.Background())
	s := &rangeStream{url: rawURL, ctx: ctx, stop: stop}
	resp, err := s.get(0)
	if err != nil {
		stop()
		return nil
	}
	size := int64(-1)
	switch {
	case resp.StatusCode == http.StatusPartialContent:
		size = contentRangeTotal(resp.Header.Get("Content-Range"))
	case resp.StatusCode == http.StatusOK && strings.EqualFold(resp.Header.Get("Accept-Ranges"), "bytes"):
		size = resp.ContentLength
	}
	if ct, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); size <= 0 || strings.Contains(ct, "mpegurl") || strings.Contains(ct, "dash+xml") {
		resp.Body.Close()
		stop()
		return nil
	}
	s.size, s.body, s.br = size, resp.Body, bufio.NewReaderSize(resp.Body, rangeReadBufSize)
	return s
}

func (s *rangeStream) get(from int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(s.ctx, http.MethodGet, s.url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Range", "bytes="+strconv.FormatInt(from, 10)+"-")
	resp, err := rangeClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusPartialContent && (from > 0 || resp.StatusCode != http.StatusOK) {
		resp.Body.Close()
		return nil, errors.New("video: " + resp.Status)
	}
	return resp, nil
}

// contentRangeTotal is the length in "bytes a-b/total", or -1.
func contentRangeTotal(v string) int64 {
	_, total, ok := strings.Cut(v, "/")
	if !ok {
		return -1
	}
	n, err := strconv.ParseInt(strings.TrimSpace(total), 10, 64)
	if err != nil {
		return -1
	}
	return n
}

// serveFromCache serves as many bytes as possible at s.pos from the head, tail,
// or rolling history RAM caches without touching HTTP.
func (s *rangeStream) serveFromCache(p []byte) int {
	if len(p) == 0 {
		return 0
	}
	if s.pos < int64(len(s.head)) {
		n := copy(p, s.head[s.pos:])
		s.pos += int64(n)
		return n
	}
	if len(s.tail) > 0 && s.pos >= s.tailStart && s.pos < s.tailStart+int64(len(s.tail)) {
		n := copy(p, s.tail[s.pos-s.tailStart:])
		s.pos += int64(n)
		return n
	}
	if len(s.hist) > 0 && s.pos >= s.histStart && s.pos < s.histStart+int64(len(s.hist)) {
		n := copy(p, s.hist[s.pos-s.histStart:])
		s.pos += int64(n)
		return n
	}
	return 0
}

// recordCache stores newly read bytes [off..off+len(chunk)) into the head, tail,
// and rolling history RAM caches for instant zero-reopen backward/moov seeks.
func (s *rangeStream) recordCache(off int64, chunk []byte) {
	if len(chunk) == 0 {
		return
	}
	// 1. Head cache: extend contiguously from offset 0 up to rangeHeadCacheLimit.
	if off <= int64(len(s.head)) && len(s.head) < rangeHeadCacheLimit {
		overlap := int64(len(s.head)) - off
		if overlap >= 0 && overlap < int64(len(chunk)) {
			add := chunk[overlap:]
			room := rangeHeadCacheLimit - len(s.head)
			if len(add) > room {
				add = add[:room]
			}
			s.head = append(s.head, add...)
		}
	}
	// 2. Tail cache: keep trailing moov bytes within the last rangeTailCacheLimit.
	if s.size > rangeHeadCacheLimit && off >= s.size-rangeTailCacheLimit {
		if len(s.tail) == 0 {
			s.tailStart = off
			s.tail = append(s.tail[:0], chunk...)
		} else if off >= s.tailStart && off <= s.tailStart+int64(len(s.tail)) {
			overlap := (s.tailStart + int64(len(s.tail))) - off
			if overlap >= 0 && overlap < int64(len(chunk)) {
				add := chunk[overlap:]
				if len(s.tail)+len(add) <= rangeTailCacheLimit {
					s.tail = append(s.tail, add...)
				}
			}
		} else if off < s.tailStart && off+int64(len(chunk)) >= s.tailStart && int64(len(s.tail))+(s.tailStart-off) <= rangeTailCacheLimit {
			prefix := chunk[:s.tailStart-off]
			merged := make([]byte, len(prefix)+len(s.tail))
			copy(merged, prefix)
			copy(merged[len(prefix):], s.tail)
			s.tailStart = off
			s.tail = merged
		}
	}
	// 3. Rolling history window for small backward seeks during decode/scrubbing.
	if len(chunk) >= rangeHistWinLimit {
		s.histStart = off + int64(len(chunk)-rangeHistWinLimit)
		s.hist = append(s.hist[:0], chunk[len(chunk)-rangeHistWinLimit:]...)
		return
	}
	if len(s.hist) > 0 && off >= s.histStart && off <= s.histStart+int64(len(s.hist)) {
		overlap := (s.histStart + int64(len(s.hist))) - off
		if overlap >= 0 && overlap < int64(len(chunk)) {
			s.hist = append(s.hist, chunk[overlap:]...)
			if excess := len(s.hist) - rangeHistWinLimit; excess > 0 {
				copy(s.hist, s.hist[excess:])
				s.hist = s.hist[:rangeHistWinLimit]
				s.histStart += int64(excess)
			}
		}
		return
	}
	s.histStart = off
	s.hist = append(s.hist[:0], chunk...)
}

// read fills p from the stream's position, short only at the end.
func (s *rangeStream) read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pos >= s.size {
		return 0, io.EOF
	}
	p = p[:min(int64(len(p)), s.size-s.pos)]
	n := 0
	for n < len(p) {
		if c := s.serveFromCache(p[n:]); c > 0 {
			n += c
			continue
		}
		if s.body != nil && s.pos != s.at {
			// Drain small forward skips (e.g. interleaved audio chunks in split-audio
			// MP4 or skipped boxes) through the 512 KiB RAM buffer without reopening HTTP.
			if skip := s.pos - s.at; skip > 0 && skip <= rangeForwardDrain {
				if _, err := s.br.Discard(int(skip)); err == nil {
					s.at = s.pos
				}
			}
			if s.pos != s.at {
				s.closeBody()
			}
		}
		fresh := s.body == nil
		if fresh {
			resp, err := s.get(s.pos)
			if err != nil {
				return n, err
			}
			s.body, s.at = resp.Body, s.pos
			if s.br == nil {
				s.br = bufio.NewReaderSize(resp.Body, rangeReadBufSize)
			} else {
				s.br.Reset(resp.Body)
			}
		}
		readOff := s.pos
		m, err := io.ReadFull(s.br, p[n:])
		if m > 0 {
			s.recordCache(readOff, p[n:n+m])
			n += m
			s.pos += int64(m)
			s.at += int64(m)
		}
		if err != nil {
			// The server let go, as of a response left waiting: ask again
			// from where it got to, unless one asked anew brought nothing.
			s.closeBody()
			if fresh && m == 0 {
				return n, err
			}
		}
	}
	return n, nil
}

func (s *rangeStream) closeBody() {
	if s.body != nil {
		// Before discarding the open HTTP stream on a seek-away, harvest any
		// already-downloaded bytes sitting in s.br into the head RAM cache
		// (zero network I/O!) so jumping back to moov/mdat hits RAM at 0ms.
		if s.br != nil && s.at < rangeHeadCacheLimit {
			if avail := s.br.Buffered(); avail > 0 {
				want := min(avail, int(rangeHeadCacheLimit-s.at))
				if want > 0 {
					if peeked, err := s.br.Peek(want); err == nil && len(peeked) > 0 {
						s.recordCache(s.at, peeked)
					}
				}
			}
		}
		s.body.Close()
		s.body = nil
	}
}

// close fails a read under way at once and any after it.
func (s *rangeStream) close() {
	s.stop()
	s.mu.Lock()
	s.closeBody()
	s.mu.Unlock()
}

// The stream goes to Media Foundation as an IStream, which
// MFCreateMFByteStreamOnStream makes the byte stream the engine reads:
// a COM object in memory of COM's, which names its stream by a number.
type streamObject struct {
	vtbl uintptr
	id   uint64
	refs atomic.Int32
}

var (
	streamVtbl   [14]uintptr
	streamOnce   sync.Once
	rangeStreams sync.Map // uint64 → *rangeStream
	lastStream   atomic.Uint64

	iidISequentialStream = guid{0x0c733a30, 0x2a1c, 0x11ce, [8]byte{0xad, 0xe5, 0x00, 0xaa, 0x00, 0x44, 0x77, 0x3a}}
	iidIStream           = guid{0x0000000c, 0, 0, [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
)

const (
	sOK              = 0
	sFalse           = 1
	eNotImpl         = 0x80004001
	eNoInterface     = 0x80004002
	stgEAccessDenied = 0x80030005
	stgEReadFault    = 0x8003001e
	stgEInvalidFunc  = 0x80030001
	stgTyStream      = 2
	streamSeekSet    = 0
	streamSeekCur    = 1
	streamSeekEnd    = 2
)

// newStreamObject makes s an IStream, with one reference, which owns s
// from then on.
func newStreamObject(s *rangeStream) (uintptr, error) {
	streamOnce.Do(func() {
		notImpl := syscall.NewCallback(streamNotImpl)
		streamVtbl = [14]uintptr{
			syscall.NewCallback(streamQueryInterface),
			syscall.NewCallback(streamAddRef),
			syscall.NewCallback(streamRelease),
			syscall.NewCallback(streamRead),
			syscall.NewCallback(streamWrite),
			syscall.NewCallback(streamSeek),
			notImpl, // SetSize
			notImpl, // CopyTo
			syscall.NewCallback(streamCommit),
			notImpl, // Revert
			notImpl, // LockRegion
			notImpl, // UnlockRegion
			syscall.NewCallback(streamStat),
			notImpl, // Clone
		}
	})
	n, _, _ := procCoTaskMemAlloc.Call(unsafe.Sizeof(streamObject{}))
	if n == 0 {
		return 0, errors.New("video: out of memory")
	}
	obj := (*streamObject)(cptr(n))
	*obj = streamObject{vtbl: uintptr(unsafe.Pointer(&streamVtbl)), id: lastStream.Add(1)}
	obj.refs.Store(1)
	rangeStreams.Store(obj.id, s)
	return n, nil
}

func streamOf(this uintptr) *rangeStream {
	v, ok := rangeStreams.Load((*streamObject)(cptr(this)).id)
	if !ok {
		return nil
	}
	return v.(*rangeStream)
}

func streamQueryInterface(this, riid, out uintptr) uintptr {
	g := *(*guid)(cptr(riid))
	if g == iidIUnknown || g == iidISequentialStream || g == iidIStream {
		*(*uintptr)(cptr(out)) = this
		streamAddRef(this)
		return sOK
	}
	*(*uintptr)(cptr(out)) = 0
	return eNoInterface
}

func streamAddRef(this uintptr) uintptr {
	return uintptr((*streamObject)(cptr(this)).refs.Add(1))
}

func streamRelease(this uintptr) uintptr {
	obj := (*streamObject)(cptr(this))
	n := obj.refs.Add(-1)
	if n == 0 {
		if v, ok := rangeStreams.LoadAndDelete(obj.id); ok {
			v.(*rangeStream).close()
		}
		procCoTaskMemFree.Call(this)
	}
	return uintptr(n)
}

// streamRead is ISequentialStream.Read, on a thread of Media Foundation's.
func streamRead(this, pv, cb, pcbRead uintptr) uintptr {
	s := streamOf(this)
	n := 0
	var err error
	if s == nil {
		err = errors.New("closed")
	} else if cb > 0 {
		n, err = s.read(unsafe.Slice((*byte)(cptr(pv)), int(uint32(cb))))
	}
	if pcbRead != 0 {
		*(*uint32)(cptr(pcbRead)) = uint32(n)
	}
	switch {
	case err == nil && n == int(uint32(cb)):
		return sOK
	case err == nil || err == io.EOF:
		return sFalse
	}
	return stgEReadFault
}

func streamWrite(this, pv, cb, pcbWritten uintptr) uintptr {
	if pcbWritten != 0 {
		*(*uint32)(cptr(pcbWritten)) = 0
	}
	return stgEAccessDenied
}

// streamSeek is IStream.Seek: the next Read reads from there.
func streamSeek(this, move, origin, newPos uintptr) uintptr {
	s := streamOf(this)
	if s == nil {
		return stgEReadFault
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	to := int64(move)
	switch uint32(origin) {
	case streamSeekSet:
	case streamSeekCur:
		to += s.pos
	case streamSeekEnd:
		to += s.size
	default:
		return stgEInvalidFunc
	}
	if to < 0 {
		return stgEInvalidFunc
	}
	s.pos = to
	if newPos != 0 {
		*(*uint64)(cptr(newPos)) = uint64(to)
	}
	return sOK
}

func streamCommit(this, flags uintptr) uintptr { return sOK }

// statStg is STATSTG on 64-bit Windows.
type statStg struct {
	name                 uintptr
	typ                  uint32
	_                    uint32
	size                 uint64
	mtime, ctime, atime  uint64
	mode, locksSupported uint32
	clsid                guid
	stateBits, reserved  uint32
}

// streamStat is IStream.Stat: a stream of its length, read only, of no name.
func streamStat(this, pstatstg, flag uintptr) uintptr {
	s := streamOf(this)
	if s == nil {
		return stgEReadFault
	}
	*(*statStg)(cptr(pstatstg)) = statStg{typ: stgTyStream, size: uint64(s.size)}
	return sOK
}

func streamNotImpl(this uintptr) uintptr { return eNotImpl }
