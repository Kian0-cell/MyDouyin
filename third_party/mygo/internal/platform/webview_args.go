package platform

import "sync/atomic"

var defaultWebViewArgs atomic.Value

// SetDefaultWebViewArgs sets extra browser arguments appended only when
// creating the default (non-proxied) WebView environment.
func SetDefaultWebViewArgs(args string) {
	defaultWebViewArgs.Store(args)
}

// DefaultWebViewArgs returns the extra browser arguments for the default
// WebView environment, or "".
func DefaultWebViewArgs() string {
	v, _ := defaultWebViewArgs.Load().(string)
	return v
}
