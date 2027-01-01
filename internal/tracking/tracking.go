// Package tracking accepts one package per message. Demo tracking is local.
// Only test and live clients make requests, and only to EasyPost.
package tracking

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
)

var (
	ErrInvalid   = errors.New("invalid tracking number")
	ErrCarrier   = errors.New("specify a supported carrier and tracking number")
	ErrTemporary = errors.New("tracking temporarily unavailable")
	ErrConfig    = errors.New("check tracking provider configuration")
	ErrNotFound  = errors.New("tracker not found")
)

type Request struct {
	Code, Carrier string
}

// These fictional examples are always simulated, including on live workers.
const (
	SampleDelivery = "1Z8A3V620349273456"
	SampleDelay    = "1Z8A3V620349274321"
)

func IsSample(code string) bool {
	return code == SampleDelivery || code == SampleDelay
}

// Snapshot excludes addresses, signatures, tracking pages, scan messages,
// and all other raw provider data. Code and ID are private to this account.
type Snapshot struct {
	ID, Code, Carrier string
	Status, Detail    string
	ETA, Location     string
	UpdatedAt         time.Time
	Step              int // demo only
}

// A failed delivery attempt may be followed by another attempt.
func (s Snapshot) Terminal() bool {
	return s.Status == "delivered" || s.Status == "cancelled" || s.Status == "error"
}

func Mask(code string) string {
	if len(code) < 8 {
		return "••••"
	}
	return "•••• " + code[len(code)-4:]
}

// Matching carrier labels are explicitly mapped to EasyPost's API names.
// An omitted carrier requests detection. Never guess a carrier by length.
var carriers = []string{
	"USPS", "UPS", "UPSMailInnovations", "FedEx", "FedExDefault", "FedexSmartPost",
	"DHLExpress", "DhlEcs", "DHLPaket", "CanadaPost", "Purolator", "AustraliaPost",
	"RoyalMail", "DPD", "DPDUK", "Evri", "OnTrac", "OntracV3", "PostNL",
}

func carrierName(name string) string {
	if strings.EqualFold(name, "DHL") {
		return "DHLExpress"
	}
	for _, known := range carriers {
		if strings.EqualFold(name, known) {
			return known
		}
	}
	return ""
}

var grouped = regexp.MustCompile("^[0-9]{2,6}([ -][0-9]{2,6}){1,8}$")
var upsGrouped = regexp.MustCompile("(?i)^1Z[ -][A-Z0-9]{3}[ -][A-Z0-9]{3}[ -][A-Z0-9]{2}[ -][0-9]{4}[ -][0-9]{4}$")
var plain = regexp.MustCompile("^[A-Za-z0-9]{8,34}$")

func validCode(code string) bool {
	if !plain.MatchString(code) {
		return false
	}
	digits := 0
	for _, c := range code {
		if c >= '0' && c <= '9' {
			digits++
		}
	}
	return digits >= 6
}

// Parse accepts a bare code, a carrier-qualified code, or either preceded
// by "track". Never extract a candidate from a URL, a sentence or a batch.
func Parse(text string) (Request, error) {
	if len(text) > 128 {
		return Request{}, ErrInvalid
	}
	text = strings.TrimSpace(text)
	if strings.ContainsAny(text, "\r\n") {
		return Request{}, ErrInvalid
	}
	fields := strings.Fields(text)
	if len(fields) > 0 && strings.EqualFold(strings.TrimPrefix(fields[0], "/"), "track") {
		fields = fields[1:]
	}
	if len(fields) == 0 {
		return Request{}, ErrInvalid
	}

	var carrier string
	if label, number, found := strings.Cut(fields[0], ":"); found && number != "" {
		fields[0] = number
		carrier = carrierName(label)
		if carrier == "" {
			return Request{}, ErrInvalid
		}
	} else if len(fields) > 1 {
		for n := min(2, len(fields)-1); n > 0; n-- {
			label := strings.TrimSuffix(strings.Join(fields[:n], ""), ":")
			if carrier = carrierName(label); carrier != "" {
				fields = fields[n:]
				break
			}
		}
	}
	code := strings.TrimPrefix(strings.Join(fields, " "), "#")
	if grouped.MatchString(code) || upsGrouped.MatchString(code) {
		code = strings.NewReplacer(" ", "", "-", "").Replace(code)
	}
	if !validCode(code) {
		if len(fields) == 2 && validCode(fields[1]) {
			return Request{}, ErrCarrier
		}
		return Request{}, ErrInvalid
	}
	code = strings.ToUpper(code)
	if IsSample(code) {
		if carrier != "" && carrier != "UPS" {
			return Request{}, ErrCarrier
		}
		carrier = "UPS"
	}
	return Request{Code: code, Carrier: carrier}, nil
}

