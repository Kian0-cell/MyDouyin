//go:build !(windows && (amd64 || arm64))

package ocr

import (
	"errors"
	"image"
)

type Engine struct{}

func Available() bool { return false }

func Default() (*Engine, error) {
	return nil, errors.New("当前系统暂不支持免 AI 原生 OCR 引擎")
}

func (e *Engine) RecognizeRGBA(_ *image.RGBA) (string, error) {
	return "", errors.New("当前系统暂不支持免 AI 原生 OCR 引擎")
}
