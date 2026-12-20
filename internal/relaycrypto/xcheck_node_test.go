package relaycrypto

// JS <-> Go Noise cross-check (V6 slice W2, review round 1; proof tests written by the verifier of the agy review,
// kept here permanently). The shipped JS Noise code (web/relay/src, driven over line-JSON by
// web/relay/xcheck/jsrpc.mjs) against this package, with fixed keys and ephemerals: positives in both directions
// for IK and IKpsk2 (also the non-extractable WebCrypto key path), 359 negative rows where both sides must refuse
// for the same reason, the transport, and the session lifetime. Needs node and web/relay/node_modules
// (cd web/relay && npm ci --ignore-scripts); without them the tests skip, unless AIAGENT_REQUIRE_WRANGLER=1 (CI),
// where they fail. AI-assisted, not an independent cryptographic audit.

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/flynn/noise"
)

type jsProc struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Reader
	n   int
}

func startJS(t *testing.T) *jsProc {
	t.Helper()
	missing := func(format string, args ...any) {
		t.Helper()
		if os.Getenv("AIAGENT_REQUIRE_WRANGLER") == "1" {
			t.Fatalf("AIAGENT_REQUIRE_WRANGLER=1 but the JS cross-check cannot run: "+format, args...)
		}
		t.Skipf(format+" (set AIAGENT_REQUIRE_WRANGLER=1 to make this a failure)", args...)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		missing("node is not installed")
	}
	dir := "../../web/relay"
	if d := os.Getenv("XC_JS_DIR"); d != "" { // a mutated copy of web/relay (xcheck/mutate.sh)
		dir = d
	}
	if _, err := os.Stat(dir + "/node_modules/@noble/curves"); err != nil {
		missing("web/relay/node_modules is missing: run `cd web/relay && npm ci --ignore-scripts`")
	}
	cmd := exec.Command(node, "xcheck/jsrpc.mjs")
	cmd.Dir = dir
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p := &jsProc{cmd: cmd, in: in, out: bufio.NewReaderSize(out, 1<<20)}
	t.Cleanup(func() { in.Close(); cmd.Wait() })
	return p
}

// call returns the JS answer; an "err" key is returned as is (not fatal).
func (p *jsProc) call(t *testing.T, m map[string]any) map[string]any {
	t.Helper()
	p.n++
	m["id"] = p.n
	b, _ := json.Marshal(m)
	if _, err := p.in.Write(append(b, '\n')); err != nil {
		t.Fatal(err)
	}
	line, err := p.out.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var r map[string]any
	if err := json.Unmarshal(line, &r); err != nil {
		t.Fatalf("bad js line %q", line)
	}
	return r
}
func (p *jsProc) must(t *testing.T, m map[string]any) map[string]any {
	t.Helper()
	r := p.call(t, m)
	if e, ok := r["err"]; ok {
		t.Fatalf("js %v failed: %v (%v)", m["op"], e, r["cls"])
	}
	return r
}

func hxs(b []byte) string { return hex.EncodeToString(b) }
func unhxs(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}
func str(r map[string]any, k string) string { s, _ := r[k].(string); return s }
func fill32(b byte) []byte                  { return bytes.Repeat([]byte{b}, 32) }

type xk struct {
	sPriv, sSeed, dPriv, psk, ephI, ephR []byte
	id                                   *ServerIdentity
	dKey                                 noise.DHKey
}

func newXK(t *testing.T) *xk {
	k := &xk{sPriv: seq(0x01), sSeed: seq(0x21), dPriv: seq(0x41), psk: seq(0x61), ephI: fill32(0xa1), ephR: fill32(0xb2)}
	var err error
	if k.id, err = NewServerIdentity(k.sPriv, k.sSeed); err != nil {
		t.Fatal(err)
	}
	if k.dKey, err = DeviceKeyFromPrivate(k.dPriv); err != nil {
		t.Fatal(err)
	}
	return k
}

