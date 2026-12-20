package world

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Aliases stored before 1.15.0 carry no pending mark. On example-aiagent-host-2 names.json
// held {"alias":"Example Project","over":"example-prompt-analyze clone"} for a
// background job that later ran again through the relay: the web said
// "Example Project" and the CLI kept the old name. Such an alias is now typed in
// once, under every rule a pending one follows, when the CLI still has the
// name the alias was chosen over.

const legacyAlias = "Example Project"

// liveJob is wakeSession running as a background job reached by the relay.
func liveJob(e *env, state string) {
	e.runner.agentsJSON = `[{"id":"cccc3333","sessionId":"` + wakeSession + `","name":"exampleApp","kind":"background","state":"` + state + `"}]`
	e.col.invalidate()
}

func writeNames(t *testing.T, e *env, body string) {
	t.Helper()
	writeFile(t, filepath.Join(e.svc.Store.dir, namesFile), body)
}

func TestALegacyAliasIsTypedInOnceWhenTheSessionCanTakeIt(t *testing.T) {
	e := wakeEnv(t)
	e.store.Enable("test")
	writeNames(t, e, `{"`+wakeSession+`":{"alias":"`+legacyAlias+`","over":"exampleApp"}}`)

	// Busy first: nothing is typed.
	liveJob(e, "working")
	e.svc.applyDeferredRenames(context.Background())
	if n := timesTyped(e, "/rename "+legacyAlias); n != 0 {
		t.Fatalf("typed into a working session %d times", n)
	}

	liveJob(e, "idle")
	e.svc.applyDeferredRenames(context.Background())
	e.svc.applyDeferredRenames(context.Background())
	e.svc.applyDeferredRenames(context.Background())
	if n := timesTyped(e, "/rename "+legacyAlias); n != 1 {
		t.Fatalf("a legacy alias must be typed in exactly once; typed %d times", n)
	}
	if got := shownName(e, wakeSession); got != legacyAlias {
		t.Fatalf("the web shows %q after the rename was sent, want %q", got, legacyAlias)
	}
	log, _ := os.ReadFile(e.auditFP)
	if c := strings.Count(string(log), "aiagent.renameSessionDeferred"); c != 2 {
		t.Fatalf("want intent + result audit records; found %d:\n%s", c, log)
	}
	if strings.Contains(string(log), legacyAlias) {
		t.Fatal("the audit log holds the name itself")
	}
}

// Someone renamed the session in the CLI after the alias was set: that is the
// newer name, and it is never overwritten.
func TestALegacyAliasNeverOverwritesALaterCLIName(t *testing.T) {
	e := wakeEnv(t)
	e.store.Enable("test")
	writeNames(t, e, `{"`+wakeSession+`":{"alias":"`+legacyAlias+`","over":"an older name"}}`)
	liveJob(e, "idle")
	e.svc.applyDeferredRenames(context.Background())
	if n := timesTyped(e, "/rename "+legacyAlias); n != 0 {
		t.Fatalf("overwrote a CLI rename; typed %d times", n)
	}
	if got := shownName(e, wakeSession); got != "exampleApp" {
		t.Fatalf("the web shows %q, want the CLI's newer name", got)
	}
}

// A bare-string alias from the oldest format has no CLI name to compare with:
// no evidence the CLI still holds the old name, so nothing is typed.
func TestALegacyAliasWithoutOverIsNotTyped(t *testing.T) {
	e := wakeEnv(t)
	e.store.Enable("test")
	writeNames(t, e, `{"`+wakeSession+`":"`+legacyAlias+`"}`)
	liveJob(e, "idle")
	e.svc.applyDeferredRenames(context.Background())
	if n := timesTyped(e, "/rename "+legacyAlias); n != 0 {
		t.Fatalf("typed an alias with no recorded CLI name %d times", n)
	}
}

func TestALegacyAliasIsNeverTypedIntoATerminalSession(t *testing.T) {
	e := wakeEnv(t)
	e.store.Enable("test")
	writeNames(t, e, `{"`+wakeSession+`":{"alias":"`+legacyAlias+`","over":"exampleApp"}}`)
	fakeProcPPID(t, e.proc, "5001", "51", "1")
	writeFile(t, filepath.Join(e.home, ".claude", "sessions", "5001.json"),
		`{"pid":5001,"sessionId":"`+wakeSession+`","cwd":"/root","procStart":"51","kind":"interactive","status":"idle","name":"exampleApp"}`)
	e.col.invalidate()
	e.svc.applyDeferredRenames(context.Background())
	if n := timesTyped(e, "/rename "+legacyAlias); n != 0 {
		t.Fatalf("typed into a terminal session %d times", n)
	}
}

// An alias set as web-only since 1.15.0 (the session was in a terminal then)
// was a deliberate choice, not a legacy entry: it is not typed later.
func TestAWebOnlyAliasIsNotTypedLater(t *testing.T) {
	e := newEnv(t)
	tok, _ := e.store.Enable("test")
	fakeProcPPID(t, e.proc, "5001", "51", "1")
	sess := filepath.Join(e.home, ".claude", "sessions", "5001.json")
	writeFile(t, sess,
		`{"pid":5001,"sessionId":"`+wakeSession+`","cwd":"/root","procStart":"51","kind":"interactive","status":"idle","name":"exampleApp"}`)
	renameOnWeb(t, e, tok, wakeSession, legacyAlias)

	_ = os.Remove(sess)
	liveJob(e, "idle")
	e.svc.applyDeferredRenames(context.Background())
	if n := timesTyped(e, "/rename "+legacyAlias); n != 0 {
		t.Fatalf("a web-only alias was typed %d times", n)
	}
}
