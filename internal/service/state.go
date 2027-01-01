// Package service serializes tracking work and Pepper deliveries. The worker
// invokes callbacks on one goroutine. A journal failure must stop the worker.
package service

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/friendlyventures/pepper-parcel/internal/tracking"
	"github.com/friendlyventures/pepper-parcel/internal/wire"
)

type journal struct {
	Version   int
	Mode, Bot string
	People    map[string]*person
	Outbox    []publication
}

type person struct {
	Epoch              string
	Parcels            map[string]*parcel
	LastDM, LastAction string
	Attempts           []time.Time
}

type parcel struct {
	Creating     bool
	Request      tracking.Request
	Scan         tracking.Snapshot
	Muted        bool
	Revision     int64
	Created, Due time.Time
	Failures     int
}

// Never store a route or bot token in the journal. Restore a destination only
// after the node sends a matching grant in its current complete snapshot.
type publication struct {
	Sender, ID, Request string
	Body                json.RawMessage
	Notify              bool
}

func digest(value string) string {
	h := sha256.Sum256([]byte(value))
	return hex.EncodeToString(h[:])
}

func Open(dir string, client *tracking.Client, mode string) (*Service, error) {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("state directory must be private (0700)")
	}
	s := &Service{path: filepath.Join(dir, "parcels.json"), client: client, now: time.Now}
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		s.state = journal{Version: 1, Mode: mode, People: make(map[string]*person)}
		return s, nil
	}
	if err != nil || json.Unmarshal(b, &s.state) != nil || s.state.Version != 1 || s.state.Bot == "" || s.state.Mode != mode || s.state.People == nil {
		return nil, errors.New("invalid journal or mode change: use a separate state directory for each bot and mode")
	}
	return s, nil
}

func (s *Service) save() error {
	b, err := json.Marshal(s.state)
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	f, err := os.CreateTemp(dir, ".parcel-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), s.path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

var personal = regexp.MustCompile("^cnp_[0-9a-f]{32}$")

// Start applies the full authorized account list, both on connect and when
// access changes. Revoked watches and retries must not follow a new grant.
func (s *Service) Start(bot string, accounts []wire.Account) error {
	if bot == "" || s.state.Bot != "" && s.state.Bot != bot {
		return errors.New("unexpected bot identity")
	}
	if accounts == nil || len(accounts) > 32 {
		return errors.New("invalid account snapshot")
	}
	bySender := make(map[string]wire.Account)
	targets := make(map[string]bool)
	owner := false
	for _, a := range accounts {
		if a.Sender == "" || !personal.MatchString(a.Target) || bySender[a.Sender].Target != "" || targets[a.Target] || owner && a.Owner {
			return errors.New("invalid account route")
		}
		owner = owner || a.Owner
		bySender[a.Sender] = a
		targets[a.Target] = true
	}
	s.accounts = bySender
	s.state.Bot = bot
	for k, p := range s.state.People {
		a, ok := bySender[k]
		if !ok || digest(a.Target) != p.Epoch {
			delete(s.state.People, k)
		}
	}
	kept := s.state.Outbox[:0]
	for _, entry := range s.state.Outbox {
		if s.state.People[entry.Sender] != nil {
			kept = append(kept, entry)
		}
	}
	s.state.Outbox = kept
	for k, a := range bySender {
		if s.state.People[k] == nil {
			s.state.People[k] = &person{Epoch: digest(a.Target), Parcels: make(map[string]*parcel)}
		}
		for id, item := range s.state.People[k].Parcels {
			if item.Creating {
				// A live POST may have gone through just before a crash. Never
				// automatically submit it again, even on a replay of the tap.
				delete(s.state.People[k].Parcels, id)
				s.info(k, id, "Tracking interrupted", "EasyPost may have received the request. Check with your operator before trying again.")
			}
		}
	}
	return s.save()
}

func (s *Service) Next() *wire.Frame {
	if len(s.state.Outbox) == 0 {
		return nil
	}
	e := s.state.Outbox[0]
	a := s.accounts[e.Sender]
	return &wire.Frame{Type: "ui", Request: e.Request, View: e.Body, Target: a.Target, Notify: &e.Notify}
}

func (s *Service) Receipt(f wire.Frame) error {
	if len(s.state.Outbox) == 0 || s.state.Outbox[0].Request != f.Request {
		return errors.New("unexpected card receipt")
	}
	e := s.state.Outbox[0]
	p := s.state.People[e.Sender]
	switch f.Type {
	case "published":
		if f.Revision < 1 {
			return errors.New("missing card revision")
		}
		if item := p.Parcels[e.ID]; item != nil {
			item.Revision = f.Revision
		}
	case "rejected":
		// Never process a subscription for which the person cannot see controls.
		delete(p.Parcels, e.ID)
	default:
		return errors.New("unsupported card receipt")
	}
	s.state.Outbox = s.state.Outbox[1:]
	return s.save()
}
