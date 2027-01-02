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

func nativePlayerSessionOpen(_ string) uint64                { return 0 }
func nativePlayerSessionOpenDual(_, _ string) uint64         { return 0 }
func nativePlayerSessionOpenMemory(_ []byte) uint64          { return 0 }
func nativePlayerSessionClose(_ uint64)                      {}
func nativePlayerSessionPlay(_ uint64)                       {}
func nativePlayerSessionPause(_ uint64)                      {}
func nativePlayerSessionSeek(_ uint64, _ int64)              {}
func nativePlayerSessionSetRateMilli(_ uint64, _ uint32)     {}
func nativePlayerSessionSetVolumeMilli(_ uint64, _ uint32)   {}
func nativePlayerSessionSetMuted(_ uint64, _ bool)           {}
func nativePlayerSessionSetLoop(_ uint64, _ bool)            {}
func nativePlayerSessionPoll(_ uint64, _ *FramePacket) bool { return false }
func nativePlayerSessionWait(_, _ uint64, _, _ uint32, _ *FramePacket) (bool, bool) {
	return false, false
}
func nativePlayerSessionReadBack(_ uint64, _ []byte) (int, int, int, bool) {
	return 0, 0, 0, false
}
func nativePlayerSessionError(_ uint64) string      { return "" }
func nativePlayerSetSmartWarp(_, _ uint32)                {}
func nativePlayerSetSrLive(_, _, _, _, _, _ uint32)       {}
