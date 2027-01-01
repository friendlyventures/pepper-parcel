package service

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/friendlyventures/pepper-parcel/internal/tracking"
	"github.com/friendlyventures/pepper-parcel/internal/wire"
)

var alice = wire.Account{Sender: "a", Target: "cnp_" + strings.Repeat("a", 32), Owner: true}
var ben = wire.Account{Sender: "b", Target: "cnp_" + strings.Repeat("b", 32)}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func open(t *testing.T, dir, mode string, now *time.Time) *Service {
	t.Helper()
	check(t, os.Chmod(dir, 0700))
	c, err := tracking.New("demo", "")
	check(t, err)
	s, err := Open(dir, c, mode)
	check(t, err)
	s.now = func() time.Time { return *now }
	check(t, s.Start("bot", []wire.Account{alice, ben}))
	return s
}
func dm(a wire.Account, event, text string) wire.Frame {
	return wire.Frame{Type: "event", Kind: "dm", Sender: a.Sender, Owner: a.Owner, Target: a.Target, Event: event, Text: text}
}
func tap(a wire.Account, id, action string, rev int64) wire.Frame {
	f := dm(a, "tap-"+action+id, "")
	f.Kind = "action"
	f.Surface = "message"
	f.ViewID = id
	f.Revision = rev
	f.Action = action + "." + id
	return f
}
func receive(t *testing.T, s *Service, a wire.Account, rev int64, notify bool) string {
	t.Helper()
	f := s.Next()
	if f == nil || f.Target != a.Target || f.Notify == nil || *f.Notify != notify || strings.Contains(string(f.View), tracking.SampleDelivery) {
		t.Fatal("missing, misrouted or unmasked card")
	}
	var v struct{ ID string }
	check(t, json.Unmarshal(f.View, &v))
	if v.ID == "" {
		t.Fatal("missing card ID")
	}
	check(t, s.Receipt(wire.Frame{Type: "published", Request: f.Request, Revision: rev}))
	return v.ID
}

func TestRestartAndPrivateMilestones(t *testing.T) {
	now := time.Now()
	dir := t.TempDir()
	s := open(t, dir, "demo", &now)
	ctx := t.Context()
	msg := dm(alice, "first", tracking.SampleDelivery)
	check(t, s.Event(ctx, msg))
	pending := s.Next()
	s = open(t, dir, "demo", &now)
	check(t, s.Event(ctx, msg))
	if s.Next().Request != pending.Request {
		t.Fatal("receipt retry changed identity")
	}
	aid := receive(t, s, alice, 1, false)
	if s.Next() != nil {
		t.Fatal("duplicate on replay")
	}
	check(t, s.Event(ctx, tap(alice, aid, "mute", 1)))
	receive(t, s, alice, 2, false)
	now = now.Add(time.Second)
	check(t, s.Event(ctx, dm(ben, "second", tracking.SampleDelivery)))
	bid := receive(t, s, ben, 1, false)
	check(t, s.Event(ctx, tap(ben, aid, "stop", 1)))
	if s.Next() != nil {
		t.Fatal("cross-account change")
	}
	for i := int64(1); i <= 2; i++ {
		now = now.Add(16 * time.Second)
		check(t, s.Poll(ctx))
		if receive(t, s, alice, i+2, false) != aid {
			t.Fatal("card replaced")
		}
		now = now.Add(time.Second)
		check(t, s.Poll(ctx))
		if receive(t, s, ben, i+1, true) != bid {
			t.Fatal("card replaced")
		}
	}
	now = now.Add(time.Hour)
	check(t, s.Poll(ctx))
	if s.Next() != nil || len(s.state.People["a"].Parcels) != 0 || len(s.state.People["b"].Parcels) != 0 {
		t.Fatal("still tracking after delivery")
	}
}

