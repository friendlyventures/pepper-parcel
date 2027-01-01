package card

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/friendlyventures/pepper-parcel/internal/tracking"
)

func TestPrivateShipment(t *testing.T) {
	s := tracking.Snapshot{
		ID: "provider-id", Carrier: "UPS (sample)", Code: "1Z8A3V620349274321",
		Status: "in_transit", Location: "Tacoma, WA", ETA: "2027-01-08",
	}
	const id = "pkg.example"
	b := Render(id, s, false)
	var card struct{ Fallback string }
	if err := json.Unmarshal(b, &card); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte(s.Code)) || bytes.Contains(b, []byte(s.ID)) {
		t.Fatal("raw tracking number or provider ID in message")
	}
	if !strings.Contains(card.Fallback, "•••• 4321") || strings.Contains(card.Fallback, "Tacoma") {
		t.Fatalf("unsafe or unidentifiable preview %q", card.Fallback)
	}
	s.Detail = "weather_delay"
	delayed := Render(id, s, true)
	if !bytes.Contains(delayed, []byte("Weather delay")) || bytes.Contains(delayed, []byte("Expected")) {
		t.Fatal("the exception should replace the expected arrival")
	}
	if !bytes.Contains(delayed, []byte("unmute."+id)) || !bytes.Contains(delayed, []byte(`"confirm"`)) {
		t.Fatal("muted watch needs Unmute and confirmation to stop")
	}
	if bytes.Contains(RenderTest(id, s), []byte("actionId")) {
		t.Fatal("one-off test snapshot offered watch controls")
	}
	s.Status = "delivered"
	final := Render(id, s, true)
	if !bytes.Contains(final, []byte("Delivered")) || bytes.Contains(final, []byte("actionId")) || bytes.Contains(final, []byte("Muted")) {
		t.Fatal("delivered package should be final even after a delay and mute")
	}
}

func TestPreviewByteLimit(t *testing.T) {
	var card struct{ Fallback string }
	b := Info("prompt", "Track", strings.Repeat("🚚", 70))
	if err := json.Unmarshal(b, &card); err != nil {
		t.Fatal(err)
	}
	if len(card.Fallback) > 256 || !strings.HasSuffix(card.Fallback, "🚚…") {
		t.Fatal("preview split a character or exceeded the byte limit")
	}
}