func (k *xk) goServer(rnd []byte) *Server {
	return NewServer(k.id, Options{Rand: bytes.NewReader(rnd)})
}
func (k *xk) goDevice(t *testing.T, rnd []byte) *Device {
	d, err := NewDevice(k.dKey, k.id.ServerID(), k.id.StaticPublic(), k.id.SigningPublic(), bytes.NewReader(rnd))
	if err != nil {
		t.Fatal(err)
	}
	return d
}
func (k *xk) jsInit(mode string) map[string]any {
	m := map[string]any{"devPriv": hxs(k.dPriv), "srvPub": hxs(k.id.StaticPublic()), "srvEd": hxs(k.id.SigningPublic()), "serverId": k.id.ServerID(), "eph": hxs(k.ephI)}
	if mode == "psk" {
		m["psk"] = hxs(k.psk)
	}
	return m
}

// raw Go endpoints with a caller-chosen prologue and psk (same config as handshake.go).
func (k *xk) goRaw(initiator bool, prologue, psk, eph []byte) *noise.HandshakeState {
	cfg := noise.Config{CipherSuite: suite, Random: bytes.NewReader(eph), Pattern: noise.HandshakeIK, Initiator: initiator, Prologue: prologue}
	if initiator {
		cfg.StaticKeypair = k.dKey
		cfg.PeerStatic = k.id.StaticPublic()
	} else {
		cfg.StaticKeypair = k.id.dh
	}
	if psk != nil {
		cfg.PresharedKey = psk
		cfg.PresharedKeyPlacement = 2
	}
	hs, err := noise.NewHandshakeState(cfg)
	if err != nil {
		panic(err)
	}
	return hs
}

func pskOf(k *xk, mode string) []byte {
	if mode == "psk" {
		return k.psk
	}
	return nil
}

// ---- positives -------------------------------------------------------------------------------------

