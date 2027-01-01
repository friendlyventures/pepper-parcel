// Package card renders private Pepper message views from normalized tracking data.
package card

import (
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/friendlyventures/pepper-parcel/internal/tracking"
)

// The three original illustrations mark milestones, not a location or
// a guessed percentage of the trip. Labels carry the same information.
//
//go:embed transit.jpg
var inTransit []byte

//go:embed delivery.jpg
var outForDelivery []byte

//go:embed delivered.jpg
var delivered []byte

type block struct {
	Type    string  `json:"type"`
	Text    string  `json:"text,omitempty"`
	Style   string  `json:"style,omitempty"`
	Label   string  `json:"label,omitempty"`
	Action  string  `json:"actionId,omitempty"`
	Confirm string  `json:"confirm,omitempty"`
	Blocks  []block `json:"blocks,omitempty"`
	Image   string  `json:"image,omitempty"`
	Alt     string  `json:"alt,omitempty"`
}

func message(id, title, fallback string, blocks ...block) json.RawMessage {
	if len(fallback) > 256 {
		fallback = fallback[:253]
		for !utf8.ValidString(fallback) {
			fallback = fallback[:len(fallback)-1]
		}
		fallback = strings.TrimSpace(fallback) + "…"
	}
	data, _ := json.Marshal(map[string]any{
		"id": id, "surface": "message", "title": title, "fallback": fallback, "blocks": blocks,
	})
	return data
}

func buttons(first, second block) block {
	return block{Type: "row", Blocks: []block{first, second}}
}

// Info renders a prompt or an error using operator-authored copy.
func Info(id, title, body string) json.RawMessage {
	return message(id, title, title+" · "+body, block{Type: "text", Text: body})
}

// Consent asks before the bot sends a tracking number to a provider.
func Consent(id, masked, carrier string) json.RawMessage {
	title := packageTitle(masked, carrier)
	const body = "Tracking shares this number with EasyPost. Your operator may be charged."
	return message(id, title, "Track this package? "+body,
		block{Type: "text", Style: "title", Text: "Track this package?"},
		block{Type: "text", Text: body},
		buttons(block{Type: "button", Label: "Cancel", Action: "cancel." + id},
			block{Type: "button", Label: "Track", Style: "primary", Action: "track." + id}))
}

func packageTitle(masked, carrier string) string {
	if carrier == "" {
		return "Package · " + masked
	}
	return carrier + " · " + masked
}

func stage(s tracking.Snapshot) (status string, image []byte) {
	switch s.Status {
	case "delivered":
		return "Delivered", delivered
	case "available_for_pickup":
		return "Ready for pickup", nil
	case "return_to_sender":
		return "Returning to sender", nil
	case "cancelled":
		return "Cancelled", nil
	case "error":
		return "Tracking unavailable", nil
	}
	switch s.Detail {
	case "weather_delay":
		return "Weather delay", nil
	case "delayed", "missorted":
		return "Delayed", nil
	case "delivery_exception", "transit_exception":
		return "Delivery exception", nil
	case "damaged":
		return "Package damaged", nil
	case "lost":
		return "Package lost", nil
	case "held":
		return "Held by carrier", nil
	case "refused":
		return "Delivery refused", nil
	case "address_correction":
		return "Address correction", nil
	case "expired":
		return "Tracking expired", nil
	case "awaiting_information":
		return "Awaiting information", nil
	}
	switch s.Status {
	case "pre_transit":
		return "Awaiting pickup", nil
	case "in_transit":
		return "In transit", inTransit
	case "out_for_delivery":
		return "Out for delivery", outForDelivery
	case "failure":
		return "Delivery exception", nil
	}
	return "Awaiting an update", nil
}

// Render revises the existing message in place. The fallback is safe for
// notification previews and never includes a location or raw parcel ID.
func Render(id string, s tracking.Snapshot, muted bool) json.RawMessage {
	return render(id, s, muted, false)
}

// RenderTest shows a single provider test snapshot, never a watch.
func RenderTest(id string, s tracking.Snapshot) json.RawMessage {
	return render(id, s, false, true)
}

func render(id string, s tracking.Snapshot, muted, sample bool) json.RawMessage {
	title := packageTitle(tracking.Mask(s.Code), s.Carrier)
	status, image := stage(s)
	if sample {
		title += " · Test"
	} else if muted && !s.Terminal() {
		title += " · Muted"
	}
	var blocks []block
	fallback := status + " · " + title
	if image != nil {
		blocks = append(blocks, block{Type: "image", Alt: status, Image: base64.StdEncoding.EncodeToString(image)})
	}
	blocks = append(blocks, block{Type: "text", Style: "title", Text: status})
	if image != nil && !s.Terminal() {
		if eta, err := time.Parse(time.DateOnly, s.ETA); err == nil {
			expected := eta.Format("Expected Monday, Jan 2")
			blocks = append(blocks, block{Type: "text", Text: expected})
			fallback += " · " + expected
		}
	}
	var notes []string
	if s.Location != "" {
		notes = append(notes, s.Location)
	}
	if !s.UpdatedAt.IsZero() {
		notes = append(notes, s.UpdatedAt.UTC().Format("Jan 2, 15:04 UTC"))
	}
	if len(notes) > 0 {
		blocks = append(blocks, block{Type: "text", Style: "caption", Text: strings.Join(notes, " · ")})
	}
	if !sample && !s.Terminal() {
		mute := block{Type: "button", Label: "Mute", Action: "mute." + id}
		if muted {
			mute.Label, mute.Action = "Unmute", "unmute."+id
		}
		blocks = append(blocks, buttons(mute, block{Type: "button", Label: "Stop tracking", Action: "stop." + id, Style: "destructive", Confirm: "Stop tracking this package?"}))
	}
	return message(id, title, fallback, blocks...)
}
