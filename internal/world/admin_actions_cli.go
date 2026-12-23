// internal/world/admin_actions_cli.go
//
// `aiagent admin-action`: the admin session reports how an approved action
// ended. It works on the state directory, like `aiagent records`: who may
// write it may report. It only moves a sent action to done or failed, and a
// failed one to done (a send given up on may have arrived); there is no
// approving here. The values are what the session says: nothing is
// checked against GitLab.
package world

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strconv"
	"time"

	"github.com/joinanny/aiagent/internal/audit"
)

const adminActionUsage = `usage: aiagent admin-action [--state-dir DIR] COMMAND
  done ID --mr N --commit SHA --uat passed|failed|pending|na
                                      the merge request is merged: its number
                                      and the merge commit
  failed ID --code push|mr|pipeline|merge|other
                                      it did not get through`

var actionFailCodes = []string{"push", "mr", "pipeline", "merge", "other"}

// RunAdminAction runs one `aiagent admin-action` command on the state
// directory dir; actor names the caller in the audit log.
func RunAdminAction(args []string, stdout io.Writer, dir string, lg *audit.Logger, actor string) error {
	usage := errors.New(adminActionUsage)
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
	if err := fs.Parse(args[2:]); err != nil || fs.NArg() != 0 {
		return usage
	}
	st := &adminActionStore{dir: dir, now: time.Now}
	var rpc, to string
	from := []string{actionSent}
	var set func(*AdminAction)
	now := time.Now().UTC()
	switch sub {
	case "done":
		if *mr <= 0 || !actionCommitRE.MatchString(*commit) || !slices.Contains([]string{"passed", "failed", "pending", "na"}, *uat) || *code != "" {
			return usage
		}
		rpc, to = "aiagent.adminActionDone", actionDone
		from = append(from, actionFailed)
		set = func(a *AdminAction) {
			a.MRIID, a.MergeCommit, a.UAT, a.ResultAt = *mr, *commit, *uat, &now
			a.FailCode, a.RoomNotifiedAt = "", nil // a room told of the failure hears of this too
		}
	case "failed":
		if !slices.Contains(actionFailCodes, *code) || *mr != 0 || *commit != "" || *uat != "" {
			return usage
		}
		rpc, to = "aiagent.adminActionFailed", actionFailed
		set = func(a *AdminAction) { a.FailCode, a.ResultAt = *code, &now }
	default:
		return usage
	}
	ph := paramsHash(id, strconv.Itoa(*mr), *commit, *uat, *code)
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
	fmt.Fprintf(stdout, "%s\t%s\n", a.ID, a.Status)
	return nil
}
