//go:build !windows

package app

func startDefaultWebViewSmartProxy() func() { return func() {} }
