package relayclient

import (
	"strings"
	"testing"

	"github.com/hotkhwan/aiagent/internal/relaycrypto"
	"github.com/hotkhwan/aiagent/internal/world"
)

var _ world.RelayPairLinker = (*PairGate)(nil)

func TestPairGateLinkNamesTheServersOwnKeys(t *testing.T) {
	id, err := relaycrypto.GenerateServerIdentity(nil)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := relaycrypto.OpenDeviceStore(t.TempDir())
	g := &PairGate{Server: relaycrypto.NewServer(id, relaycrypto.Options{Store: st})}
	ticket := "pair_" + strings.Repeat("A", 43)
	got, err := g.PairLink(ticket, "wss://relay.example.com")
	if err != nil {
		t.Fatal(err)
	}
	want, _ := relaycrypto.PairLinkFragment(id.StaticPublic(), id.SigningPublic(), ticket, "wss://relay.example.com")
	if got != want || !strings.Contains(got, "&s="+id.ServerID()+"&") {
		t.Fatalf("link %q", got)
	}
	for _, bad := range []string{"", "ws://relay.example.com", "wss://relay.example.com/x", "https://relay.example.com"} {
		if _, err := g.PairLink(ticket, bad); err == nil {
			t.Fatalf("accepted relay %q", bad)
		}
	}
	if _, err := (&PairGate{}).PairLink(ticket, "wss://relay.example.com"); err == nil {
		t.Fatal("a gate with no server made a link")
	}
}
