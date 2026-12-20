package relaymux

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"testing"
)

const vectorsPath = "../relaycrypto/testdata/vectors.json"

type vecRepeat struct {
	Prefix string `json:"prefix"`
	Byte   string `json:"byte"`
	Total  int    `json:"totalLength"`
}

type vecFile struct {
	V2 struct {
		MuxFrames []struct {
			Name     string `json:"name"`
			Frame    string `json:"frame"`
			Kind     string `json:"kind"`
			StreamID uint32 `json:"streamId"`
			Flags    int    `json:"flags"`
			Body     string `json:"body"`
		} `json:"muxFrames"`
		MuxNegative []struct {
			Name   string     `json:"name"`
			Frame  string     `json:"frame"`
			Repeat *vecRepeat `json:"frameRepeat"`
			Error  string     `json:"error"`
		} `json:"muxNegative"`
	} `json:"v2"`
}

var kindByName = map[string]Kind{"HEADERS": KindHeaders, "DATA": KindData, "WINDOW_UPDATE": KindWindowUpdate, "CANCEL": KindCancel, "ERROR": KindError, "PING": KindPing, "PONG": KindPong}

func mustHex(t testing.TB, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func loadVec(t testing.TB) vecFile {
	t.Helper()
	raw, err := os.ReadFile(vectorsPath)
	if err != nil {
		t.Fatal(err)
	}
	var v vecFile
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.V2.MuxFrames) == 0 {
		t.Fatal("vectors.json has no v2.muxFrames")
	}
	return v
}

// The V1 vectors, produced by the Go generator and meant for Node and Dart,
// must pass through this decoder byte for byte.
func TestDecodeFrameVectors(t *testing.T) {
	v := loadVec(t)
	for _, f := range v.V2.MuxFrames {
		t.Run("ok/"+f.Name, func(t *testing.T) {
			raw := mustHex(t, f.Frame)
			got, err := DecodeFrame(raw)
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			if got.Kind != kindByName[f.Kind] || got.StreamID != f.StreamID || int(got.Flags) != f.Flags || hex.EncodeToString(got.Body) != f.Body {
				t.Fatalf("got %+v", got)
			}
			enc, err := got.Append(nil)
			if err != nil || !bytes.Equal(enc, raw) {
				t.Fatalf("re-encode = %x, %v; want %x", enc, err, raw)
			}
		})
	}
	for _, f := range v.V2.MuxNegative {
		t.Run("bad/"+f.Name, func(t *testing.T) {
			raw := mustHex(t, f.Frame)
			if f.Repeat != nil {
				raw = mustHex(t, f.Repeat.Prefix)
				for len(raw) < f.Repeat.Total {
					raw = append(raw, mustHex(t, f.Repeat.Byte)...)
				}
			}
			_, err := DecodeFrame(raw)
			if err == nil {
				t.Fatal("accepted")
			}
			if ErrClass(err) != f.Error {
				t.Fatalf("class %q (%v), want %q", ErrClass(err), err, f.Error)
			}
		})
	}
}

