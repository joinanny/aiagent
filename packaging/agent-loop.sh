#!/bin/bash
# packaging/agent-loop.sh NAME — keep one Claude session open in this tmux
# window. It starts signed out too, so the user sees their session at once; when
# a sign-in lands (made from the web) it is restarted to pick it up. Later runs
# continue the same conversation, so a name the user chose is kept.
# Job control (-m) puts claude in the foreground group, which is how the
# service knows the pane runs an agent.
set -m
trap "exit 0" TERM HUP
name="${1:?}"
# What every room knows: skills and a CLAUDE.md the admin keeps in one
# root-owned place. Links, so an update there reaches every room; a file the
# user made under the same name is left alone.
room=/usr/local/share/aiagent/room
mkdir -p "$HOME/.claude/skills"
for d in "$room"/skills/*/; do
	[ -f "$d/SKILL.md" ] || continue
	t="$HOME/.claude/skills/$(basename "$d")"
	[ -e "$t" ] && [ ! -L "$t" ] || ln -sfn "${d%/}" "$t"
done
# the shared agent definitions (finder, runner), linked the same way
mkdir -p "$HOME/.claude/agents"
for f in "$room"/agents/*.md; do
	[ -f "$f" ] || continue
	t="$HOME/.claude/agents/$(basename "$f")"
	[ -e "$t" ] && [ ! -L "$t" ] || ln -sfn "$f" "$t"
done
# the shared slash commands (done.md): Claude Code commands and Codex custom prompts
for d in "$HOME/.claude/commands" "$HOME/.codex/prompts"; do
	mkdir -p "$d"
	for f in "$room"/commands/*.md; do
		[ -f "$f" ] || continue
		t="$d/$(basename "$f")"
		[ -e "$t" ] && [ ! -L "$t" ] || ln -sfn "$f" "$t"
	done
done
if [ -f "$room/CLAUDE.md" ] && { [ ! -e "$HOME/.claude/CLAUDE.md" ] || [ -L "$HOME/.claude/CLAUDE.md" ]; }; then
	ln -sfn "$room/CLAUDE.md" "$HOME/.claude/CLAUDE.md"
fi

# roomrules:begin
# The admin's rules for this room (an admin sets them per user token in
# aiagent; room-share.py writes the file, owned by root, 0640, group the
# room's: this room reads it and cannot change it). Claude gets it in its
# system prompt on every start; Antigravity reads ~/.gemini/GEMINI.md, which
# this loop writes (room_gemini). Read again at every start; a change restarts
# the session (watch_rules).
rules_file=${AIAGENT_ROOM_RULES:-/usr/local/share/aiagent/room/rules/$(id -un).md}
# What every room's Antigravity is given besides (v1.29.2): the shared skills
# index and base rules (ROOM/AGENTS.md), or in a room with rules its own file,
# the rules above that text (ROOM/gemini/<room>.md). Both are root's and
# read-only here. Not part of rules_state: a new skill restarts nothing.
agents_file=${AIAGENT_ROOM_AGENTS:-/usr/local/share/aiagent/room/AGENTS.md}
gemini_file=${AIAGENT_ROOM_GEMINI:-/usr/local/share/aiagent/room/gemini/$(id -un).md}
gemini_want=""
room_rules() {
	rules=()
	gemini_want=""
	if [ -f "$rules_file" ] && [ -r "$rules_file" ]; then
		# snapshot off: a continued conversation would otherwise keep the
		# system prompt it recorded first, without these rules or with old ones
		rules=(--append-system-prompt-file "$rules_file" --system-prompt-snapshot off)
		gemini_want=$rules_file
		[ -f "$gemini_file" ] && [ -r "$gemini_file" ] && gemini_want=$gemini_file
	elif [ -f "$agents_file" ] && [ -r "$agents_file" ]; then
		gemini_want=$agents_file
	fi
	room_gemini "$gemini_want"
	return 0
}
# room_gemini SOURCE: ~/.gemini/GEMINI.md is a file this loop writes (v1.30.0):
# root's text (SOURCE) first, then the user's own notes, which stay in effect.
# The user's notes live in GEMINI.md.user: a GEMINI.md of the user's is moved
# there (added to what is there), and the generated file says so in its first
# line, which is also how this loop knows its own file. v1.29.2 linked
# GEMINI.md to root's text and left the notes aside, out of effect; that link
# is replaced here. With no SOURCE the user's notes are GEMINI.md again.
gemini_mark='<!-- aiagent: generated for this room at each start. Edits here are lost; keep your own notes in ~/.gemini/GEMINI.md.user -->'
room_gemini() {
	local want="$1" g="$HOME/.gemini/GEMINI.md" u="$HOME/.gemini/GEMINI.md.user" mine=0 now
	if [ -L "$g" ]; then
		now=$(readlink "$g")
		if [ "$now" = "$rules_file" ] || [ "$now" = "$gemini_file" ] || [ "$now" = "$agents_file" ]; then
			rm -f "$g"
		fi
	elif [ -f "$g" ] && [ "$(head -n 1 "$g" 2>/dev/null)" = "$gemini_mark" ]; then
		mine=1
	fi
	if [ -z "$want" ]; then
		# nothing shared: a file of ours goes, the user's notes are theirs again
		[ "$mine" = 1 ] && rm -f "$g"
		[ ! -e "$g" ] && [ ! -L "$g" ] && [ -f "$u" ] && mv -f "$u" "$g"
		return 0
	fi
	mkdir -p "$HOME/.gemini" || return 0
	if [ "$mine" = 0 ] && { [ -e "$g" ] || [ -L "$g" ]; }; then
		# the user's own file (or their link): its text joins their notes
		if [ -s "$u" ]; then
			{ printf '\n'; cat "$g"; } >>"$u" 2>/dev/null && rm -f "$g"
		else
			mv -f "$g" "$u"
		fi
	fi
	{
		printf '%s\n\n' "$gemini_mark"
		cat "$want"
		if [ -s "$u" ]; then
			printf '\n\n# Your own notes (from ~/.gemini/GEMINI.md.user)\n\nThey apply wherever they do not go against the text above, which is binding.\n\n'
			cat "$u"
		fi
	} >"$g.tmp.$$" 2>/dev/null || { rm -f "$g.tmp.$$"; return 0; }
	if cmp -s "$g.tmp.$$" "$g" && [ ! -L "$g" ]; then
		rm -f "$g.tmp.$$"
	else
		mv -f "$g.tmp.$$" "$g"
	fi
	return 0
}
# watch_gemini: while the session runs, keep GEMINI.md current: a new skill
# (root's text) or an edit of the user's notes reaches Antigravity's next
# session without a restart of this one.
watch_gemini() {
	while sleep "${AIAGENT_GEMINI_POLL:-30}"; do room_gemini "$gemini_want"; done
}
# rules_state: what the rules file holds now ("none" without one).
# watch_rules STATE PID: once an admin changes or removes this room's rules
# (room-share.py rewrites the file only when its text changes), end PID's
# claude so the loop starts it again with them, as watch_login does for the
# account. Only this room's file.
rules_state() { cksum <"$rules_file" 2>/dev/null || echo none; }
watch_rules() {
	while [ "$(rules_state)" = "$1" ]; do sleep "${AIAGENT_LOGIN_POLL:-3}"; done
	pkill -TERM -x -P "$2" claude
}
# roomrules:end

# owntoken:begin
# The room's Claude runs on what ~/.claude/.credentials.json holds: the
# room's own sign-in, or the root admin's handed down to it while the room's
# "use my own AI accounts" switch is off (aiagent room-env-sync, marked by
# ~/.claude/.aiagent-inherited). A token in the environment (an
# /etc/aiagent/claude.env left from before v1.25.0) would go before both, so
# it is never used.
claude_state() {
	if [ -e "$HOME/.claude/.aiagent-inherited" ]; then
		echo root
	elif grep -q '"accessToken"[[:space:]]*:[[:space:]]*"[^"]' "$HOME/.claude/.credentials.json" 2>/dev/null; then
		echo own
	else
		echo none
	fi
}
# watch_login STATE PID: once the room moves between root's login and its
# own (the switch), or its own sign-in comes or goes (made from the web), end
# PID's claude so the loop starts it again on the account now in use. Root's
# next token (every few hours) is no switch: Claude Code rereads the file.
# Only this room's: it reads only this home.
watch_login() {
	while [ "$(claude_state)" = "$1" ]; do sleep "${AIAGENT_LOGIN_POLL:-3}"; done
	pkill -TERM -x -P "$2" claude
}
claude_env() {
	unset CLAUDE_CODE_OAUTH_TOKEN
	return 0
}
# owntoken:end
claude_env

# Commands the agent runs do not get the sign-in token in their environment,
# and it is told not to read where secrets live. The account's own files and
# the firewall are what really bound it; this stops an agent being talked into it.
export CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=1
set --
[ -f "$room/settings.json" ] && set -- --settings "$room/settings.json"

# autoapprove:begin
# The admin's autoApproveStart switch, published by the service in
# /run/aiagent-room/autoapprove ("0" = off). A missing, empty or unreadable
# file means on, as before the switch existed.
aa_file=${AIAGENT_AUTOAPPROVE_FILE:-/run/aiagent-room/autoapprove}
autoapprove_on() { [ "$(head -c 1 "$aa_file" 2>/dev/null)" != 0 ]; }
# autoapprove:end

# Nobody sits at a room's terminal to answer a permission prompt, so while the
# switch is on the CLI decides itself (auto mode); what the room may touch is
# bounded by its OS user, the settings above and the firewall. The flag is
# worked out again on every start (see the loop), so a change of the switch
# reaches the next start of the CLI. A conversation that is continued may come
# back in the mode it last had when the switch is off.

# The admin's room default model (claudeNew); users without Business Mode cannot change it.
model() {
	local m
	m=$(head -c 64 /run/aiagent-room/model 2>/dev/null)
	# LC_ALL=C in the subshell: under a UTF-8 locale [a-z] can match other letters
	(LC_ALL=C; [[ "$m" =~ ^[a-z0-9][a-z0-9._-]{0,63}$ ]]) || m=claude-haiku-5-5
	printf %s "$m"
}
# subagent:begin
# Sub-agent model of every sub-agent this room's Claude starts
# (CLAUDE_CODE_SUBAGENT_MODEL, Claude Code 2.1.x). Read at each start, like
# model(). Cap off (the file empty or missing): the small tier is the default
# and CLAUDE_CODE_SUBAGENT_MODEL_FORCE is not set, on purpose, so a call that
# names a model (`model:` on the Agent tool) still wins. Cap on (the admin's
# sub-agent cap, /run/aiagent-room/subagent-cap): the cap is the model and
# FORCE=1, so every sub-agent runs exactly the cap. A file that does not hold
# a model id is read as off; its text is only matched, never run.
sa_model_file=${AIAGENT_SUBAGENT_MODEL_FILE:-/run/aiagent-room/subagent-model}
sa_cap_file=${AIAGENT_SUBAGENT_CAP_FILE:-/run/aiagent-room/subagent-cap}
subagent_id() {
	local m
	m=$(head -c 64 "$1" 2>/dev/null)
	# LC_ALL=C in the subshell: under a UTF-8 locale [a-z] can match other letters
	(LC_ALL=C; [[ "$m" =~ ^[a-z0-9][a-z0-9._-]{0,63}$ ]]) || m=
	printf %s "$m"
}
subagent_env() {
	local cap m
	cap=$(subagent_id "$sa_cap_file")
	if [ -n "$cap" ]; then
		export CLAUDE_CODE_SUBAGENT_MODEL=$cap CLAUDE_CODE_SUBAGENT_MODEL_FORCE=1
		return 0
	fi
	m=$(subagent_id "$sa_model_file")
	export CLAUDE_CODE_SUBAGENT_MODEL=${m:-claude-haiku-5-5}
	unset CLAUDE_CODE_SUBAGENT_MODEL_FORCE
}
# subagent:end
# compact:begin
# Context cap (the admin's setting, /run/aiagent-room/compact-window): the
# tokens at which this room's Claude compacts itself
# (CLAUDE_CODE_AUTO_COMPACT_WINDOW). Read at each start. A file that is empty,
# missing or not a number from 100000 to 1000000 is off, and the variable is
# unset; its text is only matched, never run.
cw_file=${AIAGENT_COMPACT_WINDOW_FILE:-/run/aiagent-room/compact-window}
compact_env() {
	local n
	n=$(head -c 16 "$cw_file" 2>/dev/null)
	if (LC_ALL=C; [[ "$n" =~ ^[1-9][0-9]{5,6}$ ]]) && [ "$n" -ge 100000 ] && [ "$n" -le 1000000 ]; then
		export CLAUDE_CODE_AUTO_COMPACT_WINDOW=$n
	else
		unset CLAUDE_CODE_AUTO_COMPACT_WINDOW
	fi
}
# compact:end
signed_in() { claude auth status >/dev/null 2>&1; }

# settle: once the CLI is up, put it where a room must be. The CLI does not
# always honour --permission-mode when it continues a conversation, and a
# conversation it moved to a background job comes back under a derived name.
# Both are fixed the way a person would: Shift+Tab until it says auto mode,
# and /rename. Only at start, only at the idle prompt.
settle() {
	[ -n "${TMUX_PANE:-}" ] || return 0
	local i screen pid
	for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20; do
		sleep 3
		screen=$(tmux capture-pane -p -t "$TMUX_PANE" 2>/dev/null) || return 0
		case "$screen" in
		*"auto mode on"*) break ;;
		*"Esc to cancel"* | *"Enter to confirm"* | *"esc to interrupt"*) ;; # a question or a turn: leave it
		# Shift+Tab toward auto mode only while the switch is on; with it off the
		# CLI is up in the mode it chose, so stop waiting and go on
		*"manual mode on"* | *"accept edits on"* | *"plan mode on"*) autoapprove_on && tmux send-keys -t "$TMUX_PANE" BTab || break ;;
		esac
	done
	pid=$(pgrep -P "$1" -x claude | head -1)
	[ -n "$pid" ] && [ -f "$HOME/.claude/sessions/$pid.json" ] || return 0
	grep -q "\"name\": *\"$name\"" "$HOME/.claude/sessions/$pid.json" && return 0
	case "$(tmux capture-pane -p -t "$TMUX_PANE" 2>/dev/null)" in
	*"esc to interrupt"* | *"Esc to cancel"*) return 0 ;;
	esac
	# A message may be in the box, pasted but not submitted yet: typing after it
	# would send the two as one.
	[ -z "$(boxtext)" ] || return 0
	tmux send-keys -t "$TMUX_PANE" -l -- "/rename $name"
	sleep 0.5
	[ "$(boxtext)" = "/rename$name" ] && tmux send-keys -t "$TMUX_PANE" Enter
}

# boxtext: what the input box holds, without spaces and without the dim
# suggestion an empty box shows.
boxtext() {
	local esc=$'\033'
	tmux capture-pane -e -p -t "$TMUX_PANE" 2>/dev/null |
		sed -e "s/$esc\[2m\($esc\[[0-9;]*m\)*[^$esc]*//g" -e "s/$esc\[[0-9;]*m//g" |
		sed -n 's/^❯//p' | tail -n 1 | sed 's/\xc2\xa0//g; s/[[:space:]]//g'
}
while :; do
	claude_env
	subagent_env
	compact_env
	room_rules
	rs=$(rules_state)
	watch_rules "$rs" $$ </dev/null >/dev/null 2>&1 &
	rwatch=$!
	watch_gemini </dev/null >/dev/null 2>&1 &
	gwatch=$!
	mode=()
	autoapprove_on && mode=(--permission-mode auto)
	if signed_in; then
		settle $$ </dev/null >/dev/null 2>&1 &
		# a sign-in or sign-out of this room's own Claude restarts it at once
		st=$(claude_state)
		watch_login "$st" $$ </dev/null >/dev/null 2>&1 &
		lwatch=$!
		if compgen -G "$HOME/.claude/projects/*/*.jsonl" >/dev/null; then
			# a continue ended by that restart (or a rules change) is not a
			# failed continue: the loop starts it again on the new account or
			# rules, not a new conversation
			claude "$@" "${rules[@]}" "${mode[@]}" --model "$(model)" --continue || { [ "$(claude_state)" = "$st" ] && [ "$(rules_state)" = "$rs" ] && claude "$@" "${rules[@]}" "${mode[@]}" --model "$(model)" -n "$name"; }
		else
			claude "$@" "${rules[@]}" "${mode[@]}" --model "$(model)" -n "$name"
		fi
		kill -- -"$lwatch" 2>/dev/null || kill "$lwatch" 2>/dev/null
	else
		(until signed_in; do sleep 3; done; sleep 1; pkill -TERM -x -P $$ claude) </dev/null >/dev/null 2>&1 &
		watcher=$!
		claude "$@" "${rules[@]}" "${mode[@]}" --model "$(model)" -n "$name"
		kill -- -"$watcher" 2>/dev/null || kill "$watcher" 2>/dev/null
	fi
	kill -- -"$rwatch" 2>/dev/null || kill "$rwatch" 2>/dev/null
	kill -- -"$gwatch" 2>/dev/null || kill "$gwatch" 2>/dev/null
	sleep 2
done
