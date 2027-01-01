package tracking

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math/rand/v2"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const trackersURL = "https://api.easypost.com/v2/trackers"

var trackerID = regexp.MustCompile("^trk_[a-zA-Z0-9]{1,80}$")

type Client struct {
	mode, key string
	http      *http.Client
	mu        sync.Mutex
	next      time.Time
}

// New never contacts the provider. A mismatched key must not turn a test
// request into a billable production tracker on the shared API endpoint.
func New(mode, key string) (*Client, error) {
	if mode == "" || mode == "demo" {
		return &Client{mode: "demo"}, nil
	}
	prefix := map[string]string{"test": "EZTK", "live": "EZAK"}[mode]
	if prefix == "" || !strings.HasPrefix(key, prefix) || len(key) <= len(prefix) || strings.ContainsAny(key, ": \t\r\n") {
		return nil, ErrConfig
	}
	return &Client{mode: mode, key: key, http: &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// Gate concurrent users of the worker together and honor provider backoff.
func (c *Client) wait(ctx context.Context) error {
	for {
		c.mu.Lock()
		d := time.Until(c.next)
		if d <= 0 {
			c.next = time.Now().Add(250 * time.Millisecond)
			c.mu.Unlock()
			return ctx.Err()
		}
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
		}
	}
}

func (c *Client) backoff(value string) {
	d := time.Second
	if s, err := strconv.ParseUint(value, 10, 32); err == nil {
		d = time.Duration(s) * time.Second
	} else if at, err := http.ParseTime(value); err == nil {
		d = time.Until(at)
	}
	t := time.Now().Add(max(time.Second, d) + rand.N(250*time.Millisecond))
	c.mu.Lock()
	if t.After(c.next) {
		c.next = t
	}
	c.mu.Unlock()
}

// Never automatically replay a creation after an ambiguous provider failure.
// GETs get a single retry, sharing the same deadline and provider pacing.
func (c *Client) track(ctx context.Context, req Request, id string) (Snapshot, error) {
	if c.http == nil {
		return Snapshot{}, ErrConfig
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	for attempt := 0; ; attempt++ {
		if err := c.wait(ctx); err != nil {
			return Snapshot{}, err
		}
		snap, err := c.once(ctx, req, id)
		if ctx.Err() != nil {
			return Snapshot{}, ctx.Err()
		}
		if err != ErrTemporary || attempt != 0 || id == "" {
			return snap, err
		}
		select {
		case <-ctx.Done():
			return Snapshot{}, ctx.Err()
		case <-time.After(time.Second + rand.N(500*time.Millisecond)):
		}
	}
}

func (c *Client) once(ctx context.Context, req Request, id string) (Snapshot, error) {
	method, u := http.MethodGet, trackersURL+"/"+id
	var body io.Reader
	if id == "" {
		method, u = http.MethodPost, trackersURL
		tracker := map[string]string{"tracking_code": req.Code}
		if req.Carrier != "" {
			tracker["carrier"] = req.Carrier
		}
		b, _ := json.Marshal(map[string]any{"tracker": tracker})
		body = bytes.NewReader(b)
	}
	r, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return Snapshot{}, ErrInvalid
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	r.SetBasicAuth(c.key, "")
	res, err := c.http.Do(r)
	if err != nil {
		return Snapshot{}, ErrTemporary
	}
	defer res.Body.Close()
	// Transport and provider errors may echo the tracking code, URL or key.
	switch res.StatusCode {
	case http.StatusOK, http.StatusCreated:
	case 401, 402, 403:
		return Snapshot{}, ErrConfig
	case 404, 410:
		return Snapshot{}, ErrNotFound
	case 400, 422:
		var problem struct{ Error struct{ Code string } }
		_ = json.NewDecoder(io.LimitReader(res.Body, 8192)).Decode(&problem)
		if strings.Contains(problem.Error.Code, "CREDENTIALS") {
			return Snapshot{}, ErrConfig
		}
		if req.Carrier == "" {
			return Snapshot{}, ErrCarrier
		}
		return Snapshot{}, ErrInvalid
	case 429, 503:
		c.backoff(res.Header.Get("Retry-After"))
		return Snapshot{}, ErrTemporary
	default:
		return Snapshot{}, ErrTemporary
	}

	const limit = 1 << 20
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(b) > limit {
		return Snapshot{}, ErrTemporary
	}
	var t tracker
	if json.Unmarshal(b, &t) != nil || !trackerID.MatchString(t.ID) ||
		id != "" && t.ID != id || !strings.EqualFold(t.Code, req.Code) || t.UpdatedAt.IsZero() {
		return Snapshot{}, ErrTemporary
	}
	if c.mode == "test" && t.Mode != "test" || c.mode == "live" && t.Mode != "production" {
		return Snapshot{}, ErrConfig
	}
	return t.snapshot(req.Code), nil
}

type tracker struct {
	ID, Mode, Carrier, Status string
	Code                      string    `json:"tracking_code"`
	Detail                    string    `json:"status_detail"`
	UpdatedAt                 time.Time `json:"updated_at"`
	Estimate                  string    `json:"est_delivery_date"`
	CarrierDetail             struct {
		LocalDate string `json:"est_delivery_date_local"`
	} `json:"carrier_detail"`
	Scans []struct {
		At       time.Time                    `json:"datetime"`
		Location struct{ City, State string } `json:"tracking_location"`
	} `json:"tracking_details"`
}

var name = regexp.MustCompile("^[\\pL\\pM .’'-]{1,50}$")
var carrierLabel = regexp.MustCompile("^[a-zA-Z0-9 .-]{1,40}$")

func (t tracker) snapshot(code string) Snapshot {
	s := Snapshot{ID: t.ID, Code: code, UpdatedAt: t.UpdatedAt.UTC(), Status: "unknown"}
	if carrierLabel.MatchString(t.Carrier) && !strings.Contains(strings.ToUpper(t.Carrier), code) {
		s.Carrier = t.Carrier
	}
	switch t.Status {
	case "unknown", "pre_transit", "in_transit", "out_for_delivery", "delivered", "available_for_pickup", "return_to_sender", "failure", "cancelled", "error":
		s.Status = t.Status
	}
	switch t.Detail {
	case "weather_delay", "delayed", "delivery_exception", "transit_exception", "address_correction", "damaged", "refused", "expired", "held", "lost", "awaiting_information", "missorted", "label_created":
		s.Detail = t.Detail
	}
	if !s.Terminal() {
		for _, v := range []string{t.CarrierDetail.LocalDate, t.Estimate} {
			if len(v) >= 10 {
				if _, err := time.Parse(time.DateOnly, v[:10]); err == nil {
					s.ETA = v[:10]
					break
				}
			}
		}
	}
	var latest time.Time
	for _, scan := range t.Scans {
		if scan.At.After(latest) && name.MatchString(scan.Location.City) {
			latest = scan.At
			s.Location = scan.Location.City
			if name.MatchString(scan.Location.State) {
				s.Location += ", " + scan.Location.State
			}
		}
	}
	return s
}
