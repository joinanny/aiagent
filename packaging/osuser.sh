#!/bin/bash
# packaging/osuser.sh add|del|isolate NAME — the OS user behind one user token.
# Only ever touches users in the group aiagent-users, which only "add" fills.
set -euo pipefail
act="${1:?}"; name="${2:?}"
[[ "$name" =~ ^[a-z][a-z0-9-]{1,30}$ ]] || { echo "bad user name"; exit 2; }
group=aiagent-users
tokens="${AIAGENT_STATE:-/root/.local/state/aiagent}/instances"
archive=/var/backups/aiagent-users
# Far above the ids containers run as: a container's uid 1000 is this host's
# uid 1000, so an account with a low uid could read its volumes and signal its
# processes, and removing the account would kill them.
uid_min=700000
uid_max=799999
units=("aiagent-user@$name.service" "aiagent-user@$name.socket" "aiagent-user-tmux@$name.service")

managed() { id "$name" >/dev/null 2>&1 && id -nG "$name" | tr ' ' '\n' | grep -qx "$group"; }

# isolate:begin
# isolate: a room whose duty is external sees only its own home under /home
# (ProtectHome=tmpfs + BindPaths=/home/NAME on both of its units); any other
# duty, or none, drops it. The duties file is the record (roomduties.go). The
# units restart only when the drop-in changed.
isolate() {
	local unitdir="${AIAGENT_UNITDIR:-/etc/systemd/system}" duties="${AIAGENT_DUTIES:-/etc/aiagent/room-duties.conf}"
	local duty="" want="" changed=0 u f
	[ -r "$duties" ] && duty=$(sed -n "s/^[[:space:]]*$name[[:space:]]*=[[:space:]]*\([a-z]*\)[[:space:]]*$/\1/p" "$duties" | tail -n 1)
	if [ "$duty" = external ]; then
		want=$(printf '# written by aiagent (osuser.sh isolate): the room %s is external\n[Service]\nProtectHome=tmpfs\nBindPaths=/home/%s\n' "$name" "$name")
	fi
	for u in "aiagent-user@$name.service" "aiagent-user-tmux@$name.service"; do
		f="$unitdir/$u.d/10-external-isolation.conf"
		if [ -n "$want" ]; then
			[ -f "$f" ] && [ "$(cat "$f")" = "$want" ] && continue
			mkdir -p "$unitdir/$u.d"
			printf '%s\n' "$want" > "$f.tmp" && chmod 0644 "$f.tmp" && mv -f "$f.tmp" "$f"
			changed=1
		elif [ -e "$f" ]; then
			rm -f "$f"
			rmdir "$unitdir/$u.d" 2>/dev/null || true
			changed=1
		fi
	done
	if [ "$changed" = 1 ]; then
		systemctl daemon-reload
		systemctl try-restart "aiagent-user-tmux@$name.service" "aiagent-user@$name.service"
	fi
	return 0
}
# isolate:end

remove() {
	systemctl disable --now "${units[@]}" >/dev/null 2>&1 || true
	if managed; then
		loginctl terminate-user "$name" >/dev/null 2>&1 || true
		# units are stopped, which kills their cgroups; this is for strays only,
		# and never for a uid outside our own range
		uid=$(id -u "$name")
		if [ "$uid" -lt "$uid_min" ] || [ "$uid" -gt "$uid_max" ]; then
			echo "refusing: $name has uid $uid, outside $uid_min-$uid_max"; exit 4
		fi
		pkill -KILL -u "$uid" 2>/dev/null || true
		for _ in 1 2 3 4 5 6 7 8 9 10; do pgrep -u "$uid" >/dev/null || break; sleep 0.5; done
		if [ "${1:-}" = archive ] && [ -d "/home/$name" ]; then
			mkdir -p -m 0700 "$archive"
			out="$archive/$name-$(date -u +%Y%m%d-%H%M%S).tar.gz"
			(umask 077; tar --one-file-system -C /home -czf "$out" "$name")
			echo "archived to $out"
		fi
		crontab -r -u "$name" 2>/dev/null || true
		userdel -r "$name" 2>/dev/null || userdel "$name"
	fi
	rm -f "/etc/systemd/system/aiagent-user@$name.service.d/10-external-isolation.conf" "/etc/systemd/system/aiagent-user-tmux@$name.service.d/10-external-isolation.conf"
	rmdir "/etc/systemd/system/aiagent-user@$name.service.d" "/etc/systemd/system/aiagent-user-tmux@$name.service.d" 2>/dev/null || true
	rm -rf --one-file-system "/run/aiagent-tmux/$name"
	rm -f "$tokens/$name.token"
}

case "$act" in
add)
	if id "$name" >/dev/null 2>&1 || [ -e "/home/$name" ] || getent group "$name" >/dev/null; then
		echo "the name $name is already in use on this machine"; exit 3
	fi
	getent group "$group" >/dev/null || groupadd --system "$group"
	trap 'remove' ERR
	useradd -m -s /bin/bash -K HOME_MODE=0700 -K "UID_MIN=$uid_min" -K "UID_MAX=$uid_max" -K "GID_MIN=$uid_min" -K "GID_MAX=$uid_max" -G "$group" "$name"
	passwd -l "$name" >/dev/null
	run() { runuser -u "$name" -- env -i HOME="/home/$name" USER="$name" PATH=/usr/local/bin:/usr/bin:/bin "$@"; }
	run mkdir -p "/home/$name/work" "/home/$name/.local/state/aiagent" "/home/$name/.claude" "/home/$name/.codex"
	run sh -c 'umask 077; cat > ~/.claude.json' <<EOF_J
{"hasCompletedOnboarding":true,"lastOnboardingVersion":"2.1.331","fullscreenUpsellSeenCount":3,"hasSeenAutoDefaultNotice":true,"projects":{"/home/$name/work":{"hasTrustDialogAccepted":true}}}
EOF_J
	run sh -c 'umask 077; cat > ~/.local/state/aiagent/workspaces.json' <<EOF_W
{"workspaces":[{"name":"$name","tmuxSession":"core","tmuxWindow":"$name","dir":"/home/$name/work","provider":"claude"}]}
EOF_W
	mkdir -p -m 0700 "$tokens"
	tok=$(run aiagent enable | sed -n 's/^ *token *\(kaw_[A-Za-z0-9_-]*\).*/\1/p')
	[ -n "$tok" ]
	(umask 077; printf '%s\n' "$tok" > "$tokens/$name.token")
	systemctl enable --now "aiagent-user-tmux@$name.service" "aiagent-user@$name.socket" >/dev/null 2>&1
	systemctl enable "aiagent-user@$name.service" >/dev/null 2>&1
	;;
del) remove archive ;;
isolate) managed || { echo "refusing: $name is not an aiagent room"; exit 4; }; isolate ;;
*) echo "usage: osuser.sh add|del|isolate NAME"; exit 2 ;;
esac
