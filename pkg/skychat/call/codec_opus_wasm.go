//go:build js && wasm

// Package call pkg/skychat/call/codec_opus_wasm.go c3-app-chat
//
// No Opus in wasm, since gopus tables overflow LLVM's selector under TinyGo and bloat the
// blob. NewOpusCodec reports unavailable, so PCM is used.
package call

import "errors"

// NewOpusCodec is unavailable in the browser build; callers fall back to PCM.
func NewOpusCodec() (Codec, error) {
	return nil, errors.New("opus codec unavailable in the browser build (use WebCodecs or PCM)")
}
