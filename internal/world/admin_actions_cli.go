// internal/world/admin_actions_cli.go
//
// `aiagent admin-action`: the admin session takes approved actions from the
// queue and reports how they ended. It works on the state directory, like `aiagent records`: who may
// write it may report. It only moves a sent action to done or failed, and a
// failed one to done (a send given up on may have arrived); there is no
// approving here. The values are what the session says: nothing is
// checked against GitLab.
package world

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/joinanny/aiagent/internal/audit"
)

const adminActionUsage = `usage: aiagent admin-action [--state-dir DIR] COMMAND
  list [--all] [--json]               the approved requests waiting for an admin
                                      session, and those being worked on
  start ID                            take one: prints what to do, and nobody
                                      else gets it
  done ID --mr N --commit SHA --uat passed|failed|pending|na [--image REF]
                                      the merge request is merged: its number,
                                      the merge commit and the deployed image
  failed ID --code push|mr|pipeline|merge|other
                                      it did not get through`

var actionImageRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@-]{0,254}$`)

var actionFailCodes = []string{"push", "mr", "pipeline", "merge", "other"}

// RunAdminAction runs one `aiagent admin-action` command on the state
// directory dir; actor names the caller in the audit log.
func RunAdminAction(args []string, stdout io.Writer, dir string, lg *audit.Logger, actor string) error {
	usage := errors.New(adminActionUsage)
	if len(args) > 0 && args[0] == "list" {
		return listAdminActions(args[1:], stdout, dir)
	}
	if len(args) < 2 || !adminActionIDRE.MatchString(args[1]) {
		return usage
	}
	sub, id := args[0], args[1]
	fs := flag.NewFlagSet("aiagent admin-action "+sub, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	mr := fs.Int("mr", 0, "merge request number")
	commit := fs.String("commit", "", "merge commit")
	uat := fs.String("uat", "", "passed, failed, pending or na")
	code := fs.String("code", "", "where it failed")
	image := fs.String("image", "", "the deployed image")
	if err := fs.Parse(args[2:]); err != nil || fs.NArg() != 0 {
		return usage
	}
	st := &adminActionStore{dir: dir, now: time.Now}
	var rpc, to string
	from := []string{actionSent, actionDoing}
	var set func(*AdminAction)
	now := time.Now().UTC()
	switch sub {
	case "start":
		if fs.NFlag() != 0 {
			return usage
		}
		if _, err := os.Stat(bundlePath(dir, id)); err != nil {
			return errors.New("no git bundle for this request yet: the service fetches it from the room within about 20 seconds of the owner's approval; try again, or see why with list --json")
		}
		rpc, to, from = "aiagent.adminActionStart", actionDoing, []string{actionApproved, actionSent}
		set = func(a *AdminAction) { a.StartedAt, a.Waiting = &now, "" }
	case "done":
		if *image != "" && !actionImageRE.MatchString(*image) {
			return usage
		}
		if *mr <= 0 || !actionCommitRE.MatchString(*commit) || !slices.Contains([]string{"passed", "failed", "pending", "na"}, *uat) || *code != "" {
			return usage
		}
		rpc, to = "aiagent.adminActionDone", actionDone
		from = append(from, actionFailed)
		set = func(a *AdminAction) {
			a.MRIID, a.MergeCommit, a.UAT, a.Image, a.ResultAt = *mr, *commit, *uat, *image, &now
			a.FailCode, a.RoomNotifiedAt = "", nil // a room told of the failure hears of this too
		}
	case "failed":
		if !slices.Contains(actionFailCodes, *code) || *mr != 0 || *commit != "" || *uat != "" || *image != "" {
			return usage
		}
		rpc, to = "aiagent.adminActionFailed", actionFailed
		set = func(a *AdminAction) { a.FailCode, a.ResultAt = *code, &now }
	default:
		return usage
	}
	ph := paramsHash(id, strconv.Itoa(*mr), *commit, *uat, *code, *image)
	if err := lg.Write(audit.Record{Event: "intent", RPC: rpc, AdminSub: actor, ParamsHash: ph}); err != nil {
		return fmt.Errorf("audit log unavailable, nothing written: %w", err)
	}
	a, err := st.move(id, to, from, set)
	rec := audit.Record{Event: "result", RPC: rpc, AdminSub: actor, ParamsHash: ph, Result: "ok"}
	if err != nil {
		rec.Result, rec.Err = "error", err.Error()
	}
	_ = lg.Write(rec)
	if err != nil {
		return err
	}
	if sub == "start" {
		text, err := adminMessage(a, bundlePath(dir, id))
		if err != nil {
			return err
		}
		fmt.Fprintln(stdout, text)
		return nil
	}
	fmt.Fprintf(stdout, "%s\t%s\n", a.ID, a.Status)
	return nil
}

// bundlePath is where the service keeps the commit of action id.
func bundlePath(dir, id string) string {
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	return filepath.Join(dir, adminBundleDir, id+".bundle")
}

// listAdminActions prints the queue, oldest first: what the owner approved
// and nobody finished. Only checked fields; a room's own words are in none.
func listAdminActions(args []string, stdout io.Writer, dir string) error {
	fs := flag.NewFlagSet("aiagent admin-action list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	all := fs.Bool("all", false, "every record")
	asJSON := fs.Bool("json", false, "as JSON")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return errors.New(adminActionUsage)
	}
	list, err := (&adminActionStore{dir: dir, now: time.Now}).list()
	if err != nil {
		return err
	}
	slices.Reverse(list)
	type item struct {
		ID        string    `json:"id"`
		Status    string    `json:"status"`
		Room      string    `json:"room"`
		Project   string    `json:"project"`
		Branch    string    `json:"branch"`
		Commit    string    `json:"commit"`
		Target    string    `json:"target"`
		DeployUAT bool      `json:"deployUat"`
		ReviewID  string    `json:"reviewId"`
		CreatedAt time.Time `json:"createdAt"`
		Waiting   string    `json:"waiting,omitempty"`
		Bundle    string    `json:"bundle,omitempty"`
	}
	out := []item{}
	for _, a := range list {
		if !*all && a.Status != actionApproved && a.Status != actionSent && a.Status != actionDoing {
			continue
		}
		it := item{a.ID, a.Status, a.Room, a.Project, a.Branch, a.Commit, a.Target, a.DeployUAT, a.ReviewID, a.CreatedAt, a.Waiting, ""}
		if p := bundlePath(dir, a.ID); adminActionIDRE.MatchString(a.ID) {
			if _, err := os.Stat(p); err == nil {
				it.Bundle = p
			}
		}
		out = append(out, it)
	}
	if *asJSON {
		b, err := json.MarshalIndent(out, "", "  ")
		if err == nil {
			_, err = fmt.Fprintln(stdout, string(b))
		}
		return err
	}
	if len(out) == 0 {
		fmt.Fprintln(stdout, "nothing is waiting for the admin session")
		return nil
	}
	for _, it := range out {
		uat := "-"
		if it.DeployUAT {
			uat = "uat"
		}
		fmt.Fprintf(stdout, "%s\t%s\t%s\t%s\t%s\t%s -> %s\t%s\n", it.ID, it.Status, it.Room, it.Project, it.Commit[:min(12, len(it.Commit))], it.Branch, it.Target, uat)
	}
	return nil
}
