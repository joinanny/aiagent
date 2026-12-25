// Command aiagent serves AI Agent World and owns its switch.
//
//	aiagent serve [--listen 127.0.0.1:8890] [--state-dir DIR] [--homes A:B]
//	              [--workspaces FILE] [--tls-cert FILE --tls-key FILE]
//	aiagent enable | disable | rotate-token | status
//	aiagent statusline                       (for Claude Code settings.json)
//	aiagent review --title "..." page.html   (an agent hands work back)
//	aiagent capture                          (a room's agent: its page at 390 and 1440 px)
//	aiagent trust-roots list | add DIR | remove DIR | ensure DIR | forget DIR
//
// Safe by default: the listener is loopback-only, and while the switch is off
// every route answers 404 — the service is indistinguishable from absent.
// enable and rotate-token print a new token exactly once; only its SHA-256 is
// stored.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/joinanny/aiagent/internal/audit"
	"github.com/joinanny/aiagent/internal/planner"
	"github.com/joinanny/aiagent/internal/relayclient"
	"github.com/joinanny/aiagent/internal/release"
	"github.com/joinanny/aiagent/internal/taskstore"
	"github.com/joinanny/aiagent/internal/world"
)

const usage = `aiagent — a village view of the AI coding agents running on this machine

  aiagent serve [flags]     run the service (loopback only unless TLS is configured)
  aiagent enable            turn it on and print a new token (once)
  aiagent enable --pair https://<your-public-url>
                            the same, then print the pairing link and QR for the
                            mobile app (needs the service running)
  aiagent pair --origin https://<your-public-url>
                            print the pairing link, the admin token from $AIAGENT_TOKEN
  aiagent rotate-token      replace the token, printing the new one (once)
  aiagent disable           turn it off; the old token stops working
  aiagent status            say whether it is on, without revealing the token
  aiagent statusline        Claude Code status line command; also records plan usage
  aiagent adopt PARENT CHILD... | --release CHILD...
                            put sessions under another session (audited)
  aiagent admin-action list [--all] [--json]
  aiagent admin-action start ID
                            the admin session's queue of approved merge requests
  aiagent admin-action done ID --mr N --commit SHA --uat passed|failed|pending|na [--image REF]
  aiagent admin-action failed ID --code push|mr|pipeline|merge|other
                            the admin session reports how an approved merge
                            request ended (audited; it cannot approve one)
  aiagent records list | create | status | evidence | metrics
                            the task and evidence records shown on the
                            Dashboard, written on this machine (no token, no network;
                            JSON on stdin; audited). "aiagent records" for help
  aiagent research --dir DIR --prompt-file FILE [--model opus] [--budget N] [--no-web]
                            a one-shot read-only research or review job (claude -p) in a
                            workspace folder; uses the API key the admin set, else the login.
                            Waits and prints the result path and cost (docs/API_KEY_JOBS.md)
  aiagent review --title "..." [--summary "..."] [--session ID] [--repo DIR] [--replaces ID | --new] page.html
                            file an HTML page for the operator to review (aiagent adds
                            the verdict buttons and saves the verdicts itself: do not add
                            your own save / copy-result / restore-code panels to the page)
  aiagent job-done [--session ID]
                            (in a room, after HANDOFF.md and the review) the job is
                            done: when this session is at rest its service clears it
                            and returns the model to the default. End your turn after it
  aiagent capture           (in a room) screenshots of the room's preview page
                            at 390 and 1440 px, saved in ~/work/.aiagent/captures
  aiagent channel [--url http://127.0.0.1:8890]
                            (spawned by Claude Code as an MCP channel) lets the
                            web message this terminal or VS Code session and
                            answer its permission prompts; needs serve --channels
  aiagent mcp [--url http://127.0.0.1:8890]
                            (spawned by the sessions aiagent starts) tools for an
                            agent: hand work to another session, file pictures
                            for review, get the answer back
  aiagent trust-roots list | add DIR | remove DIR
                            folders under which Claude Code's folder-trust
                            question is answered Yes before a session starts
  aiagent trust-roots ensure DIR | forget DIR
                            mark one folder trusted (only under a root) / undo
  aiagent verify-release DIR
                            check a downloaded release (SHA256SUMS, its .sig and
                            this machine's archive, and any .deb/.rpm listed in
                            SHA256SUMS.packages) against the release key
                            compiled into this aiagent
  aiagent gitlab-mr --name VAULT_NAME GROUP/PROJECT IID
                            read one GitLab merge request's state with a vault
                            token; prints the state, never the token
  aiagent room-env-sync     (root, aiagent-room-env.service) give each room its
                            dev/uat environment files (never a prod value) and
                            root's Claude sign-in, without its refresh token,
                            and the admin's Codex API key, for the rooms that
                            inherit them
  aiagent install-agy       put the Antigravity CLI in ~/.local/bin/agy from
                            Google's release manifest, checked by its SHA-512

Run "aiagent serve --help" for the serve flags.
`

