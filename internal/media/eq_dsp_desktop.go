//go:build !ios && !android

package media

import "github.com/egoist/mygo/audio"

func setGlobalEQMasterDSP(enabled bool) {
	if enabled {
		audio.SetMasterDSP(globalEQ.ProcessInterleaved)
	} else {
		audio.SetMasterDSP(nil)
	}
}
