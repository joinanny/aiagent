// internal/world/cli_restart.go
//
// Updating Claude Code leaves running sessions on the old binary, which does
// not know the models the new one lists. A session says so here, and
// RestartSession stops it and resumes the conversation on the installed one.
package world

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Session.CLIRestart values.
const (
	cliRestartReady = "ready"
	cliRestartBusy  = "busy"
)

const (
	restartPolls = 20
	restartPoll  = 500 * time.Millisecond
)

// installedClaudeVersion is the version of the claude a resume would run. The
// native install names the binary by its version; any other install is
// unknown, which costs no process to find out.
func (c *Collector) installedClaudeVersion() string {
	path, err := c.cliPath("claude")
	if err != nil {
		return ""
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return ""
	}
	if v := filepath.Base(real); claudeVersionBinary.MatchString(v) {
		return v
	}
	return ""
}

// cliOlder reports that running is a lower version than installed; false when
// either is not a version.
func cliOlder(running, installed string) bool {
	if !claudeVersionBinary.MatchString(running) || !claudeVersionBinary.MatchString(installed) {
		return false
	}
	a, b := strings.Split(running, "."), strings.Split(installed, ".")
	for i := range a {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if x != y {
			return x < y
		}
	}
	return false
}

// restartable: the web can both stop this session and resume it.
func (c *Collector) restartable(ss *Session) bool {
	return ss.Live && ss.RuntimeType == "claudeCode" && ss.home == c.serviceHome() &&
		(ss.StopVia == "claudeStop" || ss.StopVia == "managedStop") &&
		ss.RemoteWorkspace == nil && ss.Cwd != "" && ss.sourcePath != "" &&
		sessionUUIDRE.MatchString(ss.SessionID)
}

// decideCLI flags a session of this service's home that runs an older Claude
// Code than the installed one.
func (c *Collector) decideCLI(ss *Session, installed string) {
	if !ss.Live || ss.home != c.serviceHome() || !cliOlder(ss.CLIVersion, installed) {
		return
	}
	ss.CLIOutdated, ss.CLIInstalled = true, installed
	if !c.restartable(ss) {
		return
	}
	ss.CLIRestart = cliRestartBusy
	if rested(ss) {
		ss.CLIRestart = cliRestartReady
	}
}

// RestartSession stops a resting Claude Code session and resumes its
// conversation, so it runs the installed binary. Everything a resume needs is
// checked before anything is stopped.
func (c *Collector) RestartSession(ctx context.Context, id string) error {
	c.invalidate()
	snap := c.Snapshot(ctx)
	var target *Session
	for i := range snap.Sessions {
		if snap.Sessions[i].SessionID == id {
			target = &snap.Sessions[i]
		}
	}
	if target == nil || !target.Live {
		return ErrNotFound("ไม่พบ session ที่เปิดอยู่ด้วยรหัสนี้")
	}
	if !c.restartable(target) {
		return ErrConflict("session นี้เริ่มใหม่จากเว็บไม่ได้ ให้ปิดแล้วเปิดใหม่จากที่ที่รันอยู่")
	}
	if !rested(target) {
		return ErrConflict("session กำลังทำงานหรือรอคำตอบอยู่ รอให้ทำงานเสร็จก่อน")
	}
	short := shortID(target.SessionID)
	for _, o := range snap.Sessions {
		if o.Live && o.SessionID != target.SessionID && strings.HasPrefix(o.SessionID, short) {
			return ErrConflict("รหัสย่อ " + short + " ซ้ำกับ session อื่น")
		}
	}
	// held across both steps: no message lands between stop and resume
	defer c.lockSend("relay:" + relayName(short))()
	if _, err := c.Stop(ctx, id); err != nil {
		return err
	}
	// a resume while the old process is alive would only start a copy
	if !c.processGone(ctx, target.Pid, target.procStart) {
		return &APIError{statusShown, "AIAGENT_RESTART_FAILED", "สั่งหยุดแล้วแต่ตัวเก่ายังไม่ปิด รอสักครู่แล้วกดเปิดต่อ"}
	}
	err := c.wakeInBackground(ctx, target, c.resumeDir(target))
	c.invalidate()
	if err != nil {
		return &APIError{statusShown, "AIAGENT_RESTART_FAILED", "หยุด session แล้วแต่เปิดต่อไม่สำเร็จ กดเปิดต่ออีกครั้ง: " + err.Error()}
	}
	return nil
}

// processGone waits for the process (pid with that start time) to exit.
func (c *Collector) processGone(ctx context.Context, pid int, start string) bool {
	if pid <= 0 {
		return true
	}
	sleep := c.Sleep
	if sleep == nil {
		sleep = time.Sleep
	}
	for range restartPolls {
		if now, alive := c.readProcTable(ctx).startTime(pid); !alive || (start != "" && now != start) {
			return true
		}
		sleep(restartPoll)
	}
	return false
}
