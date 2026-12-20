#!/bin/sh
# packaging/install-skills.sh DIR — copy each skill (a folder holding SKILL.md)
# from DIR to ~/.claude/skills. Skills only: no memory, settings, credentials or
# transcripts, so one project's context never reaches another machine. A skill
# already there is kept. Only DIR's direct children are considered, which leaves
# out skills/synced, the ones Claude Code syncs per account. The base skills this
# repository ships in packaging/skills (pm-base, lean-work, send-review, right-model, tdd-loop, diagnose-bug,
# self-review, security-check, safe-git, check-frontend, receiving-review, finish-branch,
# frontend-design, ux-ui, choose-flow, create-art-assets, token-budget) are installed the same way.
set -eu
src="${1:?usage: install-skills.sh DIR}"
here=$(cd "$(dirname "$0")" && pwd)
dst="$HOME/.claude/skills"
mkdir -p "$dst"
for d in "$src"/*/ "$here"/skills/*/; do
	[ -f "$d/SKILL.md" ] || continue
	n=$(basename "$d")
	if [ -e "$dst/$n" ]; then
		echo "skill $n: already there, kept"
	else
		cp -R "$d" "$dst/$n"
		echo "skill $n: installed"
	fi
done

# The shared agent definitions (finder, runner): room-share.py shares
# ~/.claude/agents with every room, like the skills. Kept if already there.
mkdir -p "$HOME/.claude/agents"
for f in "$here"/agents/*.md; do
	[ -f "$f" ] || continue
	n=$(basename "$f")
	if [ -e "$HOME/.claude/agents/$n" ]; then
		echo "agent $n: already there, kept"
	else
		cp "$f" "$HOME/.claude/agents/$n"
		echo "agent $n: installed"
	fi
done