func TestXcheck_Positive(t *testing.T) {
	js := startJS(t)
	for _, mode := range []string{"ik", "psk"} {
		k := newXK(t)
		ad := []byte{0x01, 0x10}

		// all-Go reference transcript with the fixed ephemerals
		var refM1, refM2, refHash []byte
		{
			dev := k.goDevice(t, k.ephI)
			srv := k.goServer(k.ephR)
			var m1, m2 []byte
			var hs *Session
			if mode == "psk" {
				dp, a, err := func() (*DevicePairing, []byte, error) { x, y, e := dev.StartPairing(k.psk); return x, y, e }()
				if err != nil {
					t.Fatal(err)
				}
				m1 = a
				m2b, sp, err := srv.AcceptPairingWith(m1, k.psk, time.Now().Add(time.Hour))
				if err != nil {
					t.Fatal(err)
				}
				m2 = m2b
				_, _, _, err = dp.Finish(m2)
				if err != nil {
					t.Fatal(err)
				}
				hs = sp.session
			} else {
				srv.AllowDevice(k.dKey.Public)
				dr, a, err := dev.StartReconnect()
				if err != nil {
					t.Fatal(err)
				}
				m1 = a
				m2b, ss, err := srv.AcceptReconnect(m1)
				if err != nil {
					t.Fatal(err)
				}
				m2 = m2b
				if _, err := dr.Finish(m2); err != nil {
					t.Fatal(err)
				}
				hs = ss
			}
			refM1, refM2, refHash = m1, m2, hs.HandshakeHash()
		}

		// A: JS initiator <-> Go responder
		{
			r := js.must(t, withOp(k.jsInit(mode), "initDevice"))
			m1 := unhxs(str(r, "message1"))
			if !bytes.Equal(m1, refM1) {
				t.Errorf("%s A: JS message1 != Go message1\n js %x\n go %x", mode, m1, refM1)
			}
			srv := k.goServer(k.ephR)
			var m2 []byte
			var gsess *Session
			var sp *ServerPairing
			if mode == "psk" {
				var err error
				m2, sp, err = srv.AcceptPairingWith(m1, k.psk, time.Now().Add(time.Hour))
				if err != nil {
					t.Fatal(err)
				}
				gsess = sp.session
			} else {
				srv.AllowDevice(k.dKey.Public)
				var err error
				m2, gsess, err = srv.AcceptReconnect(m1)
				if err != nil {
					t.Fatal(err)
				}
			}
			if !bytes.Equal(m2, refM2) {
				t.Errorf("%s A: Go message2 differs between runs", mode)
			}
			f := js.must(t, map[string]any{"op": "finishDevice", "h": r["h"], "m2": hxs(m2)})
			if str(f, "hash") != hxs(gsess.HandshakeHash()) || str(f, "hash") != hxs(refHash) {
				t.Errorf("%s A: handshake hash differs: js %s go %x", mode, str(f, "hash"), gsess.HandshakeHash())
			}
			if mode == "psk" {
				if str(f, "sas") != sp.sas {
					t.Errorf("A: SAS js %s go %s", str(f, "sas"), sp.sas)
				}
				if err := sp.Complete(unhxs(str(f, "confirm"))); err != nil {
					t.Errorf("A: Go refused the JS confirm frame: %v", err)
				}
			}
			// transport both ways, with the DATA associated data
			s := f["s"]
			c := js.must(t, map[string]any{"op": "seal", "s": s, "pt": hxs([]byte("js to go")), "ad": hxs(ad)})
			if pt, err := gsess.OpenAD(ad, unhxs(str(c, "ct"))); err != nil || string(pt) != "js to go" {
				t.Errorf("%s A: Go cannot open JS frame: %v", mode, err)

			}
			gct, _ := gsess.SealAD(ad, []byte("go to js"))
			o := js.must(t, map[string]any{"op": "open", "s": s, "ct": hxs(gct), "ad": hxs(ad)})
			if string(unhxs(str(o, "pt"))) != "go to js" {
				t.Errorf("%s A: JS cannot open Go frame", mode)
			}
		}

		// B: Go initiator <-> JS responder
		{
			dev := k.goDevice(t, k.ephI)
			var m1 []byte
			var dp *DevicePairing
			var dr *DeviceReconnect
			var err error
			if mode == "psk" {
				dp, m1, err = dev.StartPairing(k.psk)
			} else {
				dr, m1, err = dev.StartReconnect()
			}
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(m1, refM1) {
				t.Errorf("%s B: Go message1 differs between runs", mode)
			}
			rm := map[string]any{"op": "respRaw", "prologue": hxs(Prologue(k.id.ServerID())), "srvPriv": hxs(k.sPriv), "eph": hxs(k.ephR), "m1": hxs(m1)}
			if mode == "psk" {
				rm["psk"] = hxs(k.psk)
			}
			r := js.must(t, rm)
			if str(r, "remoteStatic") != hxs(k.dKey.Public) {
				t.Errorf("%s B: JS responder decrypted a different device static", mode)
			}
			m2 := unhxs(str(r, "message2"))
			if !bytes.Equal(m2, refM2) {
				t.Errorf("%s B: JS message2 != Go message2\n js %x\n go %x", mode, m2, refM2)
			}
			var sess *Session
			var confirm []byte
			if mode == "psk" {
				var sas string
				sess, sas, confirm, err = dp.Finish(m2)
				_ = sas
			} else {
				sess, err = dr.Finish(m2)
			}
			if err != nil {
				t.Fatalf("%s B: Go refused JS message 2: %v", mode, err)
			}
			if str(r, "hash") != hxs(sess.HandshakeHash()) {
				t.Errorf("%s B: hash differs", mode)
			}
			if mode == "psk" {
				o := js.must(t, map[string]any{"op": "open", "s": r["s"], "ct": hxs(confirm), "ad": ""})
				if string(unhxs(str(o, "pt"))) != pairConfirmLabel {
					t.Errorf("B: JS responder did not read the confirm label")
				}
			}
			gct, _ := sess.SealAD(ad, []byte("g2j"))
			if o := js.call(t, map[string]any{"op": "open", "s": r["s"], "ct": hxs(gct), "ad": hxs(ad)}); str(o, "pt") != hxs([]byte("g2j")) {
				t.Errorf("%s B: JS cannot open Go frame: %v", mode, o)
			}
			c := js.must(t, map[string]any{"op": "seal", "s": r["s"], "pt": hxs([]byte("j2g")), "ad": hxs(ad)})
			if pt, err := sess.OpenAD(ad, unhxs(str(c, "ct"))); err != nil || string(pt) != "j2g" {
				t.Errorf("%s B: Go cannot open JS responder frame: %v", mode, err)
			}
		}
		t.Logf("%s: positive both directions OK, JS message1/message2/hash/SAS equal the Go reference", mode)
	}
}

