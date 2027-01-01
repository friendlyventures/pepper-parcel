package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/friendlyventures/pepper-parcel/internal/card"
	"github.com/friendlyventures/pepper-parcel/internal/tracking"
	"github.com/friendlyventures/pepper-parcel/internal/wire"
)

const (
	maxActive     = 12
	maxDaily      = 20
	consentWindow = 10 * time.Minute
	watchLifetime = 90 * 24 * time.Hour
)

type provider interface {
	Create(context.Context, tracking.Request) (tracking.Snapshot, error)
	Refresh(context.Context, tracking.Snapshot) (tracking.Snapshot, error)
}

type Service struct {
	client   provider
	accounts map[string]wire.Account
	state    journal
	path     string
	now      func() time.Time
}

func (s *Service) queue(sender, id string, body json.RawMessage, notify bool) {
	// Generate once per publication. A fresh journal must not collide with
	// the node's previous receipts, including across mode changes.
	var request [32]byte
	rand.Read(request[:])
	key := hex.EncodeToString(request[:])
	s.state.Outbox = append(s.state.Outbox, publication{Sender: sender, ID: id, Request: key, Body: body, Notify: notify})
}

func (s *Service) info(sender, id, title, text string) {
	s.queue(sender, id, card.Info(id, title, text), false)
}

func (s *Service) help(sender, id string) {
	text := "Send one tracking number. Include a carrier before it if you know it, for example UPS. You can review it before sharing it with EasyPost."
	switch s.state.Mode {
	case "demo":
		text = "Send " + tracking.SampleDelivery + " for a simulated delivery or " + tracking.SampleDelay + " for a weather delay. No carrier is contacted."
	case "test":
		text = "Send USPS EZ3000000003 to try an EasyPost test status. Test shipments do not move."
	}
	s.info(sender, id, "Track a parcel", text+" Send /stop-all to end all your watches.")
}

func interval(code string) time.Duration {
	if tracking.IsSample(code) {
		return 15 * time.Second
	}
	return 30 * time.Minute
}

// FreshDM suppresses activity when reconnecting to an already committed answer.
func (s *Service) FreshDM(f wire.Frame) bool {
	a, ok := s.accounts[f.Sender]
	p := s.state.People[f.Sender]
	return ok && p != nil && f.Kind == "dm" && f.Type == "event" && f.Event != "" && f.Destination == "" &&
		f.Target == a.Target && f.Owner == a.Owner && p.LastDM != f.Event && p.LastAction != f.Event
}

// Reconnecting can serve a new DM before replaying the last action, or
// vice versa. Remember the head of each queue independently.
func (s *Service) Event(ctx context.Context, f wire.Frame) error {
	a, ok := s.accounts[f.Sender]
	if !ok || f.Target != a.Target || f.Owner != a.Owner || f.Destination != "" || f.Event == "" || f.Type != "event" {
		return nil
	}
	p := s.state.People[f.Sender]
	if p.LastDM == f.Event || p.LastAction == f.Event {
		return nil
	}
	switch f.Kind {
	case "dm":
		s.message(ctx, p, f)
		p.LastDM = f.Event
	case "action":
		if f.Surface != "message" {
			return nil
		}
		if err := s.action(ctx, p, f); err != nil {
			return err
		}
		p.LastAction = f.Event
	default:
		return nil
	}
	return s.save()
}

func (s *Service) message(ctx context.Context, p *person, f wire.Frame) {
	id := "pkg." + digest(f.Event)[:24]
	// Even if a card has fallen out of the chat snapshot the person must
	// still be able to end every watch and cancel outstanding consent.
	if strings.EqualFold(strings.TrimSpace(f.Text), "/stop-all") {
		for key := range p.Parcels {
			delete(p.Parcels, key)
			s.info(f.Sender, key, "Tracking stopped", "Parcel will no longer check this shipment.")
		}
		s.info(f.Sender, id, "All tracking stopped", "You have no active shipments or pending requests.")
		return
	}
	req, err := tracking.Parse(f.Text)
	if err != nil {
		s.help(f.Sender, id)
		return
	}
	for _, v := range p.Parcels {
		if v.Request.Code == req.Code && (req.Carrier == "" || req.Carrier == v.Request.Carrier || req.Carrier == v.Scan.Carrier) {
			s.info(f.Sender, id, "Already on your list", "Use the earlier card to manage this shipment or send /stop-all to stop all your watches.")
			return
		}
	}
	if len(p.Parcels) >= maxActive {
		s.info(f.Sender, id, "Your list is full", "Stop a shipment before adding another. You can track up to 12 at a time.")
		return
	}
	now := s.now()
	item := &parcel{Request: req, Created: now}
	p.Parcels[id] = item
	if s.state.Mode == "live" && !tracking.IsSample(req.Code) {
		item.Due = now.Add(consentWindow)
		s.queue(f.Sender, id, card.Consent(id, tracking.Mask(req.Code), req.Carrier), false)
		return
	}
	s.create(ctx, f.Sender, id, item)
}

