//go:build js && wasm && relayspike_testrole

// TEST ROLE ONLY: the server end of the handshakes, so the vectors (which need both ends) can be
// replayed inside the WebAssembly module. Left out of the device build (no build tag there).
package main

import (
	"bytes"
	"errors"
	"syscall/js"

	"github.com/hotkhwan/aiagent/internal/relaycrypto"
)

type serverPairing struct {
	srv *relaycrypto.Server
	p   *relaycrypto.ServerPairing
}

func init() {
	// newServer(staticPrivate, signingSeed, rand, allow...): rand is the server's whole random
	// stream (the pairing secret first when pairing is used, then the ephemeral key).
	api["newServer"] = func(args []js.Value) (any, error) {
		b, err := bytesArgs(args, len(args))
		if err != nil {
			return nil, err
		}
		if len(b) < 3 {
			return nil, errors.New("newServer: need key, seed and rand")
		}
		id, err := relaycrypto.NewServerIdentity(b[0], b[1])
		if err != nil {
			return nil, err
		}
		srv := relaycrypto.NewServer(id, relaycrypto.Options{Rand: bytes.NewReader(b[2])})
		for _, pub := range b[3:] {
			if _, err := srv.AllowDevice(pub); err != nil {
				return nil, err
			}
		}
		return map[string]any{"server": put(srv), "serverId": id.ServerID()}, nil
	}
	api["openPairing"] = func(args []js.Value) (any, error) {
		srv, err := get[*relaycrypto.Server](arg(args, 0))
		if err != nil {
			return nil, err
		}
		t, err := srv.OpenPairing()
		if err != nil {
			return nil, err
		}
		return fromBytes(t.Secret), nil
	}
	api["acceptPairing"] = func(args []js.Value) (any, error) {
		srv, err := get[*relaycrypto.Server](arg(args, 0))
		if err != nil {
			return nil, err
		}
		m1, err := toBytes(arg(args, 1))
		if err != nil {
			return nil, err
		}
		m2, p, err := srv.AcceptPairing(m1)
		if err != nil {
			return nil, err
		}
		return map[string]any{"pairing": put(&serverPairing{srv, p}), "message2": fromBytes(m2)}, nil
	}
	// completePairing(pairing, confirmFrame, sas): the device's confirmation frame, then the owner's code.
	api["completePairing"] = func(args []js.Value) (any, error) {
		sp, err := get[*serverPairing](arg(args, 0))
		if err != nil {
			return nil, err
		}
		frame, err := toBytes(arg(args, 1))
		if err != nil {
			return nil, err
		}
		if err := sp.p.Complete(frame); err != nil {
			return nil, err
		}
		s, err := sp.srv.Confirm(sp.p.DeviceHash(), arg(args, 2).String())
		if err != nil {
			return nil, err
		}
		return sessionValue(s), nil
	}
	api["acceptReconnect"] = func(args []js.Value) (any, error) {
		srv, err := get[*relaycrypto.Server](arg(args, 0))
		if err != nil {
			return nil, err
		}
		m1, err := toBytes(arg(args, 1))
		if err != nil {
			return nil, err
		}
		m2, s, err := srv.AcceptReconnect(m1)
		if err != nil {
			return nil, err
		}
		v := sessionValue(s)
		v["message2"] = fromBytes(m2)
		return v, nil
	}
}