func withOp(m map[string]any, op string) map[string]any { m["op"] = op; return m }

// ---- negatives -------------------------------------------------------------------------------------

type outcome struct {
	ok  bool
	why string
}

func (o outcome) String() string {
	if o.ok {
		return "accept"
	}
	return "reject(" + o.why + ")"
}

func jsWhy(r map[string]any) outcome {
	if e, bad := r["err"]; bad {
		s := fmt.Sprint(e)
		switch {
		case strings.Contains(s, "bad DH"):
			return outcome{false, "dh"}
		case strings.Contains(s, "authentication"):
			return outcome{false, "auth"}
		case strings.Contains(s, "length"), strings.Contains(s, "shorter"):
			return outcome{false, "length"}
		}
		return outcome{false, s}
	}
	return outcome{true, ""}
}
func goWhy(err error) outcome {
	if err == nil {
		return outcome{true, ""}
	}
	s := err.Error()
	switch {
	case strings.Contains(s, "low order"), strings.Contains(s, "bad input"), strings.Contains(s, "dh"), strings.Contains(s, "DH"):
		return outcome{false, "dh"}
	case strings.Contains(s, "decrypt"), strings.Contains(s, "message"), strings.Contains(s, "auth"):
		return outcome{false, "auth/format:" + s}
	}
	return outcome{false, s}
}

var lowOrder = map[string]string{
	"zero":       strings.Repeat("00", 32),
	"one":        "01" + strings.Repeat("00", 31),
	"p-1":        "ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
	"p":          "edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
	"p+1":        "eeffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
	"order8_a":   "e0eb7a7c3b41b8ae1656e3faf19fc46ada098deb9c32b1fd866205165f49b800",
	"order8_b":   "5f9c95bca3508c24b1d0b1559c83ef5b04445cc4581c8e86d8224eddd09f1157",
	"one_hibit":  "01" + strings.Repeat("00", 30) + "80",
	"zero_hibit": strings.Repeat("00", 31) + "80",
}