// Create registers a package only with an explicitly configured provider.
func (c *Client) Create(ctx context.Context, req Request) (Snapshot, error) {
	if !validCode(req.Code) || strings.ToUpper(req.Code) != req.Code || req.Carrier != "" && carrierName(req.Carrier) != req.Carrier {
		return Snapshot{}, ErrInvalid
	}
	if c.mode == "demo" || IsSample(req.Code) {
		return demo(req.Code, 0)
	}
	if strings.HasPrefix(req.Code, "DEMO") {
		return Snapshot{}, ErrInvalid
	}
	if c.mode == "test" {
		if !testCode(req.Code) || req.Carrier != "" && req.Carrier != "USPS" {
			return Snapshot{}, ErrInvalid
		}
		req.Carrier = "USPS"
	} else if testCode(req.Code) {
		return Snapshot{}, ErrInvalid
	}
	return c.track(ctx, req, "")
}

func testCode(s string) bool {
	// Only EasyPost's documented simulation codes can leave test mode.
	switch s {
	case "EZ1000000001", "EZ2000000002", "EZ3000000003", "EZ4000000004",
		"EZ5000000005", "EZ6000000006", "EZ7000000007":
		return true
	}
	return false
}

func (c *Client) Refresh(ctx context.Context, prev Snapshot) (Snapshot, error) {
	if prev.Terminal() {
		return prev, nil
	}
	if c.mode == "demo" || IsSample(prev.Code) {
		return demo(prev.Code, prev.Step+1)
	}
	if !trackerID.MatchString(prev.ID) || !validCode(prev.Code) || (c.mode == "test") != testCode(prev.Code) {
		return Snapshot{}, ErrInvalid
	}
	next, err := c.track(ctx, Request{Code: prev.Code}, prev.ID)
	if err == nil && next.UpdatedAt.Before(prev.UpdatedAt) {
		return prev, nil
	}
	return next, err
}

func demo(code string, step int) (Snapshot, error) {
	if !IsSample(code) {
		return Snapshot{}, ErrInvalid
	}
	s := Snapshot{
		ID: "demo_" + code, Code: code, Carrier: "UPS (sample)", Status: "in_transit",
		ETA: "2027-01-08", Location: "Tacoma, WA", Step: step,
		UpdatedAt: time.Date(2027, 1, 6, 14, 0, 0, 0, time.UTC),
	}
	if code == SampleDelay {
		if step == 1 {
			s.Detail = "weather_delay"
			s.UpdatedAt = time.Date(2027, 1, 7, 16, 0, 0, 0, time.UTC)
			return s, nil
		}
		step--
	}
	if step >= 1 {
		s.Location = "Seattle, WA"
		s.Status = "out_for_delivery"
		s.UpdatedAt = time.Date(2027, 1, 8, 16, 0, 0, 0, time.UTC)
	}
	if step >= 2 {
		s.Status = "delivered"
		s.ETA = ""
		s.UpdatedAt = time.Date(2027, 1, 8, 22, 30, 0, 0, time.UTC)
	}
	return s, nil
}
