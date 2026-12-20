//go:build js && wasm

// Command w-a is candidate W-A of the V6 relay web spike (slice W1): the server's own Go code
// (internal/relaycrypto with flynn/noise, internal/relaymux frame codec) compiled to WebAssembly
// and exposed to JavaScript. SPIKE: not part of the aiagent binary (this file only builds with
// GOOS=js GOARCH=wasm, see build.sh) and not served by the app.
//
// The JavaScript side is relay.mjs. Every function takes and returns plain values: Uint8Array for
// bytes, a number for a handle (device, handshake, session). A refusal is returned as
// {err: "<class>", message: "..."}, never thrown, so no Go panic crosses into JavaScript.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"syscall/js"

	"github.com/hotkhwan/aiagent/internal/relaycrypto"
	"github.com/hotkhwan/aiagent/internal/relaymux"
)

// globalName is where the API object is published; relay.mjs takes it and deletes it.
const globalName = "__aiagentRelaySpikeWA"

const (
	hdrVersion  = 0x01
	hdrTypeData = 0x10
	tagLen      = 16
)

var dataAD = []byte{hdrVersion, hdrTypeData}

// handles maps the numbers JavaScript holds to Go values. JavaScript is single threaded and every
// call runs to completion on the event loop, so no lock is needed.
var (
	handles = map[int]any{}
	nextID  = 1
)

func put(v any) int {
	id := nextID
	nextID++
	handles[id] = v
	return id
}

func get[T any](v js.Value) (T, error) {
	var zero T
	if v.Type() != js.TypeNumber {
		return zero, errors.New("handle is not a number")
	}
	x, ok := handles[v.Int()].(T)
	if !ok {
		return zero, errors.New("unknown handle")
	}
	return x, nil
}

// classed is an error with the shared class label of docs/V6_VECTORS.md.
type classed struct {
	class string
	err   error
}

func (c classed) Error() string { return c.err.Error() }

func class(name string, err error) error { return classed{name, err} }

func classOf(err error) string {
	var c classed
	switch {
	case errors.As(err, &c):
		return c.class
	case errors.Is(err, relaycrypto.ErrHandshake), errors.Is(err, relaycrypto.ErrEarlyData):
		return "handshake"
	case errors.Is(err, relaycrypto.ErrNotAllowed):
		return "not_allowed"
	case errors.Is(err, relaycrypto.ErrFrameAuth):
		return "auth"
	case errors.Is(err, relaycrypto.ErrSessionClosed):
		return "session_closed"
	case errors.Is(err, relaycrypto.ErrFrameTooLarge):
		return "oversize"
	case errors.Is(err, relaycrypto.ErrServerIDMismatch):
		return "server_id_mismatch"
	case errors.Is(err, relaycrypto.ErrNoPairing):
		return "no_pairing"
	case errors.Is(err, relaycrypto.ErrSASMismatch):
		return "sas_mismatch"
	}
	if c := relaymux.ErrClass(err); c != "" {
		return c
	}
	return "error"
}

func toBytes(v js.Value) ([]byte, error) {
	if v.IsNull() || v.IsUndefined() {
		return nil, nil
	}
	if !v.InstanceOf(js.Global().Get("Uint8Array")) {
		return nil, errors.New("argument is not a Uint8Array")
	}
	b := make([]byte, v.Get("byteLength").Int())
	js.CopyBytesToGo(b, v)
	return b, nil
}

func fromBytes(b []byte) js.Value {
	out := js.Global().Get("Uint8Array").New(len(b))
	js.CopyBytesToJS(out, b)
	return out
}

// export wraps fn so that an error or a panic becomes {err, message}.
func export(fn func(args []js.Value) (any, error)) js.Func {
	return js.FuncOf(func(_ js.Value, args []js.Value) (out any) {
		defer func() {
			if r := recover(); r != nil {
				out = map[string]any{"err": "internal", "message": fmt.Sprint(r)}
			}
		}()
		v, err := fn(args)
		if err != nil {
			return map[string]any{"err": classOf(err), "message": err.Error()}
		}
		return v
	})
}

func arg(args []js.Value, i int) js.Value {
	if i < len(args) {
		return args[i]
	}
	return js.Undefined()
}

func bytesArgs(args []js.Value, n int) ([][]byte, error) {
	out := make([][]byte, n)
	for i := range out {
		b, err := toBytes(arg(args, i))
		if err != nil {
			return nil, err
		}
		out[i] = b
	}
	return out, nil
}