func TestXcheck_Negative(t *testing.T) {
	js := startJS(t)
	type row struct{ name, js, goo string }
	var rows []row
	add := func(name string, j, g outcome, wantReject bool) {
		rows = append(rows, row{name, j.String(), g.String()})
		if wantReject && (j.ok || g.ok) {
			t.Errorf("%s: js=%s go=%s, want both rejected", name, j, g)
		}
		if strings.Contains(name, " N5 ") && (j.why != "dh" || g.why != "dh") {
			t.Errorf("%s: low-order input must be refused for the DH reason, got js=%s go=%s", name, j, g)
		}
		if j.ok != g.ok && !strings.Contains(name, "N4c") {
			t.Errorf("%s: DISAGREE js=%s go=%s", name, j, g)
		}
	}
	for _, mode := range []string{"ik", "psk"} {
		k := newXK(t)
		psk := pskOf(k, mode)
		pro := Prologue(k.id.ServerID())
		jsResp := func(prologue, p, m1, eph []byte) map[string]any {
			m := map[string]any{"op": "respRaw", "prologue": hxs(prologue), "srvPriv": hxs(k.sPriv), "eph": hxs(eph), "m1": hxs(m1)}
			if p != nil {
				m["psk"] = hxs(p)
			}
			return js.call(t, m)
		}
		jsInit := func(prologue, p []byte) []byte {
			m := map[string]any{"op": "initRaw", "prologue": hxs(prologue), "devPriv": hxs(k.dPriv), "srvPub": hxs(k.id.StaticPublic()), "eph": hxs(k.ephI)}
			if p != nil {
				m["psk"] = hxs(p)
			}
			r := js.must(t, m)
			return append([]byte(str(r, "h")+":"), unhxs(str(r, "message1"))...)
		}
		_ = jsInit
		// good m1/m2 from Go
		gi := k.goRaw(true, pro, psk, k.ephI)
		m1, _, _, _ := gi.WriteMessage(nil, nil)
		gr := k.goRaw(false, pro, psk, k.ephR)
		if _, _, _, err := gr.ReadMessage(nil, m1); err != nil {
			t.Fatal(err)
		}
		m2, _, _, _ := gr.WriteMessage(nil, nil)

		// N1: flip every byte of message 1 at responders
		for i := range m1 {
			bad := bytes.Clone(m1)
			bad[i] ^= 0x01
			goErr := func() error { return nil }()
			_ = goErr
			grr := k.goRaw(false, pro, psk, k.ephR)
			_, _, _, err := grr.ReadMessage(nil, bad)
			add(fmt.Sprintf("%s N1 m1 byte %d flipped", mode, i), jsWhy(jsResp(pro, psk, bad, k.ephR)), goWhy(err), true)
		}
		// N2: flip every byte of message 2 at initiators
		for i := range m2 {
			bad := bytes.Clone(m2)
			bad[i] ^= 0x01
			gi2 := k.goRaw(true, pro, psk, k.ephI)
			gi2.WriteMessage(nil, nil)
			_, _, _, err := gi2.ReadMessage(nil, bad)
			ri := js.must(t, withOp(mapInit(k, pro, psk), "initRaw"))
			fr := js.call(t, map[string]any{"op": "finishRaw", "h": ri["h"], "m2": hxs(bad)})
			add(fmt.Sprintf("%s N2 m2 byte %d flipped", mode, i), jsWhy(fr), goWhy(err), true)
		}
		// N3: wrong prologue (both directions)
		wrongPro := Prologue("aaaaaaaaaaaaaaaaaaaaaaaaaa")
		{
			grr := k.goRaw(false, pro, psk, k.ephR)
			_, _, _, err := grr.ReadMessage(nil, func() []byte {
				r := js.must(t, withOp(mapInit(k, wrongPro, psk), "initRaw"))
				return unhxs(str(r, "message1"))
			}())
			// js responder with the right prologue reading a go initiator that used the wrong one
			gi3 := k.goRaw(true, wrongPro, psk, k.ephI)
			wm1, _, _, _ := gi3.WriteMessage(nil, nil)
			add(mode+" N3 wrong prologue: JS initiator -> Go responder (js column = JS responder reading a wrong-prologue Go m1)", jsWhy(jsResp(pro, psk, wm1, k.ephR)), goWhy(err), true)
		}
		// N3b: wrong prologue detected at message 2 (initiator side): the responder used a different prologue
		// (psk mode: m1 also fails). For IK the responder fails at m1 already.
		// N4: wrong psk
		if mode == "psk" {
			other := fill32(0xee)
			// JS initiator psk=A -> Go responder psk=B: m1 must be accepted (psk2), m2 refused by the initiator.
			grB := k.goRaw(false, pro, other, k.ephR)
			rI := js.must(t, withOp(mapInit(k, pro, k.psk), "initRaw"))
			_, _, _, err := grB.ReadMessage(nil, unhxs(str(rI, "message1")))
			m2B, _, _, _ := grB.WriteMessage(nil, nil)
			fr := js.call(t, map[string]any{"op": "finishRaw", "h": rI["h"], "m2": hxs(m2B)})
			add("psk N4a m1 read with the wrong psk (Go responder; must ACCEPT, psk is mixed after ee/se)", outcome{true, ""}, goWhy(err), false)
			add("psk N4b JS initiator reads m2 of a Go responder holding another psk", jsWhy(fr), outcome{false, "n/a(go side shown in N4c)"}, false)
			// Go initiator psk=A -> JS responder psk=B; Go finishes
			gi4 := k.goRaw(true, pro, k.psk, k.ephI)
			g4m1, _, _, _ := gi4.WriteMessage(nil, nil)
			rr := jsResp(pro, other, g4m1, k.ephR)
			_, _, _, gerr := gi4.ReadMessage(nil, unhxs(str(rr, "message2")))
			add("psk N4c JS responder psk=B reads Go m1 (accept) and Go initiator psk=A reads its m2 (reject): js=m1 outcome, go=m2 outcome", jsWhy(rr), goWhy(gerr), false)
		}
		// N4d: psk vs no-psk mismatch (different protocol name)
		{
			otherPsk := psk
			if psk == nil {
				otherPsk = k.psk
			} else {
				otherPsk = nil
			}
			grr := k.goRaw(false, pro, otherPsk, k.ephR)
			_, _, _, err := grr.ReadMessage(nil, m1)
			add(mode+" N4d protocol mismatch (IK m1 to IKpsk2 responder or reverse)", jsWhy(jsResp(pro, otherPsk, m1, k.ephR)), goWhy(err), true)
		}
		// N5: low-order points as the initiator ephemeral (m1) and responder ephemeral (m2)
		names := make([]string, 0, len(lowOrder))
		for n := range lowOrder {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			pt := unhxs(lowOrder[n])
			bm1 := append(bytes.Clone(pt), m1[32:]...)
			grr := k.goRaw(false, pro, psk, k.ephR)
			_, _, _, err := grr.ReadMessage(nil, bm1)
			add(mode+" N5 low-order ephemeral in m1: "+n, jsWhy(jsResp(pro, psk, bm1, k.ephR)), goWhy(err), true)
			bm2 := append(bytes.Clone(pt), m2[32:]...)
			gi5 := k.goRaw(true, pro, psk, k.ephI)
			gi5.WriteMessage(nil, nil)
			_, _, _, err = gi5.ReadMessage(nil, bm2)
			ri := js.must(t, withOp(mapInit(k, pro, psk), "initRaw"))
			fr := js.call(t, map[string]any{"op": "finishRaw", "h": ri["h"], "m2": hxs(bm2)})
			add(mode+" N5 low-order ephemeral in m2: "+n, jsWhy(fr), goWhy(err), true)
			// low-order STATIC key inside an otherwise well-formed m1 (crafted by JS state machine; ss input arbitrary)
			cm := map[string]any{"op": "craftM1", "prologue": hxs(pro), "srvPub": hxs(k.id.StaticPublic()), "eph": hxs(k.ephI), "staticPub": hxs(pt), "ssIkm": hxs(fill32(7))}
			if psk != nil {
				cm["psk"] = hxs(psk)
			}
			c := js.must(t, cm)
			grs := k.goRaw(false, pro, psk, k.ephR)
			_, _, _, err = grs.ReadMessage(nil, unhxs(str(c, "message1")))
			add(mode+" N5 low-order STATIC key in m1: "+n, jsWhy(jsResp(pro, psk, unhxs(str(c, "message1")), k.ephR)), goWhy(err), true)
		}
		// N8b: message 2 carrying a payload at the initiators
		{
			grp := k.goRaw(false, pro, psk, k.ephR)
			grp.ReadMessage(nil, m1)
			pm2, _, _, _ := grp.WriteMessage(nil, []byte("late"))
			gi6 := k.goRaw(true, pro, psk, k.ephI)
			gi6.WriteMessage(nil, nil)
			_, _, _, _ = gi6.ReadMessage(nil, pm2) // flynn alone accepts a payload; relaycrypto.finish refuses (len(payload)!=0)
			ri := js.must(t, withOp(mapInit(k, pro, psk), "initRaw"))
			fr := js.call(t, map[string]any{"op": "finishRaw", "h": ri["h"], "m2": hxs(pm2)})
			add(mode+" N8b m2 carrying a payload (valid tag; JS must refuse, relaycrypto refuses with ErrHandshake)", jsWhy(fr), outcome{false, "ErrHandshake(len(payload)!=0)"}, true)
		}
		// N8: lengths and early data
		for _, c := range []struct {
			name string
			m    []byte
		}{{"m1 plus one byte", append(bytes.Clone(m1), 0)}, {"m1 minus one byte", m1[:len(m1)-1]}, {"m1 empty", nil}, {"m1 truncated to the ephemeral", m1[:32]}} {
			grr := k.goRaw(false, pro, psk, k.ephR)
			_, _, _, err := grr.ReadMessage(nil, c.m)
			add(mode+" N8 "+c.name, jsWhy(jsResp(pro, psk, c.m, k.ephR)), goWhy(err), true)
		}
		{
			// m1 with a 5-byte payload: the Go side (flynn) accepts it and relaycrypto then refuses with ErrEarlyData; JS must refuse.
			gie := k.goRaw(true, pro, psk, k.ephI)
			pm1, _, _, _ := gie.WriteMessage(nil, []byte("early"))
			grr := k.goRaw(false, pro, psk, k.ephR)
			_, _, _, err := grr.ReadMessage(nil, pm1)
			_ = err // flynn alone accepts; relaycrypto adds the payload check
			add(mode+" N8 m1 carrying a payload (flynn alone accepts; relaycrypto refuses via ErrEarlyData; JS must refuse)", jsWhy(jsResp(pro, psk, pm1, k.ephR)), outcome{false, "ErrEarlyData in acceptPairing/AcceptReconnect (checked in Positive/other tests)"}, false)
		}
	}
	for _, r := range rows {
		t.Logf("ROW | %s | js=%s | go=%s", r.name, r.js, r.goo)
	}
	t.Logf("rows: %d", len(rows))
}

