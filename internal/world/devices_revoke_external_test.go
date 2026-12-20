package world

import (
	"path/filepath"
	"reflect"
	"testing"
)

// R7-L1: `aiagent rotate-token|disable` run from the CLI writes the state file with its own Store (no hook).
// The running service must notice on its next Load and tell OnDevicesRevoked, exactly once.
func TestExternalWriteTellsTheDevicesHookOnNextLoad(t *testing.T) {
	for _, tc := range []struct {
		name string
		act  func(cli *Store) error
	}{
		{"rotate-token", func(cli *Store) error { _, err := cli.Enable("cli"); return err }},
		{"disable", func(cli *Store) error { return cli.Disable("cli") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			admin, _ := e.store.Enable("test")
			phone := pairDevice(t, e, admin)
			id, _ := e.store.Identify(phone)
			if id.DeviceID == "" {
				t.Fatal("setup: no device id")
			}
			if _, err := e.store.Load(); err != nil { // the serve process has the state cached
				t.Fatal(err)
			}
			var log revokeLog
			e.store.OnDevicesRevoked = log.hook

			cli := NewStore(filepath.Join(e.dir, "state")) // what the CLI builds: no hook
			if err := tc.act(cli); err != nil {
				t.Fatal(err)
			}
			if _, err := e.store.Load(); err != nil {
				t.Fatal(err)
			}
			if got := log.all(); !reflect.DeepEqual(got, [][]string{{id.DeviceID}}) {
				t.Fatalf("hook calls after an external %s = %v, want one call with %s", tc.name, got, id.DeviceID)
			}
			if _, err := e.store.Load(); err != nil {
				t.Fatal(err)
			}
			if n := len(log.all()); n != 1 {
				t.Fatalf("a second Load called the hook again (%d calls)", n)
			}
		})
	}
}

// A write by this process already told the hook; the next Load must not tell it again.
func TestOwnWriteIsNotAnnouncedTwice(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	pairDevice(t, e, admin)
	if _, err := e.store.Load(); err != nil {
		t.Fatal(err)
	}
	var log revokeLog
	e.store.OnDevicesRevoked = log.hook
	if _, err := e.store.Enable("test"); err != nil { // rotates: the admin phone goes
		t.Fatal(err)
	}
	if _, err := e.store.Load(); err != nil {
		t.Fatal(err)
	}
	if n := len(log.all()); n != 1 {
		t.Fatalf("hook called %d times for one own write, want 1", n)
	}
}

// A device added from outside is not a revoke.
func TestExternalAddIsNotARevoke(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("test")
	if _, err := e.store.Load(); err != nil {
		t.Fatal(err)
	}
	var log revokeLog
	e.store.OnDevicesRevoked = log.hook
	pairDevice(t, e, admin)
	if _, err := e.store.Load(); err != nil {
		t.Fatal(err)
	}
	if n := len(log.all()); n != 0 {
		t.Fatalf("hook called %d times when a device was added", n)
	}
}
