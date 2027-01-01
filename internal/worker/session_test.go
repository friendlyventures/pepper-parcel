package worker

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/friendlyventures/pepper-parcel/internal/wire"
)

type recorder struct {
	card             *wire.Frame
	events, receipts []string
}

func (r *recorder) Start(_ string, accounts []wire.Account) error {
	if r.card != nil && !active(accounts, r.card.Target) {
		r.card = nil
	}
	return nil
}
func (r *recorder) FreshDM(f wire.Frame) bool { return len(r.events) == 0 }
func (r *recorder) Event(_ context.Context, f wire.Frame) error {
	r.events = append(r.events, f.Event)
	r.card = &wire.Frame{Type: "ui", Request: f.Event, Target: f.Target}
	return nil
}
func (r *recorder) Next() *wire.Frame          { return r.card }
func (r *recorder) Poll(context.Context) error { return nil }
func (r *recorder) Receipt(f wire.Frame) error {
	r.receipts = append(r.receipts, f.Request)
	r.card = nil
	return nil
}

// A lost receipt leaves a queued card. The next stream can receive an event
// and a replacement roster before the old publication is acknowledged.
func TestRevokedWhilePublishing(t *testing.T) {
	client, node := net.Pipe()
	defer node.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	first := wire.Account{Sender: "reader", Target: "first"}
	second := wire.Account{Sender: "reader", Target: "second"}
	h := &recorder{card: &wire.Frame{Type: "ui", Request: "retry", Target: first.Target}}
	done := make(chan error, 1)
	go func() { done <- session(ctx, client, Config{bot: "parcel"}, h) }()
	read := json.NewDecoder(node)
	expect := func(kind, id string) {
		t.Helper()
		var f wire.Frame
		if err := read.Decode(&f); err != nil {
			t.Fatal(err)
		}
		if f.Type != kind || f.Request+f.Event != id {
			t.Fatalf("expected %s %s, got %s %s%s", kind, id, f.Type, f.Request, f.Event)
		}
	}
	write := func(f wire.Frame) {
		t.Helper()
		if err := send(node, f); err != nil {
			t.Fatal(err)
		}
	}
	expect("auth", "")
	write(wire.Frame{Type: "ready", Bot: "parcel", Caps: append([]string{"ack"}, required...)})
	write(wire.Frame{Type: "accounts", Accounts: []wire.Account{first}})
	expect("ui", "retry")
	dm := wire.Frame{Type: "event", Kind: "dm", Event: "old", Sender: first.Sender, Target: first.Target, Chat: "private"}
	write(dm)
	write(wire.Frame{Type: "accounts", Accounts: []wire.Account{second}})
	write(wire.Frame{Type: "rejected", Request: "retry", Code: "forbidden"})
	expect("ack", "old")
	write(wire.Frame{Type: "acked", Event: "old"})
	dm.Event, dm.Target = "untargeted", ""
	write(dm)
	expect("ack", "untargeted")
	write(wire.Frame{Type: "acked", Event: "untargeted"})
	dm.Event, dm.Target = "new", second.Target
	write(dm)
	expect("ack", "new")
	write(wire.Frame{Type: "acked", Event: "new"})
	expect("ui", "new")
	write(wire.Frame{Type: "published", Request: "new", Revision: 1})
	node.Close()
	if err := <-done; !errors.Is(err, errOffline) {
		t.Fatal(err)
	}
	if strings.Join(h.events, ",") != "new" || strings.Join(h.receipts, ",") != "new" {
		t.Fatalf("events %v, receipts %v", h.events, h.receipts)
	}
}

func TestStateLockRejectsSecondProcessAndDifferentNode(t *testing.T) {
	dir := t.TempDir() + "/private"
	config := Config{node: "node-a"}
	f, err := config.Lock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := config.Lock(dir); err == nil {
		t.Fatal("accepted a second process")
	}
	f.Close()
	config.node = "node-b"
	if _, err := config.Lock(dir); err == nil {
		t.Fatal("accepted a different node")
	}
}