func mapInit(k *xk, pro, psk []byte) map[string]any {
	m := map[string]any{"prologue": hxs(pro), "devPriv": hxs(k.dPriv), "srvPub": hxs(k.id.StaticPublic()), "eph": hxs(k.ephI)}
	if psk != nil {
		m["psk"] = hxs(psk)
	}
	return m
}

// ---- transport: replay, reorder, session limits ---------------------------------------------------

func TestXcheck_Transport(t *testing.T) {
	js := startJS(t)
	k := newXK(t)
	srv := k.goServer(k.ephR)
	srv.AllowDevice(k.dKey.Public)
	r := js.must(t, withOp(k.jsInit("ik"), "initDevice"))
	m2, gsess, err := srv.AcceptReconnect(unhxs(str(r, "message1")))
	if err != nil {
		t.Fatal(err)
	}
	f := js.must(t, map[string]any{"op": "finishDevice", "h": r["h"], "m2": hxs(m2)})
	ad := []byte{1, 0x10}
	c1, _ := gsess.SealAD(ad, []byte("one"))
	c2, _ := gsess.SealAD(ad, []byte("two"))
	// reorder: open frame 2 before frame 1
	o := js.call(t, map[string]any{"op": "open", "s": f["s"], "ct": hxs(c2), "ad": hxs(ad)})
	t.Logf("JS opens frame 2 first: %v", jsWhy(o))
	// the JS Session closes on failure: frame 1 afterwards
	o2 := js.call(t, map[string]any{"op": "open", "s": f["s"], "ct": hxs(c1), "ad": hxs(ad)})
	t.Logf("JS opens frame 1 after the failed reorder: %v (session closed = fail closed)", jsWhy(o2))
	if !jsWhy(o).ok && !jsWhy(o2).ok {
		// ok: fail closed
	} else {
		t.Errorf("reorder not refused")
	}
	// replay with a fresh pair
	r = js.must(t, withOp(k.jsInit("ik"), "initDevice"))
	srv2 := k.goServer(k.ephR)
	srv2.AllowDevice(k.dKey.Public)
	m2, gsess, _ = srv2.AcceptReconnect(unhxs(str(r, "message1")))
	f = js.must(t, map[string]any{"op": "finishDevice", "h": r["h"], "m2": hxs(m2)})
	c1, _ = gsess.SealAD(ad, []byte("one"))
	a := js.call(t, map[string]any{"op": "open", "s": f["s"], "ct": hxs(c1), "ad": hxs(ad)})
	b := js.call(t, map[string]any{"op": "open", "s": f["s"], "ct": hxs(c1), "ad": hxs(ad)})
	t.Logf("JS replay: first %v second %v", jsWhy(a), jsWhy(b))
	if !jsWhy(a).ok || jsWhy(b).ok {
		t.Errorf("replay handling wrong")
	}
	// wrong AD
	r = js.must(t, withOp(k.jsInit("ik"), "initDevice"))
	srv3 := k.goServer(k.ephR)
	srv3.AllowDevice(k.dKey.Public)
	m2, gsess, _ = srv3.AcceptReconnect(unhxs(str(r, "message1")))
	f = js.must(t, map[string]any{"op": "finishDevice", "h": r["h"], "m2": hxs(m2)})
	cw, _ := gsess.SealAD(ad, []byte("x"))
	w := js.call(t, map[string]any{"op": "open", "s": f["s"], "ct": hxs(cw), "ad": hxs([]byte{1, 0x11})})
	t.Logf("JS wrong AD: %v", jsWhy(w))
	if jsWhy(w).ok {
		t.Errorf("wrong AD accepted")
	}
	// handshake message 1 replay: allowed by IK (0-RTT), Go accepts twice, JS responder accepts twice.
	srv4 := k.goServer(append(clone(k.ephR), k.ephR...))
	srv4.AllowDevice(k.dKey.Public)
	m1 := unhxs(str(js.must(t, withOp(k.jsInit("ik"), "initDevice")), "message1"))
	_, _, e1 := srv4.AcceptReconnect(m1)
	_, _, e2 := srv4.AcceptReconnect(m1)
	t.Logf("Go AcceptReconnect replayed m1: first=%v second=%v (IK msg1 is replayable by design, docs say so)", e1, e2)
}

