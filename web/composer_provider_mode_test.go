package web

import (
	"strings"
	"testing"
)

// A provider target ("Claude", "Codex", "auto") can only start a new job: the
// service routes by provider for missions only. The composer offered "Message
// to an agent" beside it and Send then refused with a toast (owner,
// 2026-12-03). The mode picker is hidden for a provider and the send is a job.
func TestProviderTargetIsAlwaysANewJob(t *testing.T) {
	app := readWebFile(t, "app.js")

	hint := jsFunc(t, app, "updateComposerHint")
	if !strings.Contains(hint, "$('askMode').hidden = isUser() || !!picked || ws === 'pm' || ws.startsWith('provider:')") {
		t.Errorf("updateComposerHint must hide the mode picker for a provider target")
	}

	send := jsFunc(t, app, "sendFromComposer")
	if strings.Contains(send, "ส่งตาม provider ได้เฉพาะงานใหม่") {
		t.Errorf("sendFromComposer must not refuse a provider target in message mode; it is a new job")
	}
	prov := strings.Index(send, "const prov = ws.startsWith('provider:')")
	mode := strings.Index(send, "const mode = prov ? 'mission' : $('askMode').value")
	if prov < 0 || mode < 0 || mode < prov {
		t.Errorf("sendFromComposer must send a provider target as a mission whatever the hidden picker says")
	}
}
