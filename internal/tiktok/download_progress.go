package tiktok

import "io"

type downloadProgressReader struct {
	r        io.Reader
	total    int64
	done     int64
	progress func(done, total int64)
}

func (r *downloadProgressReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	r.done += int64(n)
	if n > 0 && r.progress != nil {
		r.progress(r.done, r.total)
	}
	return n, err
}