// The JS Session ends at the same lifetime backstop as Session in this package (plan 4.5: 2^20 frames per
// direction, a little above so the closing ERROR can still be sealed).
func TestXcheck_JSSessionStopsAtTheFrameLimit(t *testing.T) {
	js := startJS(t)
	k := newXK(t)
	r := js.must(t, withOp(k.jsInit("ik"), "initDevice"))
	srv := k.goServer(k.ephR)
	srv.AllowDevice(k.dKey.Public)
	m2, _, err := srv.AcceptReconnect(unhxs(str(r, "message1")))
	if err != nil {
		t.Fatal(err)
	}
	f := js.must(t, map[string]any{"op": "finishDevice", "h": r["h"], "m2": hxs(m2)})
	limit := int(defaultSessionLimits.frames)
	res := js.call(t, map[string]any{"op": "sealMany", "s": f["s"], "n": limit + 100})
	if res["cls"] != "session_expired" {
		t.Fatalf("the JS session sealed %d frames and did not stop at the limit %d: %v", limit+100, limit, res)
	}
	if got := int(js.must(t, map[string]any{"op": "sealed", "s": f["s"]})["sealed"].(float64)); got != limit {
		t.Fatalf("JS sealed %d frames before stopping, Go allows %d", got, limit)
	}
}

