//go:build ios || android

package media

// On iOS and Android, playback runs through native AVPlayer / ExoPlayer and
// cmd/ioscore must never pull desktop mygo/purego packages into the mobile archive.
func setGlobalEQMasterDSP(bool) {}
