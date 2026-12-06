//go:build !windows

package app

import (
	"errors"
	"image"
)

var errNativeDownscaleUnsupported = errors.New("native downscale unsupported")

func decodeDownscaledNative(data []byte, maxEdge int) (*image.RGBA, error) {
	return nil, errNativeDownscaleUnsupported
}