func main() {
	log.SetPrefix("aiagent: ")
	log.SetFlags(0)
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	switch os.Args[1] {
	case "serve":
		serve(os.Args[2:])
	case "statusline":
		// Runs as the user on every status-line refresh. Print a short line and
		// keep only the plan usage numbers. Errors stay silent: a status line
		// that writes an error on every keystroke is worse than a quiet one.
		// The reading is kept as the account of the sign-in this Claude Code
		// uses (a key of its token, never the token).
		home, _ := os.UserHomeDir()
		creds := world.ClaudeCreds{Home: home}
		if runtime.GOOS == "darwin" {
			creds.Keychain = world.MacKeychain
		}
		cur, _ := creds.Current()
		_ = world.RunStatusline(os.Stdin, os.Stdout, home, cur.Key, time.Now())
	case "git-credential":
		gitCredential(os.Args[2:])
	case "gitlab-mr":
		gitlabMR(os.Args[2:])
	case "capture-box":
		captureBox(os.Args[2:])
	case "review":
		review(os.Args[2:])
	case "channel":
		channelCmd(os.Args[2:])
	case "mcp":
		mcpCmd(os.Args[2:])
	case "job-done":
		jobDone(os.Args[2:])
	case "capture":
		capture(os.Args[2:])
	case "enable", "rotate-token", "disable", "status":
		switchCmd(os.Args[1], os.Args[2:])
	case "pair":
		pairCmd(os.Args[2:])
	case "adopt":
		adoptCmd(os.Args[2:])
	case "records":
		recordsCmd(os.Args[2:])
	case "admin-action":
		adminActionCmd(os.Args[2:])
	case "research":
		researchCmd(os.Args[2:])
	case "trust-roots":
		trustRootsCmd(os.Args[2:])
	case "self-update":
		selfUpdateCmd(os.Args[2:])
	case "verify-release":
		verifyReleaseCmd(os.Args[2:])
	case "room-env-sync":
		roomEnvSync(os.Args[2:])
	case "room-env-write":
		roomEnvWrite(os.Args[2:])
	case "room-claude-write":
		roomClaudeWrite(os.Args[2:])
	case "room-codex-write":
		roomCodexWrite(os.Args[2:])
	case "install-agy":
		installAgyCmd(os.Args[2:])
	case "-h", "--help", "help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", os.Args[1], usage)
		os.Exit(2)
	}
}

// stateDirFlag adds --state-dir with the resolved default in its help text, so
// `--help` tells the operator where the files actually are on this machine.
func stateDirFlag(fs *flag.FlagSet) *string {
	return fs.String("state-dir", "", "where the switch, token hash, policy and uploads live (default "+world.DefaultStateDir()+")")
}