func (s *Service) create(ctx context.Context, sender, id string, item *parcel) {
	p := s.state.People[sender]
	now := s.now()
	if s.state.Mode != "demo" && !tracking.IsSample(item.Request.Code) {
		p.Attempts = slices.DeleteFunc(p.Attempts, func(t time.Time) bool { return !t.After(now.Add(-24 * time.Hour)) })
		if len(p.Attempts) >= maxDaily {
			delete(p.Parcels, id)
			s.info(sender, id, "Daily limit reached", "Try again later. You can request tracking 20 times per day.")
			return
		}
		p.Attempts = append(p.Attempts, now)
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	scan, err := s.client.Create(ctx, item.Request)
	if err != nil {
		delete(p.Parcels, id)
		switch {
		case s.state.Mode == "demo" || errors.Is(err, tracking.ErrInvalid):
			s.help(sender, id)
		case errors.Is(err, tracking.ErrCarrier), errors.Is(err, tracking.ErrNotFound):
			s.info(sender, id, "Check the carrier", "Try again with the carrier name before the number. Some carriers require a connected account.")
		case errors.Is(err, tracking.ErrConfig):
			s.info(sender, id, "Tracking unavailable", "Ask your operator to check the provider key and carrier credentials.")
		default:
			s.info(sender, id, "Tracking unavailable", "No watch was started. Check the provider setup or try again later.")
		}
		return
	}
	s.update(sender, id, item, scan, false)
}

func (s *Service) action(ctx context.Context, p *person, f wire.Frame) error {
	id := f.ViewID
	item := p.Parcels[id]
	if item == nil || f.Revision < 1 || f.Revision > item.Revision {
		return nil
	}
	// A refresh can advance a card while its confirmed stop is in transit.
	// Only honor that monotonic action on an older revision of this watch.
	if item.Revision != f.Revision && f.Action != "stop."+id {
		return nil
	}
	sender := f.Sender
	if item.Scan.ID == "" {
		if !s.now().Before(item.Due) {
			s.expire(sender, id, item)
			return nil
		}
		switch f.Action {
		case "track." + id:
			p.LastAction = f.Event
			item.Creating = true
			if err := s.save(); err != nil {
				return err
			}
			s.create(ctx, sender, id, item)
			item.Creating = false
		case "cancel." + id:
			delete(p.Parcels, id)
			s.info(sender, id, "Canceled", "No tracking number was shared with EasyPost.")
		}
		return nil
	}
	switch f.Action {
	case "stop." + id:
		delete(p.Parcels, id)
		s.info(sender, id, "Tracking stopped", "Parcel will no longer check this shipment.")
	case "mute." + id, "unmute." + id:
		muted := f.Action == "mute."+id
		if item.Muted != muted {
			item.Muted = muted
			s.queue(sender, id, card.Render(id, item.Scan, item.Muted), false)
		}
	}
	return nil
}

func (s *Service) update(sender, id string, item *parcel, scan tracking.Snapshot, notify bool) {
	item.Scan = scan
	item.Failures = 0
	item.Due = s.now().Add(interval(scan.Code))
	if s.state.Mode == "test" && !tracking.IsSample(scan.Code) {
		s.queue(sender, id, card.RenderTest(id, scan), false)
		delete(s.state.People[sender].Parcels, id)
		return
	}
	s.queue(sender, id, card.Render(id, scan, item.Muted), notify && !item.Muted)
	if scan.Terminal() {
		delete(s.state.People[sender].Parcels, id)
	}
}

func (s *Service) expire(sender, id string, item *parcel) {
	delete(s.state.People[sender].Parcels, id)
	if item.Scan.ID == "" {
		s.info(sender, id, "Confirmation expired", "Send the number again to request tracking.")
	} else {
		s.info(sender, id, "Tracking ended", "Send the number again to check the latest status.")
	}
}

// Poll services the earliest due shipment. Bounded to one external request
// per tick so a busy chat cannot monopolize the worker connection.
func (s *Service) Poll(ctx context.Context) error {
	if len(s.state.Outbox) > 0 {
		return nil
	}
	var sender, id string
	var item *parcel
	now := s.now()
	for key, p := range s.state.People {
		for k, v := range p.Parcels {
			if !v.Due.After(now) && (item == nil || v.Due.Before(item.Due)) {
				sender, id, item = key, k, v
			}
		}
	}
	if item == nil {
		return nil
	}
	if item.Scan.ID == "" || !now.Before(item.Created.Add(watchLifetime)) {
		s.expire(sender, id, item)
		return s.save()
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	old := item.Scan
	scan, err := s.client.Refresh(ctx, old)
	if err != nil {
		if errors.Is(err, tracking.ErrNotFound) {
			s.expire(sender, id, item)
		} else {
			item.Failures++
			item.Due = now.Add(min(5*time.Minute<<min(6, item.Failures-1), 4*time.Hour))
		}
	} else if scan.ID != old.ID || scan.Code != old.Code || scan.UpdatedAt.Before(old.UpdatedAt) || scan == old {
		item.Due = now.Add(interval(old.Code))
		item.Failures = 0
	} else {
		milestone := scan.Status != old.Status || (scan.ETA != "" && scan.ETA != old.ETA) || (scan.Detail != old.Detail && scan.Detail != "" && scan.Detail != "label_created")
		s.update(sender, id, item, scan, milestone)
	}
	return s.save()
}
