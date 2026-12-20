// Package relaymux is the multiplexing layer inside one Noise session of the
// V6 relay (docs/V6_RELAY_PHASE1.md 4.3 to 4.5): frames, stream ids, flow
// control, limits and error codes. It is not wired into relayclient yet.
package relaymux

import (
	"encoding/binary"
	"errors"
)

// Kind is the first byte of a mux frame.
type Kind uint8

const (
	KindHeaders      Kind = 1 // HEADERS; the first frame of a stream is its OPEN
	KindData         Kind = 2
	KindWindowUpdate Kind = 3
	KindCancel       Kind = 4
	KindError        Kind = 5
	KindPing         Kind = 6
	KindPong         Kind = 7
)

// FlagEndStream is bit 0 of the flags byte (END).
const FlagEndStream byte = 0x01

// Code is a mux ERROR code (plan 4.5).
type Code uint32

const (
	CodeProto    Code = 1
	CodeFlow     Code = 2
	CodeLimit    Code = 3
	CodeRoute    Code = 4
	CodeRevoked  Code = 5
	CodeTimeout  Code = 6
	CodeInternal Code = 7
)

const (
	// HeaderLen is kind(1) + streamId(4) + flags(1).
	HeaderLen = 6
	// MaxBody is the largest body of one frame (plan 4.3 [proposal]).
	MaxBody = 65000
	// MaxWindowUpdate is the largest credit of one WINDOW_UPDATE, and the
	// largest value a window may reach (2^31-1, as in HTTP/2).
	MaxWindowUpdate = 1<<31 - 1
)

var (
	ErrTruncated   = errors.New("relaymux: frame shorter than its header")
	ErrOversize    = errors.New("relaymux: frame body over the cap")
	ErrUnknownKind = errors.New("relaymux: unknown frame kind")
	ErrBadFlags    = errors.New("relaymux: bad flags")
	ErrBadStreamID = errors.New("relaymux: bad stream id for this frame kind")
	ErrBadLength   = errors.New("relaymux: bad body length for this frame kind")
	ErrBadValue    = errors.New("relaymux: bad value in frame body")
	ErrEmptyData   = errors.New("relaymux: empty DATA without END_STREAM")
)

// Frame is one decoded mux frame. Body aliases the decoded buffer.
type Frame struct {
	Kind     Kind
	StreamID uint32
	Flags    byte
	Body     []byte
}

// DecodeFrame parses one plaintext mux frame. Checks run in the order of
// docs/V6_VECTORS.md: length first (so nothing is read or allocated for an
// oversize frame), then kind, flags, stream id, body. Body aliases b.
func DecodeFrame(b []byte) (Frame, error) {
	if len(b) < HeaderLen {
		return Frame{}, ErrTruncated
	}
	if len(b) > HeaderLen+MaxBody {
		return Frame{}, ErrOversize
	}
	f := Frame{Kind: Kind(b[0]), StreamID: binary.BigEndian.Uint32(b[1:5]), Flags: b[5], Body: b[HeaderLen:]}
	if err := f.validate(); err != nil {
		return Frame{}, err
	}
	return f, nil
}

// validate applies every rule that needs no session state.
func (f Frame) validate() error {
	if len(f.Body) > MaxBody {
		return ErrOversize
	}
	if f.Kind < KindHeaders || f.Kind > KindPong {
		return ErrUnknownKind
	}
	if f.Flags&^FlagEndStream != 0 || (f.Flags&FlagEndStream != 0 && f.Kind != KindHeaders && f.Kind != KindData) {
		return ErrBadFlags
	}
	odd := f.StreamID%2 == 1
	switch f.Kind {
	case KindHeaders, KindData, KindCancel:
		if !odd {
			return ErrBadStreamID
		}
	case KindWindowUpdate, KindError:
		if f.StreamID != 0 && !odd {
			return ErrBadStreamID
		}
	default: // PING, PONG
		if f.StreamID != 0 {
			return ErrBadStreamID
		}
	}
	switch f.Kind {
	case KindHeaders:
		if len(f.Body) == 0 {
			return ErrBadLength
		}
	case KindData:
		if len(f.Body) == 0 && f.Flags&FlagEndStream == 0 {
			return ErrEmptyData
		}
	case KindWindowUpdate:
		if len(f.Body) != 4 {
			return ErrBadLength
		}
		if n := binary.BigEndian.Uint32(f.Body); n == 0 || n > MaxWindowUpdate {
			return ErrBadValue
		}
	case KindError:
		if len(f.Body) != 4 {
			return ErrBadLength
		}
		if c := Code(binary.BigEndian.Uint32(f.Body)); c < CodeProto || c > CodeInternal {
			return ErrBadValue
		}
	case KindCancel:
		if len(f.Body) != 0 {
			return ErrBadLength
		}
	case KindPing, KindPong:
		if len(f.Body) != 8 {
			return ErrBadLength
		}
	}
	return nil
}

// Append encodes f onto dst after the same validation as DecodeFrame, so the
// package never emits a frame its own decoder would refuse.
func (f Frame) Append(dst []byte) ([]byte, error) {
	if err := f.validate(); err != nil {
		return dst, err
	}
	dst = append(dst, byte(f.Kind))
	dst = binary.BigEndian.AppendUint32(dst, f.StreamID)
	dst = append(dst, f.Flags)
	return append(dst, f.Body...), nil
}

var classes = []struct {
	err   error
	class string
}{
	{ErrTruncated, "truncated"}, {ErrOversize, "oversize"}, {ErrUnknownKind, "unknown_kind"}, {ErrBadFlags, "bad_flags"},
	{ErrBadStreamID, "bad_stream_id"}, {ErrBadLength, "bad_length"}, {ErrBadValue, "bad_value"}, {ErrEmptyData, "empty_data"},
}

// ErrClass names a decode error with the class label used in the vectors
// ("" for any other error).
func ErrClass(err error) string {
	for _, c := range classes {
		if errors.Is(err, c.err) {
			return c.class
		}
	}
	return ""
}
