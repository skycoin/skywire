package agentserverapi

import (
	"encoding/json"
	"encoding/json/jsontext"

	"github.com/skycoin/skycoin-cx-agents/jsoncodec-go"
)

//go:generate go run ../jsoncodec-gen-main-go -out json-codec-methods-generated.go

// listJSON reads a JSON array into list with the generated JSONRead of T.
type listJSON[T any, P interface {
	*T
	jsoncodec.Reader
}] struct {
	list *[]T
}

func listRead[T any, P interface {
	*T
	jsoncodec.Reader
}](list *[]T) listJSON[T, P] {
	return listJSON[T, P]{list: list}
}

func (l listJSON[T, P]) JSONRead(decoder *jsontext.Decoder) error {
	return jsoncodec.SliceRead(decoder, l.list, func(elementDecoder *jsontext.Decoder, element *T) error {
		return P(element).JSONRead(elementDecoder)
	})
}

// rawJSON keeps an answer as it was written.
type rawJSON struct {
	raw *json.RawMessage
}

func (r rawJSON) JSONRead(decoder *jsontext.Decoder) error {
	return jsoncodec.RawRead(decoder, r.raw)
}

// emptyObject is the request body {} of a call that takes no fields.
type emptyObject struct{}

func (emptyObject) JSONWrite(encoder *jsontext.Encoder) error {
	if err := jsoncodec.ObjectBegin(encoder); err != nil {
		return err
	}
	return jsoncodec.ObjectEnd(encoder)
}
