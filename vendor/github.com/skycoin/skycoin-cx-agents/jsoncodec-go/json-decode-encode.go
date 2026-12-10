// Package jsoncodec reads and writes JSON without reflection, for the
// methods jsoncodec-gen-main-go writes. TinyGo cannot run the reflection
// that encoding/json uses on structs, and the web GUI is built with TinyGo.
package jsoncodec

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"io"
	"time"
)

// Reader is a value with a generated JSONRead method.
type Reader interface {
	JSONRead(decoder *jsontext.Decoder) error
}

// Writer is a value with a generated JSONWrite method.
type Writer interface {
	JSONWrite(encoder *jsontext.Encoder) error
}

// Decode reads one JSON value from encoded into destination.
func Decode(encoded []byte, destination Reader) error {
	return StreamDecode(bytes.NewReader(encoded), destination)
}

// StreamDecode reads one JSON value from source into destination.
func StreamDecode(source io.Reader, destination Reader) error {
	return destination.JSONRead(jsontext.NewDecoder(source))
}

// Encode writes written as JSON.
func Encode(written Writer) ([]byte, error) {
	var out bytes.Buffer
	encoder := jsontext.NewEncoder(&out)
	if err := written.JSONWrite(encoder); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

// ObjectRead reads an object, calling field for each member name with the
// decoder at its value. field must read or skip the value. null is no object.
func ObjectRead(decoder *jsontext.Decoder, field func(memberName string) error) error {
	token, err := decoder.ReadToken()
	if err != nil {
		return err
	}
	switch token.Kind() {
	case 'n':
		return nil
	case '{':
	default:
		return fmt.Errorf("jsoncodec: want an object, found %v", token.Kind())
	}
	for decoder.PeekKind() != '}' {
		memberName, err := decoder.ReadToken()
		if err != nil {
			return err
		}
		if err := field(memberName.String()); err != nil {
			return err
		}
	}
	_, err = decoder.ReadToken()
	return err
}

// SliceRead reads an array into list, each element with element. null is
// a nil list.
func SliceRead[T any](decoder *jsontext.Decoder, list *[]T, element func(*jsontext.Decoder, *T) error) error {
	if decoder.PeekKind() == 'n' {
		_, err := decoder.ReadToken()
		*list = nil
		return err
	}
	token, err := decoder.ReadToken()
	if err != nil {
		return err
	}
	if token.Kind() != '[' {
		return fmt.Errorf("jsoncodec: want an array, found %v", token.Kind())
	}
	read := make([]T, 0)
	for decoder.PeekKind() != ']' {
		var destination T
		if err := element(decoder, &destination); err != nil {
			return err
		}
		read = append(read, destination)
	}
	*list = read
	_, err = decoder.ReadToken()
	return err
}

// PointerRead reads a destination that may be null into a new T.
func PointerRead[T any](decoder *jsontext.Decoder, pointer **T, element func(*jsontext.Decoder, *T) error) error {
	if decoder.PeekKind() == 'n' {
		_, err := decoder.ReadToken()
		*pointer = nil
		return err
	}
	destination := new(T)
	if err := element(decoder, destination); err != nil {
		return err
	}
	*pointer = destination
	return nil
}

// scalarRead reads a token of kind, or null, which leaves the destination as it is.
func scalarRead(decoder *jsontext.Decoder, kind jsontext.Kind) (jsontext.Token, bool, error) {
	token, err := decoder.ReadToken()
	if err != nil || token.Kind() == 'n' {
		return token, false, err
	}
	if token.Kind() != kind && !(kind == 't' && token.Kind() == 'f') {
		return token, false, fmt.Errorf("jsoncodec: want %v, found %v", kind, token.Kind())
	}
	return token, true, nil
}

func StringRead(decoder *jsontext.Decoder, destination *string) error {
	token, found, err := scalarRead(decoder, '"')
	if found {
		*destination = token.String()
	}
	return err
}

func IntRead(decoder *jsontext.Decoder, destination *int) error {
	token, found, err := scalarRead(decoder, '0')
	if !found {
		return err
	}
	tokenInteger, err := token.Int()
	*destination = int(tokenInteger)
	return err
}

func Int64Read(decoder *jsontext.Decoder, destination *int64) error {
	token, found, err := scalarRead(decoder, '0')
	if !found {
		return err
	}
	*destination, err = token.Int()
	return err
}

func Float64Read(decoder *jsontext.Decoder, destination *float64) error {
	token, found, err := scalarRead(decoder, '0')
	if !found {
		return err
	}
	*destination, err = token.Float()
	return err
}

func BoolRead(decoder *jsontext.Decoder, destination *bool) error {
	token, found, err := scalarRead(decoder, 't')
	if found {
		*destination = token.Bool()
	}
	return err
}

// TimeRead reads an RFC 3339 time, as time.Time.MarshalJSON writes it.
func TimeRead(decoder *jsontext.Decoder, destination *time.Time) error {
	token, found, err := scalarRead(decoder, '"')
	if !found {
		return err
	}
	*destination, err = time.Parse(time.RFC3339Nano, token.String())
	return err
}

// RawRead keeps the next destination as it is written.
func RawRead(decoder *jsontext.Decoder, destination *json.RawMessage) error {
	raw, err := decoder.ReadValue()
	if err != nil {
		return err
	}
	if raw.Kind() == 'n' {
		*destination = nil
		return nil
	}
	*destination = bytes.Clone(raw)
	return nil
}

// Skip reads past a member the type does not have.
func Skip(decoder *jsontext.Decoder) error {
	return decoder.SkipValue()
}

func MemberName(encoder *jsontext.Encoder, memberName string) error {
	return encoder.WriteToken(jsontext.String(memberName))
}

func ObjectBegin(encoder *jsontext.Encoder) error {
	return encoder.WriteToken(jsontext.BeginObject)
}

func ObjectEnd(encoder *jsontext.Encoder) error {
	return encoder.WriteToken(jsontext.EndObject)
}

func StringWrite(encoder *jsontext.Encoder, written string) error {
	return encoder.WriteToken(jsontext.String(written))
}

func IntWrite(encoder *jsontext.Encoder, written int) error {
	return encoder.WriteToken(jsontext.Int(int64(written)))
}

func Int64Write(encoder *jsontext.Encoder, written int64) error {
	return encoder.WriteToken(jsontext.Int(written))
}

func Float64Write(encoder *jsontext.Encoder, written float64) error {
	return encoder.WriteToken(jsontext.Float(written))
}

func BoolWrite(encoder *jsontext.Encoder, written bool) error {
	return encoder.WriteToken(jsontext.Bool(written))
}

func TimeWrite(encoder *jsontext.Encoder, written time.Time) error {
	return encoder.WriteToken(jsontext.String(written.Format(time.RFC3339Nano)))
}

// RawWrite writes a kept written, or null when there is none.
func RawWrite(encoder *jsontext.Encoder, written json.RawMessage) error {
	if len(written) == 0 {
		return encoder.WriteToken(jsontext.Null)
	}
	return encoder.WriteValue(jsontext.Value(written))
}

// SliceWrite writes list as an array, or null for a nil list, as
// encoding/json does.
func SliceWrite[T any](encoder *jsontext.Encoder, list []T, element func(*jsontext.Encoder, T) error) error {
	if list == nil {
		return encoder.WriteToken(jsontext.Null)
	}
	if err := encoder.WriteToken(jsontext.BeginArray); err != nil {
		return err
	}
	for _, written := range list {
		if err := element(encoder, written); err != nil {
			return err
		}
	}
	return encoder.WriteToken(jsontext.EndArray)
}

// PointerWrite writes the written pointer points at, or null.
func PointerWrite[T any](encoder *jsontext.Encoder, pointer *T, element func(*jsontext.Encoder, T) error) error {
	if pointer == nil {
		return encoder.WriteToken(jsontext.Null)
	}
	return element(encoder, *pointer)
}
