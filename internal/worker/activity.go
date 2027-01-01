package worker

import (
	"context"
	"net"
	"time"

	"github.com/friendlyventures/pepper-parcel/internal/wire"
)

// The worker owns the single input stream while answering one DM. A roster
// may change before any echo. Apply it serially, never retarget a message.
func answer(ctx context.Context, c net.Conn, input <-chan incoming, h Handler, bot string, snapshot *wire.Frame, dm wire.Frame, interval time.Duration) error {
	var updates []wire.Frame
	roster := func(in incoming) error {
		if in.err != nil {
			return in.err
		}
		f := in.f
		if f.Type != "accounts" || f.Accounts == nil {
			return errProtocol
		}
		// End the lease on withdrawal. Require a fresh authenticated roster
		// before any queued card may be used, even after an immediate regrant.
		if eventTarget(f.Accounts, dm) == "" {
			return errOffline
		}
		snapshot.Accounts = f.Accounts
		updates = append(updates, f)
		return nil
	}
	apply := func() error {
		for _, s := range updates {
			if err := h.Start(bot, s.Accounts); err != nil {
				return err
			}
		}
		updates = nil
		return nil
	}
	progress := func(on *bool) error {
		kind := "typing"
		if on == nil {
			kind = "delivered"
		}
		if err := send(c, wire.Frame{Type: kind, Event: dm.Event, Active: on}); err != nil {
			return err
		}
		timer := time.NewTimer(heartbeat)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return errOffline
			case <-timer.C:
				return errOffline
			case in := <-input:
				if in.err != nil {
					return in.err
				}
				f := in.f
				if f.Type == "accounts" {
					if err := roster(in); err != nil {
						return err
					}
					continue
				}
				if f.Type != kind || f.Event != dm.Event || f.Request != "" || (on != nil && (f.Active == nil || *on != *f.Active)) {
					return errProtocol
				}
				return nil
			}
		}
	}
	if err := progress(nil); err != nil {
		return err
	}
	if err := apply(); err != nil {
		return err
	}
	on := true
	if err := progress(&on); err != nil {
		return err
	}
	if err := apply(); err != nil {
		return err
	}
	// Only a slow provider evaluation needs a renewal. The session remains
	// the sole writer and waits for the handler before touching its state.
	task, cancel := context.WithCancel(ctx)
	defer cancel()
	finished := make(chan error, 1)
	go func() { finished <- h.Event(task, dm) }()
	abort := func(cause error) error {
		cancel()
		if err := <-finished; err != nil {
			return err
		}
		return cause
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case err := <-finished:
			if err != nil {
				return err
			}
			off := false
			if err := progress(&off); err != nil {
				return err
			}
			return apply()
		case in := <-input:
			if err := roster(in); err != nil {
				return abort(err)
			}
		case <-tick.C:
			if err := progress(&on); err != nil {
				return abort(err)
			}
		case <-ctx.Done():
			return abort(errOffline)
		}
	}
}
