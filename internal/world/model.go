// internal/aiagent/model.go
package world

import "time"

// Session status values. They are DERIVED from observed evidence only:
//
//	running  — process proven alive AND its CLI reports work in progress
//	idle     — process proven alive, CLI waiting for input
//	ended    — no live process holds the session (exited); history only
//
// A session is never reported "completed" here: process exit is not proof
// of a successful task. Task outcome lives on agcmd eng runs (self-reported,
// labelled as such).
const (
	StatusRunning = "running"
	StatusIdle    = "idle"
	StatusEnded   = "ended"
)

// Activity types the UI maps to rooms. Classified server-side from tool
// names / command keywords; tool inputs are never sent to the browser.
const (
	ActivityCodeEdit = "codeEdit"
	ActivityTestRun  = "testRun"
	ActivityDeploy   = "deploy"
	ActivityResearch = "research"
	ActivityCommand  = "command"
	ActivityPlanning = "planning"
	ActivityIdle     = "idle"
	ActivityUnknown  = "unknown"
)

// Usage is cumulative token usage for a session. Complete=false means the
// transcript is still being counted (large files are read incrementally) and
// the numbers are a lower bound the UI must not present as final.
type Usage struct {
	InputTokens  int64  `json:"inputTokens"`
	OutputTokens int64  `json:"outputTokens"`
	CachedTokens int64  `json:"cachedTokens"`
	Complete     bool   `json:"complete"`
	Source       string `json:"source"`
}

// PRLink is a pull request the CLI recorded for the session.
type PRLink struct {
	Number     int    `json:"number"`
	URL        string `json:"url"`
	Repository string `json:"repository"`
}

// TimelineItem is one tool step (name + classification only, no content).
type TimelineItem struct {
	At           time.Time `json:"at"`
	Tool         string    `json:"tool"`
	ActivityType string    `json:"activityType"`
}

