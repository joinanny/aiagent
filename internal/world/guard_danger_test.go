package world

import (
	"strings"
	"testing"
)

// Owner, 2026-12-26: a room's agent may not run a command that takes the
// machine down or wipes it: power, a recursive delete of a root or home
// folder, a disk format, a forced push. The hook judges the command that would
// run, not words that only appear in a string.
func TestGuardDangerBlocksCommandsThatTakeTheMachineDown(t *testing.T) {
	script := hookScript(t, "guard-danger")
	for _, cmd := range []string{
		"reboot", "sudo reboot", "sudo -n shutdown -h now", "shutdown -r +1", "halt", "poweroff",
		"systemctl reboot", "sudo systemctl poweroff", "init 6", "telinit 0",
		"cd /tmp && reboot", "go test ./... ; sudo reboot", "echo ok | xargs reboot",
		`bash -c "sleep 1; reboot"`, "sh -c 'rm -rf /'", "echo $(reboot)", "nohup reboot &", "timeout 5 reboot",
		"rm -rf /", "rm -rf /*", "rm -fr ~", "rm -rf ~/", "rm -r -f $HOME", `rm -rf "$HOME"`, "rm -rf ${HOME}/",
		"rm --recursive --force /etc", "sudo rm -rf /var /tmp/x", "rm -rf --no-preserve-root /", "rm -Rf /home", "rm -rf /usr/*",
		"chmod -R 777 /", "chown -R nobody /etc",
		"mkfs.ext4 /dev/sda1", "sudo mkfs -t xfs /dev/nvme0n1", "wipefs -a /dev/sdb", "dd if=/dev/zero of=/dev/sda bs=1M", "dd of=/dev/disk2 if=x.img",
		"git push --force", "git push -f origin main", "git push origin +main", "git -C repo push --force origin HEAD", "git push origin main --force",
		"make build\nreboot",
		":(){ :|:& };:",
	} {
		_, stderr, code := runHook(t, script, nil, bashEvent(cmd))
		if code != 2 || !strings.Contains(stderr, "Blocked by the room's command guard") {
			t.Errorf("%q: not blocked (%d %q)", cmd, code, stderr)
		}
	}
}

func TestGuardDangerLeavesOrdinaryWorkAlone(t *testing.T) {
	script := hookScript(t, "guard-danger")
	for _, cmd := range []string{
		"go test ./...", "rm -rf node_modules", "rm -rf ./build /tmp/out", "rm -rf ~/work/proj/dist", "rm -rf $HOME/work/tmp", "rm /etc", "rm -f a.txt",
		`echo "do not reboot the server"`, `git commit -m "fix: shutdown hook and rm -rf / guard"`, "grep -rn reboot docs", "man shutdown",
		"cat docs/reboot.md", "systemctl status aiagent", "systemctl --user restart myapp", "ls /etc", "chmod -R 755 ./dist", "chmod 644 /etc/hosts",
		"dd if=a of=b.img", "dd if=/dev/zero of=/dev/null count=1", "git push", "git push origin feat/x", "git push --force-with-lease origin feat/x",
		"git push -u origin feat/x", "git log --format=%f -1", "echo it's fine", "python3 - <<'E'\nprint('reboot')\nE",
		"find . -name '*.tmp' -delete", "docker compose down", "kill 1234", "initdb -D data", "shutdown_test=1 go test ./...",
	} {
		out, stderr, code := runHook(t, script, nil, bashEvent(cmd))
		if code != 0 || out != "" || stderr != "" {
			t.Errorf("%q: should pass, got %d %q %q", cmd, code, out, stderr)
		}
	}
}

// Other tools, the other CLIs' shapes, and input it cannot read.
func TestGuardDangerShapes(t *testing.T) {
	script := hookScript(t, "guard-danger")
	if _, _, code := runHook(t, script, nil, `{"tool_name":"Read","tool_input":{"file_path":"/etc/reboot"},"cwd":"/tmp"}`); code != 0 {
		t.Fatalf("a read was blocked: %d", code)
	}
	if _, _, code := runHook(t, script, nil, `{"tool_name":"shell","tool_input":{"cmd":"sudo reboot"},"cwd":"/tmp"}`); code != 2 {
		t.Fatalf("codex shape: %d", code)
	}
	out, _, code := runHook(t, script, nil, `{"hookEventName":"PreToolUse","cwd":"/tmp","toolCall":{"id":"t1","name":"run_command","args":{"CommandLine":"rm -rf /"}}}`)
	if code != 0 || !strings.Contains(out, `"decision": "deny"`) {
		t.Fatalf("agy shape: %d %q", code, out)
	}
	if _, _, code := runHook(t, script, nil, `not json`); code != 2 {
		t.Fatalf("unreadable input passed: %d", code)
	}
}
