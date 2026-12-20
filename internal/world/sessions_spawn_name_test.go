package world

import (
	"slices"
	"testing"
)

// A session name is only a value, but a value that starts with a dash would
// be read by the CLI as its next flag, so the name is never passed as one.
func TestSpawnNameNeverReadsAsAFlag(t *testing.T) {
	e := newEnv(t)
	for _, name := range []string{"-p", "--dangerously-skip-permissions", "-"} {
		_, args := e.col.spawnArgv("claude", name, "hello")
		for i, a := range args {
			if a == "--name" && i+1 < len(args) && args[i+1] == name {
				t.Fatalf("name %q was passed as the value of --name: %v", name, args)
			}
		}
		if slices.Contains(args, name) {
			t.Fatalf("name %q reached argv as its own element: %v", name, args)
		}
	}
	_, args := e.col.spawnArgv("claude", "my-task", "hello")
	if i := slices.Index(args, "--name"); i < 0 || args[i+1] != "my-task" {
		t.Fatalf("a normal name must still be passed: %v", args)
	}
}