// Session is one AI CLI session observed on this host.
type Session struct {
	SessionID   string `json:"sessionId"`
	RuntimeType string `json:"runtimeType"` // claudeCode | codexCli
	ProviderID  string `json:"providerId"`  // anthropic | openai
	DisplayName string `json:"displayName"`
	// OriginalName is the name the agent CLI gave this session, present only
	// when the operator has renamed it (names.go), so the UI can offer it back.
	OriginalName string `json:"originalName,omitempty"`
	Owner        string `json:"owner"`
	// CreatedBy and CreatedByRole name who opened this session from the web
	// or app (user / duty / admin); absent for one opened elsewhere or
	// before v1.29.0 (userrules.go).
	CreatedBy     string `json:"createdBy,omitempty"`
	CreatedByRole string `json:"createdByRole,omitempty"`
	// RemoteWorkspace is the machine and folder this session works on over
	// ssh, when it was opened that way (remotews.go).
	RemoteWorkspace *RemoteWorkspace `json:"remoteWorkspace,omitempty"`
	// Room is the OS-user room whose own instance serves this session ("" = the
	// main service's own). Set on the admin's list only; the web sends a room's
	// Codex model change there (X-Aiagent-As).
	Room string `json:"room,omitempty"`
	// Capabilities is what this session can do (shell, files, vision, image,
	// handback): its CLI kind adjusted by the admin per room (capabilities.go).
	Capabilities []string `json:"capabilities,omitempty"`
	// Role is what the admin sees on the card: "admin" for a session on the
	// guard's admin list (protected.json), else its room's duty. Admin only.
	Role string `json:"role,omitempty"`
	// Pinnable marks a session of the main service itself, which the admin
	// can put on the guard's list by hand (POST /sessions/:id/admin). Admin only.
	Pinnable bool `json:"pinnable,omitempty"`
	// PM marks the session that is this machine's PM (pm_session.go). Admin only.
	PM        bool   `json:"pm,omitempty"`
	Cwd       string `json:"cwd"`
	RepoID    string `json:"repoId"`
	Workspace string `json:"workspace,omitempty"`
	// DispatchVia names the agcmd workspace whose tmux agent pane IS this
	// session's process (pid descends from the pane). Only then does sending
	// work from the web reach this exact session.
	DispatchVia  string     `json:"dispatchVia,omitempty"`
	GitBranch    string     `json:"gitBranch,omitempty"`
	Title        string     `json:"title,omitempty"`
	Status       string     `json:"status"`
	Live         bool       `json:"live"`
	LiveEvidence string     `json:"liveEvidence"`
	Pid          int        `json:"pid,omitempty"`
	ActivityType string     `json:"activityType"`
	LastTool     string     `json:"lastTool,omitempty"`
	StartedAt    *time.Time `json:"startedAt,omitempty"`
	LastEventAt  *time.Time `json:"lastEventAt,omitempty"`
	// SystemTurn: the latest turn was started by a message Claude Code put
	// there itself (a background task's notification, a sub-agent's
	// hand-back), not by a person. Its end is not pushed as "done".
	SystemTurn bool  `json:"systemTurn,omitempty"`
	Usage      Usage `json:"usage"`
	// Look is the character chosen for this session, the same for everyone.
	Look string `json:"look,omitempty"`
	// Prompt is a question on the agent's screen that the web can answer.
	Prompt *Prompt `json:"prompt,omitempty"`
	// LastError is the CLI's own failure on its terminal that the session has
	// not answered since (quota, login, rate, network, model; clierror.go).
	LastError *CLIError `json:"lastError,omitempty"`
	// Protected marks an admin's session: users see that it exists, no more.
	Protected bool `json:"protected,omitempty"`
	// ReadOnly marks a teammate's session: its chat can be read, nothing else.
	ReadOnly bool `json:"readOnly,omitempty"`
	// Kind is Claude Code's own session kind ("bg" | "interactive").
	Kind string `json:"kind,omitempty"`
	// AgentState is the agent-view state from `claude agents --json`
	// (working | blocked | done) when the daemon knows this session.
	AgentState string `json:"agentState,omitempty"`
	// StopVia is the supported way the web may stop this agent:
	// "claudeStop" (`claude stop <id>`, conversation kept) or "agcmdRestart"
	// (`agcmd restart <workspace>` for a CLI running in a agcmd tmux pane).
	// Empty → StopBlocked explains why it must be stopped where it runs.
	StopVia     string `json:"stopVia,omitempty"`
	StopBlocked string `json:"stopBlocked,omitempty"`
	// MessageVia: "agcmd" | "relay" — how the web can type to THIS session.
	MessageVia     string `json:"messageVia,omitempty"`
	MessageBlocked string `json:"messageBlocked,omitempty"`
	// Resumable: a finished Claude Code session of this machine that a message
	// wakes first (relay.go WakeSession). True only while the session is not
	// Live and the message route may start it; omitted otherwise.
	Resumable bool `json:"resumable,omitempty"`
	// ResumeFirst: for the admin only, a finished session that would be
	// Resumable but is protected. A message never wakes it; POST
	// /sessions/:id/resume does, and then it takes messages.
	ResumeFirst bool `json:"resumeFirst,omitempty"`
	// entrypoint is how a Claude Code session was started ("cli", "sdk-ts", ...),
	// read from its transcript; empty when the transcript does not say.
	entrypoint string
	// sidechain: the transcript is a sub-agent's (never listed as a session)
	sidechain bool
	PRs       []PRLink `json:"prs,omitempty"`
	// SubAgents are the sub-agents this session launched (Agent tool), newest
	// first, at most subMax; SubAgentTally counts every one of them. A
	// sub-agent is never a session of its own.
	SubAgents     []SubAgent     `json:"subAgents,omitempty"`
	SubAgentTally *SubAgentTally `json:"subAgentTally,omitempty"`
	// ParentSession is the session that opened this one (childsessions.go);
	// such a session is folded under its parent: Children lists it there,
	// newest first, and ChildTally counts them.
	ParentSession string         `json:"parentSession,omitempty"`
	Children      []ChildSession `json:"childSessions,omitempty"`
	ChildTally    *ChildTally    `json:"childTally,omitempty"`
	Watches       []Watch        `json:"watches,omitempty"`
	LastCI        *Watch         `json:"lastCI,omitempty"`
	// CLIVersion is the Claude Code this session's process runs. CLIOutdated
	// and CLIInstalled are set when the installed one is newer; CLIRestart is
	// then "ready" or "busy" when the web can restart it (cli_restart.go).
	CLIVersion   string `json:"cliVersion,omitempty"`
	CLIInstalled string `json:"cliInstalled,omitempty"`
	CLIOutdated  bool   `json:"cliOutdated,omitempty"`
	CLIRestart   string `json:"cliRestart,omitempty"`
	// Model is the model id of the session's latest reply (e.g. claude-opus-5-5).
	Model string `json:"model,omitempty"`
	// ModelRevert is the latest automatic return of this session's model to
	// its default (modelrevert.go), for a day.
	ModelRevert *ModelRevert `json:"modelRevert,omitempty"`
	// Doing is a background job's live one-line status ("what it is doing
	// now"), from ~/.claude/jobs/<short>/timeline.jsonl. Progress notes the
	// agent writes between tool calls are streamed, not saved, so this is the
	// closest on-disk signal.
	Doing *JobDoing `json:"doing,omitempty"`
	// Commands counts the commands sent to this session by a person (human) and
	// by the PM (pm), since aiagent started counting. Omitted when both are 0.
	Commands *CommandCounts `json:"commands,omitempty"`

	timeline   []TimelineItem
	sourcePath string
	// jobID is a background job's short id (registry jobId); see adminlist.go.
	jobID string
	// procStart is the live process's start time (registry procStart); with
	// Pid it names one Claude Code process across /clear (adminlist.go).
	procStart string
	// the transcript ends inside a turn (see transcriptState.turnInProgress)
	turnInProgress bool
	home           string
	parked         bool
	parkedJob      string
	inPane         string
	managedTmux    string
}