func serve(args []string) {
	fs := flag.NewFlagSet("aiagent serve", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:8890", "address to listen on; a non-loopback address requires TLS")
	stateDir := stateDirFlag(fs)
	homes := fs.String("homes", "", "colon-separated home directories to watch (default: this user's home)")
	wsFile := fs.String("workspaces", "", "JSON file listing dispatchable workspaces (default: <state-dir>/workspaces.json)")
	certFile := fs.String("tls-cert", "", "TLS certificate (PEM)")
	keyFile := fs.String("tls-key", "", "TLS private key (PEM)")
	workerRepo := fs.String("worker-repo", "", "git checkout that headless workers branch from; empty leaves headless dispatch off")
	workerTest := fs.String("worker-test", "go test ./...", "command that verifies a worker's commit in --worker-repo")
	updateRepo := fs.String("update-repo", "", "git checkout the web page updates from (default: the one packaging/install.sh recorded)")
	pushRelay := fs.String("push-relay", world.DefaultPushRelay, "relay for phone notifications (an https origin), or off")
	proxies := fs.String("trusted-proxies", os.Getenv("AIAGENT_TRUSTED_PROXIES"), "reverse proxies in front of aiagent (CIDRs, comma-separated) whose X-Forwarded-For names the visitor; the Cloudflare tunnel on loopback needs none")
	allowedHosts := fs.String("allowed-hosts", os.Getenv("AIAGENT_ALLOWED_HOSTS"), "host names this service answers (comma-separated), besides localhost and loopback addresses; empty answers any name")
	osUsers := fs.Bool("os-users", false, "give each user token its own OS user and instance (Linux, systemd, root)")
	dutiesConf := fs.String("room-duties", "/etc/aiagent/room-duties.conf", "each room's duty (frontend, backend, fullstack, tester, admin), with --os-users; written when the admin sets one")
	previewConf := fs.String("preview-conf", "/etc/aiagent/preview.conf", "rooms' preview pages, with --os-users; a missing file or empty HOST leaves them off")
	channels := fs.Bool("channels", false, "let terminal and VS Code Claude Code sessions that run the aiagent channel command take messages and permission answers from the web (research preview; docs/IDE_SESSIONS.md)")
	relayURL := fs.String("relay-url", "", "relay v0 prototype: wss:// URL of the relay (off when empty; test payloads only, not end-to-end encrypted; docs/RELAY_V0.md)")
	relayID := fs.String("relay-server-id", "", "relay v0: this server's id, 26 characters of [a-z2-7]")
	relayEcho := fs.Bool("relay-echo", false, "relay v0: echo every relayed payload back (test only)")
	relayTLS := fs.Bool("relay-tls", false, "relay v2: serve GET /me, /snapshot, /events over native TLS 1.3 through --relay-url (route /v2/); OFF by default (also AIAGENT_RELAY_TLS=1); runs next to --relay-noise; docs/V6_RELAY_TLS_V2.md")
	relayNoise := fs.Bool("relay-noise", false, "relay v1 (slice A5): serve GET /me, /snapshot, /events over Noise through --relay-url; OFF by default (also AIAGENT_RELAY_NOISE=1); test payloads only until the owner signs gate G1; docs/V6_RELAY_A5_NOTES.md")
	_ = fs.Parse(args)

	trusted, err := world.ParseTrustedProxies(*proxies)
	if err != nil {
		log.Fatalf("--trusted-proxies: %v", err)
	}
	world.SetTrustedProxies(trusted)
	hosts, err := world.ParseAllowedHosts(*allowedHosts)
	if err != nil {
		log.Fatalf("--allowed-hosts: %v", err)
	}

	if (*certFile == "") != (*keyFile == "") {
		log.Fatal("--tls-cert and --tls-key must be given together")
	}
	tls := *certFile != ""
	if !tls && *listen != "systemd" && !isLoopback(*listen) {
		// Deliberately no self-signed fallback. A certificate the operator must
		// click past teaches them to click past certificate warnings, and this
		// service can type into their agents. Terminate TLS in front of it
		// (Tailscale Serve, a reverse proxy) or pass a real certificate.
		log.Fatalf("refusing to listen on %s without TLS: pass --tls-cert/--tls-key, "+
			"or keep --listen on loopback and put Tailscale Serve or a reverse proxy in front", *listen)
	}

	dir := *stateDir
	if dir == "" {
		dir = world.DefaultStateDir()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		log.Fatalf("state dir: %v", err)
	}
	store := world.NewStore(dir)

	auditor, err := audit.Open(filepath.Join(dir, "audit.jsonl"))
	if err != nil {
		log.Fatalf("audit log: %v", err)
	}
	defer auditor.Close()

	col := world.NewCollector()
	col.IsUserRoom = *listen == "systemd"
	if col.IsUserRoom {
		if u, err := user.Current(); err == nil {
			col.RoomName, col.OwnAccountsPath = u.Username, world.OwnAccountsPath
		}
	}
	if *homes != "" {
		col.Homes = splitList(*homes)
	} else if home, err := os.UserHomeDir(); err == nil && home != "" {
		col.Homes = []string{home}
	}
	wsPath := *wsFile
	if wsPath == "" {
		wsPath = filepath.Join(dir, "workspaces.json")
	}
	ws, err := world.LoadWorkspaces(wsPath)
	if err != nil {
		log.Fatalf("workspaces: %v", err)
	}
	col.Workspaces = ws
	// Channels are off unless asked for: without the key file no channel can
	// register, and a stale one from an earlier run is removed.
	world.RemoveChannelKey(dir)
	if *channels {
		if *osUsers {
			log.Fatal("--channels does not work with --os-users yet: a room's sessions register with the room's own instance")
		}
		key, err := world.WriteChannelKey(dir)
		if err != nil {
			log.Fatalf("channel key: %v", err)
		}
		col.Channels = world.NewChannelHub(key, nil)
		log.Printf("channels are ON: sessions running `aiagent channel` can be messaged from the web (key in %s)", world.ChannelKeyPath(dir))
	}

	app := fiber.New(fiber.Config{
		AppName: "aiagent",
		// Params, queries and headers are copies, not views of the request
		// buffer that the next request reuses: handlers keep ids in maps and
		// goroutines (a reused buffer under a map key crashed the service,
		// origin_counts.go, 2026-12-03).
		Immutable: true,
		// fiber's default is 4 MB; an attached zip may be larger
		BodyLimit:    world.MaxUploadBody,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 60 * time.Second,
	})
	svc := world.NewService(store, col, auditor)
	// The PM's task log. Failing to open it turns the task routes off rather
	// than stopping the service the operator already relies on.
	if ts, err := taskstore.Open(filepath.Join(dir, "tasks.jsonl")); err != nil {
		log.Printf("task log unavailable, task routes are off: %v", err)
	} else {
		if n, err := ts.Recover(); err != nil {
			log.Printf("task log recovery: %v", err)
		} else if n > 0 {
			log.Printf("task log: %d attempt(s) were mid-dispatch at the last stop; marked unknown, not resent", n)
		}
		svc.Tasks = ts
		// An attempt that shows no transcript activity for this long is
		// reported as expired; nothing is requeued by itself.
		svc.Orch = world.NewOrchestrator(ts, col, 45*time.Minute)
		if *workerRepo != "" {
			home, err := os.UserHomeDir()
			if err != nil {
				log.Fatalf("worker: home directory: %v", err)
			}
			svc.Orch.Headless = &world.Headless{Repo: *workerRepo, TestCommand: strings.Fields(*workerTest), StateDir: dir, Home: home, SubagentEnv: svc.SubagentEnv}
		}
		// The central PM: a headless claude call on the subscription login,
		// with no tools. It only proposes; without its log its routes stay off.
		if th, err := planner.OpenThread(filepath.Join(dir, "pm.jsonl")); err != nil {
			log.Printf("PM log unavailable, PM routes are off: %v", err)
		} else {
			svc.PM, svc.PMThread = &planner.Cloud{
				Exec:  planner.OSExec{},
				Path:  col.ClaudeBin(),
				Model: func() string { return svc.LoadPolicy().Defaults.ClaudeAdmin },
			}, th
		}
	}
	// shared mode refuses new user tokens unless the operator opts in
	if world.SharedUsersAllowedByEnv() {
		svc.AllowSharedUsers = true
		log.Printf("WARNING: %s=1: user tokens may be made without --os-users; a user token can then control the admin's sessions", world.AllowSharedUsersEnv)
	}
	if *osUsers {
		svc.OSUsers = &world.OSUsers{SocketDir: "/run/aiagent-users", TokenDir: filepath.Join(dir, "instances"), ModelDir: "/run/aiagent-room", Runner: world.ExecRunner{}}
		svc.Duties = &world.RoomDuties{Path: *dutiesConf}
		startPreview(svc, *previewConf)
	} else {
		// No rooms, but the admin's own token still has a role, sessions can
		// be put on the admin list, and the web shows both (a single-user
		// install was left without them). The file lives in the state dir:
		// /etc/aiagent is the rooms' host-wide one.
		svc.Duties = &world.RoomDuties{Path: filepath.Join(dir, "room-duties.conf")}
	}
	relay, err := world.ParsePushRelay(*pushRelay)
	if err != nil {
		log.Fatalf("push relay: %v", err)
	}
	svc.PushRelay = relay
	svc.UpdateRepo = *updateRepo
	// a room's instance (--listen systemd) is reached only over its unix
	// socket, by the admin's service, under its own name
	if *listen != "systemd" {
		svc.AllowedHosts = hosts
	}
	// The sessions' own tools (aiagent mcp): hand work to another session,
	// file pictures for review. A room's instance (--listen systemd) is not on
	// loopback, so its sessions could not reach it: they go without.
	_ = os.Remove(world.AgentMCPKeyPath(dir))
	if *listen != "systemd" && !tls {
		if exe, err := os.Executable(); err != nil {
			log.Printf("session tools are off: %v", err)
		} else if key, err := world.WriteAgentMCPKey(dir); err != nil {
			log.Printf("session tools are off: %v", err)
		} else {
			svc.EnableAgentMCP(key)
			col.AgentMCP = &world.AgentMCPLaunch{Bin: exe, URL: "http://" + *listen, StateDir: dir}
		}
	}
	svc.Mount(app)
	svc.StartRooms(context.Background())
	// a room's own instance collects what its sandboxed agent leaves in its
	// work folder (reviews, capture requests)
	svc.StartSpool(context.Background())
	// child sessions that finished are taken off the lists by themselves
	svc.StartAutoClose(context.Background())
	// Relay v0: its own goroutine, so a relay that is down never touches serving.
	noiseOn := relayNoiseOn(*relayNoise, os.Getenv("AIAGENT_RELAY_NOISE"))
	tlsOn := relayTLSOn(*relayTLS, os.Getenv("AIAGENT_RELAY_TLS"))
	var rt *relayclient.NoiseRuntime
	// --relay-tls alone must not start the v0 echo client: it needs --relay-id and has no business next to v2
	if noiseOn || !tlsOn {
		var err error
		rt, err = startRelay(context.Background(), app, store, noiseOn, relayclient.Options{URL: *relayURL, ServerID: *relayID, Echo: *relayEcho, StateDir: dir, Gate: svc.RelayEnabled})
		if err != nil {
			log.Fatalf("relay: %v", err)
		}
	}
	wirePairing(rt, svc)
	svc.RelayTestOrigin = relayTestOrigin(rt, *relayURL)
	svc.RelayLink = relayLinkOf(rt)
	if rt != nil {
		svc.RelayServerID = rt.ServerID()
		svc.RelayBindSigner = rt.BindSigner()
	}
	// Relay v2 (native TLS): off unless asked; runs next to v1 so existing phones keep working.
	tlsRT, err := startRelayTLS(context.Background(), app, store, rt != nil, tlsOn, relayclient.Options{URL: *relayURL, StateDir: dir, Gate: svc.RelayEnabled})
	if err != nil {
		log.Fatalf("relay v2: %v", err)
	}
	wireTLS(tlsRT, rt, svc, *relayURL)

	scheme := "http"
	if tls {
		scheme = "https"
	}
	if store.Enabled() {
		log.Printf("listening on %s://%s/aiagent (%d workspace(s), state %s)", scheme, *listen, len(ws), dir)
	} else {
		log.Printf("listening on %s://%s — switch is OFF, every route answers 404; turn it on with: aiagent enable", scheme, *listen)
	}
	cfg := fiber.ListenConfig{DisableStartupMessage: true}
	if tls {
		cfg.CertFile, cfg.CertKeyFile = *certFile, *keyFile
	}
	if *listen == "systemd" {
		// socket activation: a root-owned unix socket, handed over as fd 3
		ln, err := net.FileListener(os.NewFile(3, "systemd"))
		if err != nil {
			log.Fatalf("--listen systemd needs a socket unit: %v", err)
		}
		if err := app.Listener(ln, cfg); err != nil {
			log.Fatalf("listen: %v", err)
		}
		return
	}
	if err := app.Listen(*listen, cfg); err != nil {
		log.Fatalf("listen: %v", err)
	}
}

// startPreview serves the rooms' pages on their own loopback listener. A bad
// configuration leaves them off and the service running.
func startPreview(svc *world.Service, conf string) {
	cfg, err := world.LoadPreviewConfig(conf)
	if err != nil {
		log.Printf("preview is off: %s: %v", conf, err)
		return
	}
	if cfg == nil {
		return
	}
	p := world.NewPreview(svc, *cfg)
	svc.Preview = p
	if cfg.Host == "" {
		return
	}
	capture := p.EnableCapture(world.CaptureDir, world.ExecRunner{})
	log.Printf("preview on %s (capture: %v)", cfg.Listen, capture)
	go func() { log.Printf("preview stopped: %v", p.Listen()) }()
}

// captureBox runs inside packaging/capture-box.sh.
func captureBox(args []string) {
	if len(args) != 4 {
		log.Fatal("usage: aiagent capture-box CHROMIUM SOCKET PATH OUT (run by packaging/capture-box.sh)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	if err := world.RunCaptureBox(ctx, args[0], args[1], args[2], args[3]); err != nil {
		log.Fatalf("capture: %v", err)
	}
}

// isLoopback reports whether an address binds only to this machine. A bare
// port or an empty host means "all interfaces", which is not loopback.
func isLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func splitList(v string) []string {
	var out []string
	for _, p := range strings.Split(v, ":") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// switchCmd turns the service on or off. It needs no privilege beyond write
// access to the state directory: this service runs as the same user as the
// agents it watches, so there is nothing to escalate to.
func switchCmd(sub string, args []string) {
	fs := flag.NewFlagSet("aiagent "+sub, flag.ExitOnError)
	stateDir := stateDirFlag(fs)
	pairOrigin := fs.String("pair", "", "(enable) also print the pairing link and QR for the mobile app; the origin is this server's https address")
	listen := fs.String("listen", defaultListen, "(enable) the address the running service listens on, for --pair")
	_ = fs.Parse(args)
	if *pairOrigin != "" && sub != "enable" {
		log.Fatalf("--pair is only for enable")
	}

	dir := *stateDir
	if dir == "" {
		dir = world.DefaultStateDir()
	}
	store := world.NewStore(dir)

	if sub == "status" {
		st, err := store.Load()
		if err != nil {
			log.Fatalf("read switch: %v", err)
		}
		if st.Enabled && st.TokenHash != "" {
			fmt.Printf("AI Agent World: ENABLED\nchanged %s by %s\nstate %s\n",
				st.ChangedAt.Local().Format("2006-01-02 15:04"), st.ChangedBy, dir)
		} else {
			fmt.Printf("AI Agent World: disabled   (turn on with: aiagent enable)\nstate %s\n", dir)
		}
		return
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		log.Fatalf("state dir: %v", err)
	}
	auditor, err := audit.Open(filepath.Join(dir, "audit.jsonl"))
	if err != nil {
		log.Fatalf("audit log: %v", err)
	}
	defer auditor.Close()

	actor := "cli"
	if u, err := user.Current(); err == nil {
		actor = "cli:" + u.Username
	}
	if v := os.Getenv("SUDO_USER"); v != "" {
		actor = "cli:" + v
	}

	rpc := "aiagent." + sub
	// Intent first, then the result: a crash between them still leaves a record
	// that someone asked.
	if err := auditor.Write(audit.Record{Event: "intent", RPC: rpc, AdminSub: actor}); err != nil {
		log.Fatalf("audit: %v", err)
	}
	var token string
	switch sub {
	case "enable", "rotate-token":
		token, err = store.Enable(actor)
	case "disable":
		err = store.Disable(actor)
	}
	res := audit.Record{Event: "result", RPC: rpc, AdminSub: actor, Result: "ok"}
	if err != nil {
		res.Result, res.Err = "error", err.Error()
	}
	_ = auditor.Write(res)
	if err != nil {
		log.Fatalf("%s: %v", sub, err)
	}

	if sub == "disable" {
		fmt.Println("AI Agent World: disabled — every route answers 404 and the old token is void.")
		return
	}
	fmt.Printf(`AI Agent World: ENABLED

  token  %s

That token is shown ONCE; only its SHA-256 is stored. Keep it in a password
manager. Start the service with:

  aiagent serve

Replace the token with "aiagent rotate-token"; turn the service off with
"aiagent disable".
`, token)
	if *pairOrigin != "" {
		if err := pairAfterEnable(os.Stdout, "http://"+*listen, token, *pairOrigin); err != nil {
			fmt.Fprintf(os.Stderr, "\nenable is on; the pairing link was not made: %v\n", err)
		}
	}
}

// review files an HTML page for the operator to check in the Testing room.
// It runs as the agent's own user, in the agent's own working directory.
func review(args []string) {
	fs := flag.NewFlagSet("aiagent review", flag.ExitOnError)
	title := fs.String("title", "", "what was done or changed (required)")
	summary := fs.String("summary", "", "short summary shown in the list")
	session := fs.String("session", "", "session id (default: $CLAUDE_CODE_SESSION_ID or $CODEX_SESSION_ID)")
	repo := fs.String("repo", "", "the git checkout the page is about; its last commit is shown as a diff (default: the working directory, when it is a checkout)")
	replaces := fs.String("replaces", "", "review id(s), comma separated, that this page takes the place of, besides the open pages of the same session, repo and branch")
	standalone := fs.Bool("new", false, "keep the earlier pages of the same session, repo and branch open; this page replaces none")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, `usage: aiagent review --title "..." [--summary "..."] [--session ID] [--repo DIR] [--replaces ID | --new] page.html`)
		fmt.Fprintln(os.Stderr, "A page for the same session, repo and branch as earlier open pages replaces them: the reviewer rechecks once and sees what the earlier rounds asked to fix.")
		fmt.Fprintln(os.Stderr, "aiagent adds the verdict buttons and saves review verdicts automatically; do not add your own save / copy-result / restore-code panels to a review page.")
		fmt.Fprintln(os.Stderr, "To enlarge a picture use an in-page overlay (position:fixed; inset:0; closed by ✕ and Esc), not the Fullscreen API, which an iPhone does not have.")
		fs.PrintDefaults()
	}
	_ = fs.Parse(args)
	if fs.NArg() != 1 {
		fs.Usage()
		os.Exit(2)
	}
	page, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		log.Fatalf("read page: %v", err)
	}
	sid, runtime := *session, ""
	if os.Getenv("CLAUDECODE") == "1" {
		runtime = "claudeCode"
	} else if os.Getenv("CODEX_SESSION_ID") != "" || os.Getenv("CODEX_THREAD_ID") != "" || os.Getenv("CODEX_SANDBOX") != "" {
		runtime = "codexCli"
	}
	for _, k := range []string{"CLAUDE_CODE_SESSION_ID", "CODEX_SESSION_ID", "CODEX_THREAD_ID"} {
		if sid == "" {
			sid = os.Getenv(k)
		}
	}
	if sid == "" {
		// Antigravity sets no session variable; the web started it in a tmux
		// session whose name carries the session id.
		if sid = tmuxManagedSessionID(); sid != "" {
			runtime = "agyCli"
		}
	}
	home, _ := os.UserHomeDir()
	cwd, _ := os.Getwd()
	code := reviewCode(*repo, cwd)
	link := world.ReviewLink{New: *standalone}
	for _, id := range strings.Split(*replaces, ",") {
		if id = strings.TrimSpace(id); id != "" {
			link.Replaces = append(link.Replaces, id)
		}
	}
	if link.New && len(link.Replaces) > 0 {
		log.Fatal("review: --new and --replaces cannot be used together")
	}
	id := ""
	r, err := world.FileReviewLinked(home, *title, *summary, sid, runtime, cwd, code, link, page, time.Now())
	if err != nil && spoolable(err) {
		// Inside Claude Code's command sandbox ~/.claude is read-only. The
		// room's own instance files the page from the work folder instead.
		id, err = spoolReview(home, world.SpoolRequest{Title: *title, Summary: *summary, SessionID: sid, Runtime: runtime, Cwd: cwd, Code: code, Replaces: link.Replaces, New: link.New, Page: page})
	}
	if err != nil {
		log.Fatalf("review: %v", err)
	}
	if r != nil {
		id = r.ID
	}
	fmt.Printf("filed review %s — open AI Agent World → ห้องทดสอบ to check it\n", id)
	if sid == "" {
		fmt.Println("note: no session id, so the reply can only be copied (pass --session to let the web send it back)")
	}
}