// session wraps a relaycrypto.Session with a closed flag this glue can read (the package keeps
// its own private). openData is the DATA wire receiver of docs/V6_VECTORS.md (the same checks
// relaymux.Conn makes before OpenAD): header, size, then the AEAD with the header as associated
// data. Any refusal closes the session.
type session struct {
	s      *relaycrypto.Session
	closed bool
}

func (x *session) close() {
	x.closed = true
	x.s.Close()
}

func (x *session) openData(wire []byte) ([]byte, error) {
	if x.closed {
		return nil, relaycrypto.ErrSessionClosed
	}
	reject := func(name string) ([]byte, error) {
		x.close()
		return nil, class(name, errors.New("relay: DATA frame refused: "+name))
	}
	if len(wire) < 2 {
		return reject("truncated")
	}
	if wire[0] != hdrVersion || wire[1] != hdrTypeData {
		return reject("header")
	}
	ct := wire[2:]
	if len(ct) < tagLen {
		return reject("truncated")
	}
	if len(ct) > relaycrypto.MaxFrameLen {
		return reject("oversize")
	}
	pt, err := x.s.OpenAD(wire[:2], ct)
	if err != nil {
		x.closed = true
	}
	return pt, err
}

func sessionValue(s *relaycrypto.Session) map[string]any {
	return map[string]any{"session": put(&session{s: s}), "handshakeHash": fromBytes(s.HandshakeHash()), "deviceHash": s.DeviceHash()}
}

func muxValue(f relaymux.Frame) map[string]any {
	return map[string]any{"kind": int(f.Kind), "streamId": float64(f.StreamID), "flags": int(f.Flags), "body": fromBytes(f.Body)}
}

