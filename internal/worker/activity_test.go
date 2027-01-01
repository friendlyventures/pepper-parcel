package worker

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/friendlyventures/pepper-parcel/internal/wire"
)

type waitingHandler struct {
	recorder
	started, release chan struct{}
}

func (h *waitingHandler) Event(ctx context.Context, f wire.Frame) error {
	close(h.started)
	select {
	case <-h.release:
		return h.recorder.Event(ctx, f)
	case <-ctx.Done():
		return nil
	}
}

func TestActivityLease(t *testing.T) {
	for _, test := range []string{"renew", "wrong event", "withdrawn", "disconnect", "wrong stop"} {
		t.Run(test, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			conn, node := net.Pipe()
			defer conn.Close()
			defer node.Close()
			node.SetDeadline(time.Now().Add(3 * time.Second))
			input := make(chan incoming, 2)
			h := &waitingHandler{started: make(chan struct{}), release: make(chan struct{})}
			dm := wire.Frame{Type: "event", Kind: "dm", Event: "dm", Chat: "chat", Sender: "user", Target: "grant"}
			snapshot := wire.Frame{Type: "accounts", Accounts: []wire.Account{{Sender: "user", Target: "grant"}}}
			result := make(chan error, 1)
			go func() { result <- answer(ctx, conn, input, h, "bot", &snapshot, dm, 10*time.Millisecond) }()
			dec := json.NewDecoder(node)
			next := func() wire.Frame {
				t.Helper()
				var f wire.Frame
				if err := dec.Decode(&f); err != nil || f.Event != "dm" || f.Target != "" || f.Sender != "" || f.Request != "" {
					t.Fatal("invalid progress frame", err)
				}
				return f
			}
			expect := func(want error) {
				t.Helper()
				if err := <-result; !errors.Is(err, want) {
					t.Fatal(err, want)
				}
			}
			f := next()
			if f.Type != "delivered" || f.Active != nil {
				t.Fatal("expected delivery first")
			}
			if test == "wrong event" {
				f.Event = "elsewhere"
				input <- incoming{f: f}
				expect(errProtocol)
				return
			}
			input <- incoming{f: snapshot}
			input <- incoming{f: f}
			f = next()
			if f.Type != "typing" || f.Active == nil || !*f.Active {
				t.Fatal("missing start")
			}
			input <- incoming{f: f}
			select {
			case <-h.started:
			case <-ctx.Done():
				t.Fatal("no work")
			}
			switch test {
			case "withdrawn":
				input <- incoming{f: wire.Frame{Type: "accounts", Accounts: []wire.Account{}}}
				expect(errOffline)
				return
			case "disconnect":
				input <- incoming{err: errOffline}
				expect(errOffline)
				return
			}
			f = next()
			if f.Type != "typing" || f.Active == nil || !*f.Active {
				t.Fatal("missing renewal")
			}
			close(h.release)
			input <- incoming{f: f}
			for {
				f = next()
				if f.Type != "typing" || f.Active == nil {
					t.Fatal("invalid renewal")
				}
				if !*f.Active {
					break
				}
				input <- incoming{f: f}
			}
			if test == "wrong stop" {
				*f.Active = true
			}
			input <- incoming{f: f}
			if test == "wrong stop" {
				expect(errProtocol)
			} else {
				expect(nil)
			}
			if len(h.events) != 1 {
				t.Fatal("wrong number of invocations")
			}
		})
	}
}