// tmuxManagedSessionID is the id of the web-started session this command runs
// in, read from the name of its tmux session ("" outside tmux or elsewhere).
func tmuxManagedSessionID() string {
	pane := os.Getenv("TMUX_PANE")
	if os.Getenv("TMUX") == "" || pane == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "tmux", "display-message", "-p", "-t", pane, "#{session_name}").Output()
	if err != nil {
		return ""
	}
	return world.ManagedSessionIDFromTmux(strings.TrimSpace(string(out)))
}

// reviewCode names the commit a review page is about. An explicit --repo that
// is not a usable checkout is an error; the working directory is only a guess.
func reviewCode(repo, cwd string) *world.ReviewCode {
	dir := repo
	if dir == "" {
		dir = cwd
	} else if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	code, err := world.DetectReviewCode(world.RepoGit{R: world.ExecRunner{}}, dir)
	if err != nil {
		if repo != "" {
			log.Fatalf("review: --repo %s: %v", repo, err)
		}
		fmt.Println("note: the page is not tied to a commit (pass --repo <checkout> so the reviewer sees the diff)")
		return nil
	}
	fmt.Printf("code: %s %s..%s (%s)\n", code.Repo, short(code.Base), short(code.Commit), code.BaseRef)
	return code
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// spoolable: the review folder cannot be written here, but the work folder
// may be.
func spoolable(err error) bool {
	return errors.Is(err, syscall.EROFS) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM)
}

