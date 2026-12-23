package web

import (
	"strings"
	"testing"
)

// The chat jumped off its newest message when its box changed size (the full
// window while typing), and opened at its oldest on a tablet (owner,
// 2026-12-23). It follows until the reader scrolls up.
func TestChatFollowsUntilTheReaderScrollsUp(t *testing.T) {
	var got []bool
	runChipJSWith(t, "const chatFoot = 80\n", []string{"chatFollow"}, `const at = (top, view, height) => ({ top, view, height })
	console.log(JSON.stringify([
	  chatFollow(true, at(600, 400, 1000), at(600, 200, 1000)),   // the box shrank: the keyboard
	  chatFollow(true, at(600, 400, 1000), at(600, 400, 1500)),   // a picture arrived
	  chatFollow(true, at(600, 400, 1000), at(300, 400, 1000)),   // the reader scrolled up
	  chatFollow(true, at(600, 400, 1000), at(300, 400, 1500)),   // and something grew meanwhile
	  chatFollow(false, at(300, 400, 1000), at(400, 400, 1000)),  // on the way down, not there yet
	  chatFollow(false, at(300, 400, 1000), at(590, 400, 1000)),  // back at the foot
	  chatFollow(false, at(300, 400, 1000), at(300, 400, 1500))   // new messages do not pull them
	]))`, &got)
	want := []bool{true, true, false, false, false, true, false}
	for i := range want {
		if i >= len(got) || got[i] != want[i] {
			t.Fatalf("chatFollow = %v, want %v", got, want)
		}
	}
	app := readWebFile(t, "app.js")
	if panel := jsFunc(t, app, "chatPanel"); !strings.Contains(panel, "'toLatest'") || !strings.Contains(panel, "followChat(log)") {
		t.Error("the chat has no way back to its newest message")
	}
}