func TestDecodeFrameRules(t *testing.T) {
	hdr := func(kind byte, id uint32, flags byte, body ...byte) []byte {
		b := []byte{kind, 0, 0, 0, 0, flags}
		binary.BigEndian.PutUint32(b[1:5], id)
		return append(b, body...)
	}
	u32 := func(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }
	tests := []struct {
		name  string
		frame []byte
		want  error
	}{
		{"max odd stream id", hdr(1, 0xffffffff, 0, '{', '}'), nil},
		{"window update to conn", hdr(3, 0, 0, u32(1)...), nil},
		{"window update max", hdr(3, 1, 0, u32(MaxWindowUpdate)...), nil},
		{"error on odd stream", hdr(5, 7, 0, u32(7)...), nil},
		{"headers with end", hdr(1, 1, 1, '{', '}'), nil},
		{"data with end and body", hdr(2, 1, 1, 'x'), nil},
		{"ping zero stream", hdr(6, 0, 0, 1, 2, 3, 4, 5, 6, 7, 8), nil},
		{"pong on stream", hdr(7, 1, 0, 1, 2, 3, 4, 5, 6, 7, 8), ErrBadStreamID},
		{"end flag on window update", hdr(3, 1, 1, u32(1)...), ErrBadFlags},
		{"end flag on error", hdr(5, 1, 1, u32(1)...), ErrBadFlags},
		{"end flag on ping", hdr(6, 0, 1, 1, 2, 3, 4, 5, 6, 7, 8), ErrBadFlags},
		{"flag 0x80", hdr(2, 1, 0x80, 'x'), ErrBadFlags},
		{"error on even stream", hdr(5, 4, 0, u32(1)...), ErrBadStreamID},
		{"cancel stream 0", hdr(4, 0, 0), ErrBadStreamID},
		{"headers stream 0", hdr(1, 0, 0, '{'), ErrBadStreamID},
		{"kind 255", hdr(255, 1, 0, 'x'), ErrUnknownKind},
		{"error code 0", hdr(5, 0, 0, u32(0)...), ErrBadValue},
		{"error code 8", hdr(5, 0, 0, u32(8)...), ErrBadValue},
		{"error body 5 bytes", hdr(5, 0, 0, 0, 0, 0, 0, 1), ErrBadLength},
		{"window update 2^31", hdr(3, 1, 0, u32(1<<31)...), ErrBadValue},
		{"window update 0", hdr(3, 0, 0, u32(0)...), ErrBadValue},
		{"window update body 0", hdr(3, 0, 0), ErrBadLength},
		{"empty data no end", hdr(2, 1, 0), ErrEmptyData},
		{"empty data with end", hdr(2, 1, 1), nil},
		{"headers empty", hdr(1, 1, 0), ErrBadLength},
		{"nil", nil, ErrTruncated},
		{"body exactly cap", append(hdr(2, 1, 0), make([]byte, MaxBody)...), nil},
		{"body cap+1", append(hdr(2, 1, 0), make([]byte, MaxBody+1)...), ErrOversize},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := DecodeFrame(tt.frame)
			if !errors.Is(err, tt.want) || (tt.want == nil) != (err == nil) {
				t.Fatalf("got %v, want %v", err, tt.want)
			}
		})
	}
}

func TestAppendRefusesWhatDecodeRefuses(t *testing.T) {
	bad := []Frame{
		{Kind: KindData, StreamID: 2, Body: []byte("x")},
		{Kind: KindCancel, StreamID: 1, Flags: FlagEndStream},
		{Kind: KindError, StreamID: 0, Body: []byte{0, 0, 0, 9}},
		{Kind: KindData, StreamID: 1, Body: make([]byte, MaxBody+1)},
		{Kind: 0, StreamID: 1},
	}
	for i, f := range bad {
		if _, err := f.Append(nil); err == nil {
			t.Fatalf("case %d: encoded an invalid frame", i)
		}
	}
	buf := []byte("keep")
	out, err := Frame{Kind: KindCancel, StreamID: 3}.Append(buf)
	if err != nil || !bytes.HasPrefix(out, []byte("keep")) || len(out) != 4+HeaderLen {
		t.Fatalf("append must extend dst: %x %v", out, err)
	}
}

func TestErrClassNames(t *testing.T) {
	for want, err := range map[string]error{
		"truncated": ErrTruncated, "oversize": ErrOversize, "unknown_kind": ErrUnknownKind, "bad_flags": ErrBadFlags,
		"bad_stream_id": ErrBadStreamID, "bad_length": ErrBadLength, "bad_value": ErrBadValue, "empty_data": ErrEmptyData,
	} {
		if got := ErrClass(err); got != want {
			t.Errorf("ErrClass(%v) = %q, want %q", err, got, want)
		}
	}
	if ErrClass(errors.New("other")) != "" || ErrClass(nil) != "" {
		t.Error("unknown error must have an empty class")
	}
}

// FuzzDecodeFrame: the decoder never panics, never allocates more than the
// input, and whatever it accepts re-encodes to the same bytes.
func FuzzDecodeFrame(f *testing.F) {
	v := loadVec(f)
	for _, x := range v.V2.MuxFrames {
		f.Add(mustHex(f, x.Frame))
	}
	for _, x := range v.V2.MuxNegative {
		if x.Repeat == nil {
			f.Add(mustHex(f, x.Frame))
		}
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		fr, err := DecodeFrame(b)
		if err != nil {
			if ErrClass(err) == "" {
				t.Fatalf("decode error without a class: %v", err)
			}
			return
		}
		if len(fr.Body) > MaxBody {
			t.Fatal("body over cap accepted")
		}
		enc, err := fr.Append(nil)
		if err != nil || !bytes.Equal(enc, b) {
			t.Fatalf("round trip: %x -> %x, %v", b, enc, err)
		}
	})
}
