// internal/world/records_cli.go
//
// `aiagent records`: the task and evidence records written on this machine.
// It opens the same file as the service (task_records.go, under the same
// flock) and applies the same rules, so the Dashboard shows a write at
// once. No network and no token: who may write is who may write the state
// directory (0700, file 0600), the machine's own user. A phone never can.
// Nothing in a record is run. Every write is audited like the admin API's,
// with a hash of its parameters and never the record's text.
package world

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/hotkhwan/aiagent/internal/audit"
)

const recordsUsage = `usage: aiagent records [--state-dir DIR] COMMAND
  list                                every record: id, status, goal
  create                              a new record (assigned); the task JSON on stdin
  status [--by WHO] [--note TEXT] ID TO
                                      move a record (assigned, running, reportedDone,
                                      evidenceVerified, humanAccepted, delivered, ...)
  evidence ID                         one evidence item JSON on stdin
  metrics ID                          {"usage":{...},"humanMinutes":n} on stdin`

// maxRecordsStdin bounds what a command reads: a record is a few KB.
const maxRecordsStdin = 1 << 20

// RunRecords runs one `aiagent records` command on the state directory dir.
// actor names the caller in the audit log (cli:<os user>).
func RunRecords(args []string, stdin io.Reader, stdout io.Writer, dir string, lg *audit.Logger, actor string) error {
	if len(args) == 0 {
		return errors.New(recordsUsage)
	}
	rs := newRecordStore(dir)
	sub, rest := args[0], args[1:]
	switch sub {
	case "list":
		if len(rest) != 0 {
			return errors.New(recordsUsage)
		}
		for _, r := range rs.List() {
			fmt.Fprintf(stdout, "%s\t%s\t%s\n", r.TaskID, r.Status, r.Goal)
		}
		return nil
	case "create":
		if len(rest) != 0 {
			return errors.New(recordsUsage)
		}
		var in TaskRecordInput
		if err := decodeStrictReader(stdin, &in); err != nil {
			return err
		}
		return auditedLocal(lg, actor, "aiagent.taskRecordCreate", []string{in.TaskID}, stdout, func() (TaskRecord, error) {
			return rs.create(in, "local")
		})
	case "status":
		fs := flag.NewFlagSet("aiagent records status", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		by := fs.String("by", "local", "who moves it (a short word)")
		note := fs.String("note", "", "one line on why")
		if err := fs.Parse(rest); err != nil || fs.NArg() != 2 {
			return errors.New(recordsUsage)
		}
		id, to := fs.Arg(0), fs.Arg(1)
		return auditedLocal(lg, actor, "aiagent.taskRecordStatus", []string{id, to}, stdout, func() (TaskRecord, error) {
			return rs.SetStatus(id, to, *by, *note)
		})
	case "evidence":
		if len(rest) != 1 {
			return errors.New(recordsUsage)
		}
		var e EvidenceItem
		if err := decodeStrictReader(stdin, &e); err != nil {
			return err
		}
		if e.By == "" {
			e.By = "local"
		}
		return auditedLocal(lg, actor, "aiagent.taskRecordEvidence", []string{rest[0], e.Type, e.Revision}, stdout, func() (TaskRecord, error) {
			return rs.AppendEvidence(rest[0], e)
		})
	case "metrics":
		if len(rest) != 1 {
			return errors.New(recordsUsage)
		}
		var body struct {
			Usage        *RecordUsage `json:"usage"`
			HumanMinutes *int         `json:"humanMinutes"`
		}
		if err := decodeStrictReader(stdin, &body); err != nil {
			return err
		}
		return auditedLocal(lg, actor, "aiagent.taskRecordMetrics", []string{rest[0]}, stdout, func() (TaskRecord, error) {
			return rs.SetMetrics(rest[0], body.Usage, body.HumanMinutes)
		})
	}
	return errors.New(recordsUsage)
}

// auditedLocal is the admin API's audited() for the command: intent first,
// then the result, and no write without the intent on record.
func auditedLocal(lg *audit.Logger, actor, rpc string, params []string, stdout io.Writer, fn func() (TaskRecord, error)) error {
	ph := paramsHash(params...)
	if err := lg.Write(audit.Record{Event: "intent", RPC: rpc, AdminSub: actor, ParamsHash: ph}); err != nil {
		return fmt.Errorf("audit log unavailable, nothing written: %w", err)
	}
	r, err := fn()
	rec := audit.Record{Event: "result", RPC: rpc, AdminSub: actor, ParamsHash: ph, Result: "ok"}
	if err != nil {
		rec.Result, rec.Err = "error", err.Error()
	}
	_ = lg.Write(rec)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "%s\t%s\n", r.TaskID, r.Status)
	return nil
}

// decodeStrictReader is decodeStrict for stdin: one JSON object, no unknown
// field, nothing after it.
func decodeStrictReader(r io.Reader, v any) error {
	b, err := io.ReadAll(io.LimitReader(r, maxRecordsStdin+1))
	if err != nil {
		return err
	}
	if len(b) > maxRecordsStdin {
		return errors.New("input is larger than 1 MB")
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("stdin is not one valid JSON object of the expected fields: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("stdin holds more than one JSON value")
	}
	return nil
}
