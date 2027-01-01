//go:build !windows

package xo

import "errors"

func nativeStart(_, _, _ string) (string, string, string, error) {
	return "", "", "", errors.New("xo dynamic bridge not configured on this OS")
}

func nativeStop() {}

func nativeTrim(_ int) {}

func nativeSignDouyin(_, _, _ string) (string, bool) { return "", false }

func nativeSignBiliWBI(_, _ string, _ int64) (string, bool) { return "", false }

func nativePlayerSetEnabled(_ bool) {}

func nativePlayerProbe() string { return "" }