func TestRevocationAndStopDuringRefresh(t *testing.T) {
	now := time.Now()
	s := open(t, t.TempDir(), "demo", &now)
	ctx := t.Context()
	check(t, s.Event(ctx, dm(alice, "first", tracking.SampleDelivery)))
	id := receive(t, s, alice, 1, false)
	now = now.Add(16 * time.Second)
	check(t, s.Poll(ctx))
	receive(t, s, alice, 2, true)
	check(t, s.Event(ctx, tap(alice, id, "stop", 1)))
	receive(t, s, alice, 3, false)
	if len(s.state.People["a"].Parcels) != 0 {
		t.Fatal("accepted stop lost to refresh")
	}
	check(t, s.Event(ctx, dm(ben, "second", tracking.SampleDelivery)))
	newGrant := ben
	newGrant.Target = "cnp_" + strings.Repeat("f", 32)
	check(t, s.Start("bot", []wire.Account{alice, newGrant}))
	check(t, s.Event(ctx, dm(ben, "stale", tracking.SampleDelivery)))
	data, err := os.ReadFile(s.path)
	check(t, err)
	if s.Next() != nil || strings.Contains(string(data), tracking.SampleDelivery) {
		t.Fatal("old grant leaked")
	}
}

func TestLiveSampleUsesLocalSchedule(t *testing.T) {
	now := time.Now()
	s := open(t, t.TempDir(), "live", &now)
	ctx := t.Context()
	check(t, s.Event(ctx, dm(alice, "sample", tracking.SampleDelivery)))
	id := receive(t, s, alice, 1, false)
	check(t, s.Event(ctx, dm(alice, "again", "UPS 1Z 8A3 V62 03 4927 3456")))
	if !strings.Contains(string(s.Next().View), "Already on your list") {
		t.Fatal("carrier-qualified sample started a duplicate")
	}
	receive(t, s, alice, 1, false)
	now = now.Add(16 * time.Second)
	check(t, s.Poll(ctx))
	if receive(t, s, alice, 2, true) != id || len(s.state.People[alice.Sender].Attempts) != 0 {
		t.Fatal("sample used live tracking or lost its card")
	}
}

type interrupted struct {
	provider
	attempts int
}

func (c *interrupted) Create(context.Context, tracking.Request) (tracking.Snapshot, error) {
	c.attempts++
	panic("crash after send")
}

func TestConsentAndUncertainSubmission(t *testing.T) {
	now := time.Now()
	dir := t.TempDir()
	s := open(t, dir, "live", &now)
	ctx := t.Context()
	c := &interrupted{}
	s.client = c
	check(t, s.Event(ctx, dm(alice, "first", "SAMPLE123456")))
	old := receive(t, s, alice, 1, false)
	now = now.Add(consentWindow)
	check(t, s.Event(ctx, tap(alice, old, "track", 1)))
	receive(t, s, alice, 2, false)
	check(t, s.Event(ctx, dm(alice, "second", "SAMPLE123456")))
	id := receive(t, s, alice, 1, false)
	accept := tap(alice, id, "track", 1)
	func() {
		defer func() {
			if recover() != "crash after send" {
				t.Fatal("expected uncertain submission")
			}
		}()
		check(t, s.Event(ctx, accept))
	}()
	s = open(t, dir, "live", &now)
	s.client = c
	receive(t, s, alice, 2, false)
	check(t, s.Event(ctx, accept))
	if s.Next() != nil || c.attempts != 1 {
		t.Fatal("retried uncertain submission")
	}
}

func TestFreshDMRequiresCurrentGrantAndUncommittedEvent(t *testing.T) {
	now := time.Now()
	dir := t.TempDir()
	s := open(t, dir, "demo", &now)
	f := dm(alice, "request", "help")
	wrong := f
	wrong.Target = ben.Target
	if s.FreshDM(wrong) || s.FreshDM(tap(alice, "id", "mute", 1)) || !s.FreshDM(f) {
		t.Fatal("bad activity eligibility")
	}
	check(t, s.Event(t.Context(), f))
	if s.FreshDM(f) {
		t.Fatal("activity on redelivery")
	}
	check(t, s.Start("bot", []wire.Account{ben}))
	if s.FreshDM(dm(alice, "new", "help")) {
		t.Fatal("activity after removal")
	}
}