func spoolReview(home string, req world.SpoolRequest) (string, error) {
	id, err := world.SpoolReview(home, req)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	r, err := world.SpoolWait(ctx, home, id)
	if err != nil {
		fmt.Fprintf(os.Stderr, "review: left in %s/work/.aiagent/in as %s, but this room's service has not picked it up yet.\n"+
			"It is filed when the service runs; do not file it again. Tell the user if it does not show in the Review view.\n", home, id)
		os.Exit(3)
	}
	if r.Error != "" {
		return "", errors.New(r.Error)
	}
	return r.ReviewID, nil
}

// capture asks the room's own service for screenshots of the room's preview
// page. The admin service makes them in its capture box.
func capture(args []string) {
	fs := flag.NewFlagSet("aiagent capture", flag.ExitOnError)
	wait := fs.Duration("wait", 110*time.Second, "how long to wait for the pictures")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: aiagent capture [--wait 110s]\n\nScreenshots of this room's preview page at 390 and 1440 px, saved in ~/work/.aiagent/captures.")
		fs.PrintDefaults()
	}
	_ = fs.Parse(args)
	if fs.NArg() != 0 {
		fs.Usage()
		os.Exit(2)
	}
	home, _ := os.UserHomeDir()
	id, err := world.SpoolCapture(home)
	if err != nil {
		log.Fatalf("capture: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), *wait)
	defer cancel()
	r, err := world.SpoolWait(ctx, home, id)
	if err != nil {
		fmt.Fprintf(os.Stderr, "capture: no answer yet (request %s). Captures are made only in a room whose admin set up the preview;\n"+
			"if one comes, the pictures appear in %s/work/.aiagent/captures.\n", id, home)
		os.Exit(3)
	}
	if r.Error != "" {
		log.Fatalf("capture: %s", r.Error)
	}
	for _, f := range r.Files {
		fmt.Println(f)
	}
}

// selfUpdateCmd is started by the web page's update button, in a session of
// its own: it pulls, installs and restarts the service that started it.
func selfUpdateCmd(args []string) {
	fs := flag.NewFlagSet("self-update", flag.ExitOnError)
	repo := fs.String("repo", "", "the git checkout to update from")
	to := fs.String("to", "", "the exact upstream commit to install (refuses if upstream moved)")
	relDir := fs.String("release-dir", "", "a downloaded release to verify and install instead of a checkout")
	unit := fs.String("unit", "", "the systemd unit to restart (aiagent@<user>.service)")
	dir := stateDirFlag(fs)
	_ = fs.Parse(args)
	stateDir := *dir
	if stateDir == "" {
		stateDir = world.DefaultStateDir()
	}
	var err error
	if *relDir != "" {
		err = world.RunReleaseUpdate(*relDir, stateDir, *unit)
	} else {
		err = world.RunSelfUpdate(*repo, stateDir, *to)
	}
	if err != nil {
		log.Fatalf("self-update: %v", err)
	}
}

// verifyReleaseCmd checks a downloaded release folder and says which version it
// is; it installs nothing.
func verifyReleaseCmd(args []string) {
	if len(args) != 1 {
		log.Fatal("usage: aiagent verify-release DIR")
	}
	v, err := release.Verify(args[0], runtime.GOOS, runtime.GOARCH, world.ReleasePublicKey())
	if err != nil {
		log.Fatalf("verify-release: %v", err)
	}
	fmt.Printf("ok: aiagent %s for %s/%s is signed by the aiagent release key\n", v.Version, runtime.GOOS, runtime.GOARCH)
	pkgs, err := release.VerifyPackages(args[0], world.ReleasePublicKey())
	if err != nil {
		log.Fatalf("verify-release: %v", err)
	}
	for _, p := range pkgs {
		fmt.Printf("ok: %s matches the signed package list\n", p)
	}
}

// jobDone leaves a marker the room's own service acts on once the session is
// at rest (internal/world/jobdone.go). It types nothing itself.
func jobDone(args []string) {
	fs := flag.NewFlagSet("aiagent job-done", flag.ExitOnError)
	session := fs.String("session", "", "session id (default: $CLAUDE_CODE_SESSION_ID or $CODEX_SESSION_ID)")
	_ = fs.Parse(args)
	sid := *session
	for _, k := range []string{"CLAUDE_CODE_SESSION_ID", "CODEX_SESSION_ID", "CODEX_THREAD_ID"} {
		if sid == "" {
			sid = os.Getenv(k)
		}
	}
	home, _ := os.UserHomeDir()
	cwd, _ := os.Getwd()
	runtime := ""
	if os.Getenv("CLAUDECODE") == "1" {
		runtime = "claudeCode"
	} else if os.Getenv("CODEX_SESSION_ID") != "" || os.Getenv("CODEX_THREAD_ID") != "" {
		runtime = "codexCli"
	}
	if sid == "" {
		if sid = tmuxManagedSessionID(); sid != "" {
			runtime = "agyCli"
		}
	}
	if p := handoffPath(cwd, home); p == "" {
		fmt.Fprintln(os.Stderr, "job-done: no HANDOFF.md in this folder or ~/work: write it first (what is done, what is next)")
	} else if err := recordResume(p, sid, runtime, time.Now()); err != nil {
		fmt.Fprintf(os.Stderr, "job-done: could not record the session id in %s: %v\n", p, err)
	}
	id, err := world.SpoolJobDone(home, sid)
	if err != nil {
		log.Fatalf("job-done: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	r, err := world.SpoolWait(ctx, home, id)
	if err != nil {
		fmt.Fprintf(os.Stderr, "job-done: left in %s/work/.aiagent/in as %s, but this room's service has not picked it up yet; it is honoured for 10 minutes.\n", home, id)
		os.Exit(3)
	}
	if r.Error != "" {
		log.Fatalf("job-done: %s", r.Error)
	}
	fmt.Println("job-done noted: end your turn now; when this session is at rest the service clears it and returns the model to the default")
}

const (
	resumeBegin = "<!-- aiagent:resume -->"
	resumeEnd   = "<!-- /aiagent:resume -->"
)

var resumeIDRE = regexp.MustCompile(`^[A-Za-z0-9-]{8,80}$`)

// handoffPath is the HANDOFF.md the agent just wrote: in the work folder, else
// the room's ~/work. "" when there is none (nothing is created).
func handoffPath(cwd, home string) string {
	for _, d := range []string{cwd, filepath.Join(home, "work")} {
		p := filepath.Join(d, "HANDOFF.md")
		if fi, err := os.Lstat(p); err == nil && fi.Mode().IsRegular() {
			return p
		}
	}
	return ""
}

// recordResume puts the id of the session about to be cleared into HANDOFF.md,
// replacing an earlier block. /clear starts a new empty session and leaves the
// old one resumable, but `--continue` picks the new one; this says which old
// one holds the full conversation.
func recordResume(path, sid, runtime string, now time.Time) error {
	if !resumeIDRE.MatchString(sid) {
		return errors.New("no session id to record")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	text := string(b)
	if i := strings.Index(text, resumeBegin); i >= 0 {
		if j := strings.Index(text[i:], resumeEnd); j >= 0 {
			text = strings.TrimRight(text[:i]+text[i+j+len(resumeEnd):], "\n") + "\n"
		}
	}
	cmd := "claude --resume " + sid
	if runtime == "codexCli" {
		cmd = "codex resume " + sid
	}
	block := fmt.Sprintf("\n%s\n## Resume\n- Session before the clear: %s (%s)\n- Full old conversation: `%s` (a /clear keeps it; the new session starts empty and reads this file)\n%s\n",
		resumeBegin, sid, now.UTC().Format("2006-01-02 15:04 UTC"), cmd, resumeEnd)
	return os.WriteFile(path, []byte(text+block), 0o600)
}