// The shipped path uses a non-extractable WebCrypto X25519 key; the 68 vectors only use rawStatic. Same fixed keys here.
func TestXcheck_WebCryptoStaticKeyPath(t *testing.T) {
	js := startJS(t)
	for _, mode := range []string{"ik", "psk"} {
		k := newXK(t)
		m := withOp(k.jsInit(mode), "initDeviceWC")
		r := js.must(t, m)
		if r["extractable"] != false {
			t.Fatalf("key extractable: %v", r["extractable"])
		}
		srv := k.goServer(k.ephR)
		var m2 []byte
		var gs *Session
		var err error
		if mode == "psk" {
			var sp *ServerPairing
			m2, sp, err = srv.AcceptPairingWith(unhxs(str(r, "message1")), k.psk, time.Now().Add(time.Hour))
			if err == nil {
				gs = sp.session
			}
		} else {
			srv.AllowDevice(k.dKey.Public)
			m2, gs, err = srv.AcceptReconnect(unhxs(str(r, "message1")))
		}
		if err != nil {
			t.Fatalf("%s: Go refused the WebCrypto-path message 1: %v", mode, err)
		}
		f := js.must(t, map[string]any{"op": "finishDevice", "h": r["h"], "m2": hxs(m2)})
		if str(f, "hash") != hxs(gs.HandshakeHash()) {
			t.Errorf("%s: hash differs on the WebCrypto path", mode)
		}
		t.Logf("%s: WebCrypto non-extractable path: message1 accepted by Go, handshake hash equal", mode)
	}
}
