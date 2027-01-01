package worker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"math/rand/v2"
	"net"
	"slices"
	"time"

	"github.com/friendlyventures/pepper-parcel/internal/wire"
)

const (
	limit     = 65536
	heartbeat = 15 * time.Second
)

var (
	errOffline  = errors.New("Pepper disconnected")
	errAuth     = errors.New("Pepper denied access, check credentials and bot settings")
	errProtocol = errors.New("unexpected Pepper frame, check node and bot settings")
	required    = []string{"ui.v1", "ui.apps.v1", "ui.activity.v1", "ui.personal.v1", "ui.direct.v1"}
)

// Handler calls are serial. Start replaces the entire authorized roster (and
// any pending work for revoked routes). Event must commit durably before it
// returns. Next retains each request until Receipt, including across restarts.
type Handler interface {
	Start(botID string, accounts []wire.Account) error
	FreshDM(wire.Frame) bool
	Event(context.Context, wire.Frame) error
	Poll(context.Context) error
	Next() *wire.Frame
	Receipt(wire.Frame) error
}

// Run reconnects only on transport failures and transient node errors. A
// failed journal operation may have modified memory and must stop the process.
func Run(ctx context.Context, cfg Config, h Handler) error {
	delay := time.Second
	for ctx.Err() == nil {
		started := time.Now()
		c, err := dial(ctx)
		if err == nil {
			err = session(ctx, c, cfg, h)
		}
		if ctx.Err() != nil {
			return nil
		}
		if !errors.Is(err, errOffline) {
			return err
		}
		if time.Since(started) > time.Minute {
			delay = time.Second
		}
		log.Print("Pepper unavailable, reconnecting")
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay + rand.N(time.Second)):
		}
		delay = min(60*time.Second, delay*2)
	}
	return nil
}

// The JSON lines framing and capped reconnect delay are adapted from
// friendlyventures/pepper-rss (MIT).
func send(c net.Conn, f wire.Frame) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(f); err != nil || buf.Len() > limit+1 {
		return errProtocol
	}
	c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if _, err := c.Write(buf.Bytes()); err != nil {
		return errOffline
	}
	return nil
}

func receive(r *bufio.Reader) (wire.Frame, error) {
	var f wire.Frame
	line, err := r.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		return f, errProtocol
	}
	if err != nil {
		return f, errOffline
	}
	if json.Unmarshal(line, &f) != nil || f.Type == "" {
		return f, errProtocol
	}
	if f.Type == "error" {
		switch f.Code {
		case "busy", "unavailable":
			return f, errOffline
		case "unauthorized", "forbidden":
			return f, errAuth
		default:
			return f, errProtocol
		}
	}
	return f, nil
}

// Changing access can cancel a previously valid worker lease. Reconnect
// only to the pinned node and require a fresh roster. A revoked token fails
// at the next handshake, before ready, and stops the process.
func receiveAuthenticated(r *bufio.Reader) (wire.Frame, error) {
	f, err := receive(r)
	if errors.Is(err, errAuth) && f.Code == "unauthorized" {
		return f, errOffline
	}
	return f, err
}

type incoming struct {
	f   wire.Frame
	err error
}

