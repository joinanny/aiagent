// cmd/aiagent/pair.go
//
// `aiagent enable --pair <origin>` and `aiagent pair --origin <origin>`: ask
// the running service for the pairing link the mobile app scans, and print it
// with a QR code. The link is a one-use secret for ten minutes. It goes to
// stdout only: never to the log, never to a file, and never into an error.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"rsc.io/qr"
)

const defaultListen = "127.0.0.1:8890"

// pairReply is the service's envelope for POST /aiagent/api/connect/pair.
type pairReply struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details struct {
		Code      string `json:"code"`
		ExpiresAt string `json:"expiresAt"`
	} `json:"details"`
}

var pairClient = &http.Client{Timeout: 5 * time.Second}

// pairAfterEnable asks the service at base (for example http://127.0.0.1:8890)
// for a pairing link made with the admin token, and prints the link, a QR code
// and its expiry to w. An error means the link was not made; the caller still
// lets enable succeed and tells the operator how to pair later.
func pairAfterEnable(w io.Writer, base, token, origin string) error {
	link, expires, err := requestPairLink(base, token, origin)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "\nPairing link for the mobile app (one use, valid 10 minutes):\n\n%s\n\n%s\nexpires %s\n",
		link, renderQR(link, stdoutIsTerminal()), expires)
	return nil
}

func requestPairLink(base, token, origin string) (link, expires string, err error) {
	body, err := json.Marshal(map[string]string{"origin": origin})
	if err != nil {
		return "", "", err
	}
	req, err := http.NewRequest(http.MethodPost, strings.TrimRight(base, "/")+"/aiagent/api/connect/pair", bytes.NewReader(body))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Aiagent-Token", token)
	resp, err := pairClient.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("the service is not answering at %s, so no pairing link was made; start it with `aiagent serve`, then run `aiagent pair --origin %s`", base, origin)
	}
	defer resp.Body.Close()
	var r pairReply
	decodeErr := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&r)
	if decodeErr != nil || resp.StatusCode != http.StatusOK || r.Code != "SUCCESS" {
		msg := r.Message
		if msg == "" {
			msg = resp.Status
		}
		return "", "", fmt.Errorf("the service refused the pairing (%s): %s", resp.Status, msg)
	}
	if !strings.HasPrefix(r.Details.Code, "aiagent://pair?") {
		return "", "", errors.New("the service returned no pairing link")
	}
	return r.Details.Code, r.Details.ExpiresAt, nil
}

// renderQR draws text as a QR code for the terminal, two rows per line with
// half blocks, with the two-module quiet zone the code needs on every side.
// renderQR draws the code with half blocks. On a terminal it sets black on white
// itself, so the code reads the same on a dark theme (an inverted code is not
// scanned by every phone); into a pipe or a file it adds no escape codes.
func renderQR(text string, color bool) string {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return "(the QR code could not be drawn; use the link above)\n"
	}
	n := code.Size
	dark := func(x, y int) bool {
		return x >= 0 && y >= 0 && x < n && y < n && code.Black(x, y)
	}
	const quiet = 2
	var b strings.Builder
	const on, off = "\x1b[30;47m", "\x1b[0m"
	for y := -quiet; y < n+quiet; y += 2 {
		if color {
			b.WriteString(on)
		}
		for x := -quiet; x < n+quiet; x++ {
			top, bottom := dark(x, y), dark(x, y+1)
			switch {
			case top && bottom:
				b.WriteString("█")
			case top:
				b.WriteString("▀")
			case bottom:
				b.WriteString("▄")
			default:
				b.WriteString(" ")
			}
		}
		if color {
			b.WriteString(off)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// stdoutIsTerminal reports whether standard output is a terminal.
func stdoutIsTerminal() bool {
	fi, err := os.Stdout.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// pairCmd is `aiagent pair --origin URL`: the same pairing as enable --pair,
// with the admin token read from an environment variable.
func pairCmd(args []string) {
	fs := flag.NewFlagSet("aiagent pair", flag.ExitOnError)
	origin := fs.String("origin", "", "the https address the phone reaches this server at")
	tokenEnv := fs.String("token-env", "AIAGENT_TOKEN", "environment variable that holds the admin token")
	listen := fs.String("listen", defaultListen, "address the service listens on")
	_ = fs.Parse(args)
	token := os.Getenv(*tokenEnv)
	if *origin == "" || token == "" {
		fmt.Fprintf(os.Stderr, "usage: aiagent pair --origin https://<your-public-url>   (admin token in $%s)\n", *tokenEnv)
		os.Exit(2)
	}
	if err := pairAfterEnable(os.Stdout, "http://"+*listen, token, *origin); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