// Decision is a agcmd eng question waiting for a human.
type Decision struct {
	Question string   `json:"question"`
	Options  []string `json:"options"`
}

// Run is a agcmd eng run (mission). Status is SELF-REPORTED by the agent or an
// operator through agcmd; Lost is derived (RUNNING but its tmux session gone).
type Run struct {
	ID          string    `json:"id"`
	Task        string    `json:"task"`
	Workspace   string    `json:"workspace"`
	TmuxSession string    `json:"tmuxSession"`
	Status      string    `json:"status"`
	CreatedAt   string    `json:"createdAt"`
	UpdatedAt   string    `json:"updatedAt"`
	Decision    *Decision `json:"decision,omitempty"`
	TmuxAlive   bool      `json:"tmuxAlive"`
	Lost        bool      `json:"lost"`
}

// Workspace is a agcmd workspace an operator may dispatch to.
type Workspace struct {
	Name         string     `json:"name"`
	TmuxSession  string     `json:"tmuxSession"`
	Dir          string     `json:"dir"`
	Model        string     `json:"model,omitempty"`
	DirExists    bool       `json:"dirExists"`
	TmuxAlive    bool       `json:"tmuxAlive"`
	AgentCommand string     `json:"agentCommand,omitempty"`
	AgentReady   bool       `json:"agentReady"`
	LastActivity *time.Time `json:"lastActivity,omitempty"`
}

// EndedSession is a session this service opened (+ New session, or a
// mission's fallback) whose agent is no longer running. It stays listed, with
// what the user knows it by and how it ended, until the user removes it: a
// session that simply vanished left the owner nothing to go on.
type EndedSession struct {
	SessionID     string `json:"sessionId"`
	DisplayName   string `json:"displayName"`
	CreatedBy     string `json:"createdBy,omitempty"`
	CreatedByRole string `json:"createdByRole,omitempty"`
	// RemoteWorkspace: see Session
	RemoteWorkspace *RemoteWorkspace `json:"remoteWorkspace,omitempty"`
	Provider        string           `json:"provider"` // claude | codex | agy
	Model           string           `json:"model,omitempty"`
	Workspace       string           `json:"workspace"`
	WorkDir         string           `json:"workDir"`
	Branch          string           `json:"branch,omitempty"`
	TmuxSession     string           `json:"tmuxSession"` // for Details only, never the label
	// ExitStatus is tmux's #{pane_dead_status}; nil when tmux did not say.
	ExitStatus *int `json:"exitStatus,omitempty"`
	// Gone: the tmux session itself no longer exists (a reboot, a tmux
	// server restart, or a session opened before panes were kept), so
	// there is no screen to read.
	Gone bool `json:"gone"`
	// Command is what the pane runs when it is alive but not an agent.
	Command   string     `json:"command,omitempty"`
	LastLines []string   `json:"lastLines,omitempty"`
	StartedAt *time.Time `json:"startedAt,omitempty"`
}

