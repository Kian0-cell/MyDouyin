package ocr

import "context"

// ExternalRecognizer, when non-nil, lets an embedded native engine (such as
// Xo Rust xo-player's windows-rs WinRT OCR) perform hard-subtitle recognition
// before transparently falling back to the Go WinRT OCR engine.
var ExternalRecognizer func(ctx context.Context, width, height uint32, rgba []byte) (string, []string, error)