// api is the exported function table. testRole (build tag relayspike_testrole) adds the server end.
var api = map[string]func(args []js.Value) (any, error){
	"publicKey": func(args []js.Value) (any, error) {
		b, err := bytesArgs(args, 1)
		if err != nil {
			return nil, err
		}
		k, err := relaycrypto.DeviceKeyFromPrivate(b[0])
		if err != nil {
			return nil, err
		}
		return fromBytes(k.Public), nil
	},
	"generateKey": func([]js.Value) (any, error) {
		k, err := relaycrypto.GenerateDeviceKey(nil)
		if err != nil {
			return nil, err
		}
		return map[string]any{"private": fromBytes(k.Private), "public": fromBytes(k.Public)}, nil
	},
	"serverId": func(args []js.Value) (any, error) {
		b, err := bytesArgs(args, 2)
		if err != nil {
			return nil, err
		}
		return relaycrypto.ServerID(b[0], b[1]), nil
	},
	"deviceHash": func(args []js.Value) (any, error) {
		b, err := bytesArgs(args, 1)
		if err != nil {
			return nil, err
		}
		return relaycrypto.DeviceHash(b[0]), nil
	},
	"prologue": func(args []js.Value) (any, error) {
		return fromBytes(relaycrypto.Prologue(arg(args, 0).String())), nil
	},
	// newDevice(staticPrivate, serverId, serverPublic, serverSigningPublic, testEphemeral|null).
	// testEphemeral exists ONLY to replay the fixed vectors; a real client passes null.
	"newDevice": func(args []js.Value) (any, error) {
		priv, err := toBytes(arg(args, 0))
		if err != nil {
			return nil, err
		}
		rest, err := bytesArgs(args[2:], 3)
		if err != nil {
			return nil, err
		}
		key, err := relaycrypto.DeviceKeyFromPrivate(priv)
		if err != nil {
			return nil, err
		}
		var rng io.Reader
		if rest[2] != nil {
			rng = bytes.NewReader(rest[2])
		}
		d, err := relaycrypto.NewDevice(key, arg(args, 1).String(), rest[0], rest[1], rng)
		if err != nil {
			return nil, err
		}
		return map[string]any{"device": put(d), "hash": d.Hash(), "publicKey": fromBytes(key.Public)}, nil
	},
	"startPairing": func(args []js.Value) (any, error) {
		d, err := get[*relaycrypto.Device](arg(args, 0))
		if err != nil {
			return nil, err
		}
		psk, err := toBytes(arg(args, 1))
		if err != nil {
			return nil, err
		}
		h, m1, err := d.StartPairing(psk)
		if err != nil {
			return nil, err
		}
		return map[string]any{"handshake": put(h), "message1": fromBytes(m1)}, nil
	},
	"startReconnect": func(args []js.Value) (any, error) {
		d, err := get[*relaycrypto.Device](arg(args, 0))
		if err != nil {
			return nil, err
		}
		h, m1, err := d.StartReconnect()
		if err != nil {
			return nil, err
		}
		return map[string]any{"handshake": put(h), "message1": fromBytes(m1)}, nil
	},
	// finish(handshake, message2): the handle is spent whatever the result.
	"finish": func(args []js.Value) (any, error) {
		m2, err := toBytes(arg(args, 1))
		if err != nil {
			return nil, err
		}
		id := arg(args, 0)
		if p, err := get[*relaycrypto.DevicePairing](id); err == nil {
			delete(handles, id.Int())
			s, sas, confirm, err := p.Finish(m2)
			if err != nil {
				return nil, err
			}
			v := sessionValue(s)
			v["sas"], v["confirmFrame"] = sas, fromBytes(confirm)
			return v, nil
		}
		r, err := get[*relaycrypto.DeviceReconnect](id)
		if err != nil {
			return nil, err
		}
		delete(handles, id.Int())
		s, err := r.Finish(m2)
		if err != nil {
			return nil, err
		}
		return sessionValue(s), nil
	},
	// seal(session, plaintext, ad|null) and open(session, frame, ad|null).
	"seal": func(args []js.Value) (any, error) {
		x, err := get[*session](arg(args, 0))
		if err != nil {
			return nil, err
		}
		b, err := bytesArgs(args[1:], 2)
		if err != nil {
			return nil, err
		}
		ct, err := x.s.SealAD(b[1], b[0])
		if err != nil {
			return nil, err
		}
		return fromBytes(ct), nil
	},
	"open": func(args []js.Value) (any, error) {
		x, err := get[*session](arg(args, 0))
		if err != nil {
			return nil, err
		}
		b, err := bytesArgs(args[1:], 2)
		if err != nil {
			return nil, err
		}
		pt, err := x.s.OpenAD(b[1], b[0])
		if err != nil {
			x.closed = true
			return nil, err
		}
		return fromBytes(pt), nil
	},
	"sealData": func(args []js.Value) (any, error) {
		x, err := get[*session](arg(args, 0))
		if err != nil {
			return nil, err
		}
		pt, err := toBytes(arg(args, 1))
		if err != nil {
			return nil, err
		}
		ct, err := x.s.SealAD(dataAD, pt)
		if err != nil {
			return nil, err
		}
		return fromBytes(append(bytes.Clone(dataAD), ct...)), nil
	},
	"openData": func(args []js.Value) (any, error) {
		x, err := get[*session](arg(args, 0))
		if err != nil {
			return nil, err
		}
		wire, err := toBytes(arg(args, 1))
		if err != nil {
			return nil, err
		}
		pt, err := x.openData(wire)
		if err != nil {
			return nil, err
		}
		return fromBytes(pt), nil
	},
	"closeSession": func(args []js.Value) (any, error) {
		x, err := get[*session](arg(args, 0))
		if err != nil {
			return nil, err
		}
		x.close()
		delete(handles, arg(args, 0).Int())
		return nil, nil
	},
	"muxDecode": func(args []js.Value) (any, error) {
		b, err := toBytes(arg(args, 0))
		if err != nil {
			return nil, err
		}
		f, err := relaymux.DecodeFrame(b)
		if err != nil {
			return nil, err
		}
		return muxValue(f), nil
	},
	// muxEncode(kind, streamId, flags, body)
	"muxEncode": func(args []js.Value) (any, error) {
		body, err := toBytes(arg(args, 3))
		if err != nil {
			return nil, err
		}
		id := arg(args, 1).Float()
		if id < 0 || id > 0xffffffff || id != float64(uint32(id)) {
			return nil, relaymux.ErrBadStreamID
		}
		out, err := relaymux.Frame{Kind: relaymux.Kind(arg(args, 0).Int()), StreamID: uint32(id), Flags: byte(arg(args, 2).Int()), Body: body}.Append(nil)
		if err != nil {
			return nil, err
		}
		return fromBytes(out), nil
	},
	"limits": func([]js.Value) (any, error) {
		return map[string]any{
			"version": hdrVersion, "typeData": hdrTypeData, "dataAD": fromBytes(dataAD),
			"muxHeaderLen": relaymux.HeaderLen, "maxMuxBody": relaymux.MaxBody,
			"maxCiphertext": relaycrypto.MaxFrameLen, "tagLen": tagLen,
		}, nil
	},
}

func main() {
	obj := js.Global().Get("Object").New()
	for name, fn := range api {
		obj.Set(name, export(fn))
	}
	js.Global().Set(globalName, obj)
	select {} // stay alive: the exported functions are called from JavaScript
}
