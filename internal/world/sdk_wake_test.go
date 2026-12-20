package world

import "testing"

// Agent SDK sessions (claude-mem's observers and the like) are not a person's
// agents: they must never count as resumable, or they flood the lounge.
func TestSDKSessionsAreNotWakeable(t *testing.T) {
	c := &Collector{}
	base := Session{RuntimeType: "claudeCode", Cwd: "/tmp/x", SessionID: "0123abcd-0123-4abc-8abc-0123456789ab"}
	base.home = c.serviceHome()
	for _, tc := range []struct {
		entry string
		want  bool
	}{{"cli", true}, {"", true}, {"sdk-ts", false}, {"sdk-py", false}, {"sdk-cli", false}} {
		s := base
		s.entrypoint = tc.entry
		if got := c.wakeable(&s); got != tc.want {
			t.Errorf("entrypoint %q: wakeable = %v, want %v", tc.entry, got, tc.want)
		}
	}
}