func session(parent context.Context, c net.Conn, cfg Config, h Handler) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()

	if err := send(c, wire.Frame{Type: "auth", Token: cfg.token, Caps: required}); err != nil {
		return err
	}
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	rd := bufio.NewReaderSize(c, limit+1)
	ready, err := receive(rd)
	if err != nil {
		return err
	}
	if ready.Type != "ready" || ready.Bot != cfg.bot {
		return errProtocol
	}
	for _, cap := range append(slices.Clone(required), "ack") {
		if !slices.Contains(ready.Caps, cap) {
			return errors.New("Pepper node lacks required capability: " + cap)
		}
	}
	activity := slices.Contains(ready.Caps, "delivery") && slices.Contains(ready.Caps, "typing")
	snapshot, err := receiveAuthenticated(rd)
	if err != nil {
		return err
	}
	if snapshot.Type != "accounts" || snapshot.Accounts == nil {
		return errProtocol
	}
	c.SetReadDeadline(time.Time{})
	if err := h.Start(cfg.bot, snapshot.Accounts); err != nil {
		return err
	}
	log.Printf("Parcel connected, mode=%s accounts=%d", cfg.Mode, len(snapshot.Accounts))

	// Read independently: a roster change or DM can precede any receipt.
	input := make(chan incoming, 4)
	go func() {
		for {
			f, err := receiveAuthenticated(rd)
			select {
			case input <- incoming{f, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	idle := time.NewTimer(heartbeat)
	defer idle.Stop()
	poll := time.NewTimer(5 * time.Second)
	defer poll.Stop()
	var pending, waiting wire.Frame
	for ctx.Err() == nil {
		// Drain already-received changes before acting on a route. The node
		// independently checks the grant again when a card is published.
		var in incoming
		select {
		case in = <-input:
		default:
			if waiting.Type == "" {
				// Settle the prior card revision before processing a new
				// action, including an event delivered during a retry.
				if next := h.Next(); next != nil {
					if next.Type != "ui" || next.Request == "" || !active(snapshot.Accounts, next.Target) {
						return errProtocol
					}
					waiting = *next
				} else if pending.Type != "" {
					if pending.Target != "" && active(snapshot.Accounts, pending.Target) {
						if activity && pending.Kind == "dm" && pending.Text != "" && h.FreshDM(pending) {
							if err := answer(ctx, c, input, h, cfg.bot, &snapshot, pending, 3*time.Second); err != nil {
								return err
							}
						} else if err := h.Event(ctx, pending); err != nil {
							return err
						}
					}
					waiting = wire.Frame{Type: "ack", Event: pending.Event}
					pending = wire.Frame{}
				}
				if waiting.Type != "" {
					if err := send(c, waiting); err != nil {
						return err
					}
					idle.Reset(heartbeat)
					continue
				}
			}

			var due <-chan time.Time
			if waiting.Type == "" {
				due = poll.C
			}
			select {
			case <-ctx.Done():
				return nil
			case <-idle.C:
				if waiting.Type != "" {
					return errOffline
				}
				waiting = wire.Frame{Type: "ping"}
				if err := send(c, waiting); err != nil {
					return err
				}
				idle.Reset(heartbeat)
				continue
			case <-due:
				if err := h.Poll(ctx); err != nil {
					return err
				}
				poll.Reset(5 * time.Second)
				continue
			case in = <-input:
			}
		}

		if in.err != nil {
			return in.err
		}
		f := in.f
		switch f.Type {
		case "accounts":
			if f.Accounts == nil {
				return errProtocol
			}
			if err := h.Start(cfg.bot, f.Accounts); err != nil {
				return err
			}
			snapshot = f
			continue
		case "event":
			if pending.Type != "" || waiting.Type == "ack" || f.Event == "" {
				return errProtocol
			}
			pending = f
			pending.Target = eventTarget(snapshot.Accounts, f)
			continue
		}
		if f.Event != waiting.Event || f.Request != waiting.Request {
			return errProtocol
		}
		switch waiting.Type {
		case "ping":
			if f.Type != "pong" {
				return errProtocol
			}
		case "ack":
			if f.Type != "acked" {
				return errProtocol
			}
		case "ui":
			if f.Type != "published" && !(f.Type == "rejected" && (f.Code == "forbidden" || f.Code == "invalid")) {
				return errProtocol
			}
			// Start has already discarded the old request on revocation.
			if active(snapshot.Accounts, waiting.Target) {
				if err := h.Receipt(f); err != nil {
					return err
				}
			}
		default:
			return errProtocol
		}
		waiting = wire.Frame{}
		idle.Reset(heartbeat)
	}
	return nil
}

func active(accounts []wire.Account, target string) bool {
	return target != "" && slices.ContainsFunc(accounts, func(a wire.Account) bool { return a.Target == target })
}

// Missing or retired grants, nonparticipants and groups are ack-only.
func eventTarget(accounts []wire.Account, f wire.Frame) string {
	if f.Target == "" || f.Destination != "" || f.Chat == "" || (f.Kind != "dm" && f.Kind != "action") {
		return ""
	}
	for _, a := range accounts {
		if a.Sender == f.Sender && a.Owner == f.Owner && a.Target == f.Target {
			return a.Target
		}
	}
	return ""
}