// Quota is one provider allowance reading. Confidence is "actual" only when
// the provider itself reported it; otherwise "unknown" or "stale" and the
// percent fields stay nil — never estimated.
type Quota struct {
	ProviderID       string     `json:"providerId"`
	Mode             string     `json:"mode"` // normal | eco | critical | reserve | guarded
	Confidence       string     `json:"confidence"`
	UsedPercent      *float64   `json:"usedPercent"`
	RemainingPercent *float64   `json:"remainingPercent"`
	WindowMinutes    int        `json:"windowMinutes,omitempty"`
	ResetsAt         *time.Time `json:"resetsAt,omitempty"`
	ObservedAt       *time.Time `json:"observedAt,omitempty"`
	PlanType         string     `json:"planType,omitempty"`
	Source           string     `json:"source"`
	Pace             *QuotaPace `json:"pace,omitempty"`
}

// Summary is the "today" counter row.
type Summary struct {
	Running          int `json:"running"`
	NeedsInput       int `json:"needsInput"`
	Completed        int `json:"completed"`
	Idle             int `json:"idle"`
	WaitingApproval  int `json:"waitingApproval"`
	Lost             int `json:"lost"`
	EndedToday       int `json:"endedToday"`
	RunsDoneToday    int `json:"runsDoneToday"`
	RunsAbortedToday int `json:"runsAbortedToday"`
}

// Snapshot is the whole monitored state at one instant.
// RoomWorkspace is a workspace of a room's own instance, as the admin's
// new-session form lists it.
type RoomWorkspace struct {
	Room      string `json:"room"`
	Name      string `json:"name"`
	Dir       string `json:"dir"`
	DirExists bool   `json:"dirExists"`
}

type Snapshot struct {
	GeneratedAt time.Time `json:"generatedAt"`
	Host        string    `json:"host"`
	Version     string    `json:"version"`
	Summary     Summary   `json:"summary"`
	Sessions    []Session `json:"sessions"`
	// FoldedSessions are the child sessions folded under their parent
	// (childsessions.go): not rows of the list, but their own page opens
	// from the parent.
	FoldedSessions []Session   `json:"foldedSessions,omitempty"`
	Runs           []Run       `json:"runs"`
	Workspaces     []Workspace `json:"workspaces"`
	// RoomWorkspaces are the rooms' workspaces an admin may open a new
	// session in (X-Aiagent-As: room), on an --os-users host; never a user's.
	RoomWorkspaces []RoomWorkspace `json:"roomWorkspaces,omitempty"`
	// RemoteWorkspace is the viewed room's remote workspace, when it has one;
	// RoomRemotes is every room's, for an admin (remotews.go).
	// (the first entry, as v1.32.8 had it; RemoteWorkspaces is the list)
	RemoteWorkspace  *RemoteWorkspace             `json:"remoteWorkspace,omitempty"`
	RemoteWorkspaces []RemoteWorkspace            `json:"remoteWorkspaces,omitempty"`
	RoomRemotes      map[string][]RemoteWorkspace `json:"roomRemotes,omitempty"`
	// RuleRequests is how many rule change requests wait for an admin
	// (userrules.go). Admins only.
	RuleRequests int `json:"ruleRequests,omitempty"`
	// EndedSessions are spawned sessions whose agent has stopped.
	EndedSessions []EndedSession `json:"endedSessions"`
	Quotas        []Quota        `json:"quotas"`
	Warnings      []string       `json:"warnings"`
	// Pending is what the web asked to send to an agent that was busy; the
	// service types each one in as soon as its session is free (outbox.go).
	Pending []Pending `json:"pending,omitempty"`
	// Sent is the status of each message recently sent to a session
	// (sent.go), without its text; GET /sessions/:id/sent has the text.
	Sent []SentStatus `json:"sent,omitempty"`
}
