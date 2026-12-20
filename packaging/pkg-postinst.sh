#!/bin/sh
# Runs after the aiagent package is installed (.deb postinst, .rpm %post).
# It only prints. It starts nothing, creates no user and uses no network:
# the owner turns the service on when and for whom they choose.
set -e
echo "aiagent is installed. Nothing is started."
if [ -x /usr/local/bin/aiagent ]; then
	echo "note: /usr/local/bin/aiagent from a manual install comes first on PATH and hides this one; remove it, or run /usr/bin/aiagent."
fi
echo "next: as the user whose agents you watch,"
echo "  aiagent enable                                  # prints a token ONCE"
echo "  sudo systemctl enable --now aiagent@\$USER       # or: aiagent serve"
echo "docs: /usr/share/doc/aiagent/INSTALL.md   verify a download: aiagent verify-release DIR"
exit 0
