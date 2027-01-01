package tracking

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestParseOnePackage(t *testing.T) {
	for text, want := range map[string]Request{
		"UPS 1Z 000 AA0 00 0000 0000":              {"1Z000AA00000000000", "UPS"},
		" /track ups 1z 8A3 V62 03 4927 3456 ":     {SampleDelivery, "UPS"},
		SampleDelay:                                {SampleDelay, "UPS"},
		"1z0000000000000000":                       {"1Z0000000000000000", ""},
		"track UPS:1z0000000000000000":             {"1Z0000000000000000", "UPS"},
		"/track Canada Post: #0000 0000 0000 0000": {"0000000000000000", "CanadaPost"},
		"fedexdefault 0000-0000-0000":              {"000000000000", "FedExDefault"},
	} {
		got, err := Parse(text)
		if err != nil || got != want {
			t.Errorf("%q: got %+v %v", text, got, err)
		}
	}
	for _, text := range []string{"", "demo", "track", "/track 🍎", "https://example.org/p/0000000000", "help me find 0000000000", "0000000000 0000000000", "USPS 0000000000\n0000000000", "UPS 0000000000 &ignore", "UNKNOWN 0000000000", "user@example.org", "📦0000000000"} {
		if _, err := Parse(text); err == nil {
			t.Errorf("unexpectedly parsed %q", text)
		}
	}
}

func TestDemoLocalProgressAndTermination(t *testing.T) {
	c, err := New("", "")
	if err != nil || c.http != nil {
		t.Fatal("default mode must be offline")
	}
	if _, err = c.Create(t.Context(), Request{Code: "0000000000"}); err != ErrInvalid {
		t.Fatal("demo accepted arbitrary code")
	}
	s, err := c.Create(t.Context(), Request{Code: SampleDelay})
	if err != nil || s.Status != "in_transit" || s.ETA != "2027-01-08" || Mask(s.Code) != "•••• 4321" {
		t.Fatalf("%+v %v", s, err)
	}
	s, err = c.Refresh(t.Context(), s)
	if err != nil || s.Detail != "weather_delay" || s.Terminal() {
		t.Fatalf("%+v %v", s, err)
	}
	s, err = c.Refresh(t.Context(), s)
	if err != nil || s.Status != "out_for_delivery" || s.Detail != "" {
		t.Fatalf("%+v %v", s, err)
	}
	s, err = c.Refresh(t.Context(), s)
	if err != nil || s.Status != "delivered" || s.ETA != "" || !s.Terminal() {
		t.Fatalf("%+v %v", s, err)
	}
	if again, err := c.Refresh(t.Context(), s); err != nil || again != s {
		t.Fatal("terminal state changed")
	}
}

type transport func(*http.Request) (*http.Response, error)

func TestSamplesNeverReachProvider(t *testing.T) {
	for mode, key := range map[string]string{"live": "EZAK-fixture", "test": "EZTK-fixture"} {
		c, err := New(mode, key)
		if err != nil {
			t.Fatal(err)
		}
		c.http.Transport = transport(func(*http.Request) (*http.Response, error) {
			t.Fatal("fictional shipment reached the provider")
			return nil, ErrInvalid
		})
		for _, code := range []string{SampleDelivery, SampleDelay} {
			scan, err := c.Create(t.Context(), Request{Code: code})
			if err != nil || scan.Carrier != "UPS (sample)" {
				t.Fatalf("expected local shipment: %+v %v", scan, err)
			}
			scan.ID = "trk_existing"
			if next, err := c.Refresh(t.Context(), scan); err != nil || next.Step != 1 {
				t.Fatalf("expected local update: %+v %v", next, err)
			}
		}
	}
}

func (rt transport) RoundTrip(req *http.Request) (*http.Response, error) { return rt(req) }
func reply(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func TestCreateAndRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, err := New("live", "EZAK-fixture")
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
			n++
			user, pw, ok := r.BasicAuth()
			if !ok || user != c.key || pw != "" {
				t.Fatal("wrong auth")
			}
			const url = "https://api.easypost.com/v2/trackers"
			const result = `{"mode":"production","id":"trk_demo","tracking_code":"0000000000","status":"in_transit","status_detail":"weather_delay","updated_at":"2027-04-03T01:00:00Z","signed_by":"Sensitive","public_url":"https://sensitive.example","carrier":"USPS","est_delivery_date":"2027-04-04T01:00:00Z","carrier_detail":{"est_delivery_date_local":"2027-04-03"},"tracking_details":[{"datetime":"2027-04-03T00:00:00Z","message":"Sensitive","tracking_location":{"city":"Boston","state":"MA","zip":"Sensitive"}},{"datetime":"2027-04-02T11:00:00Z","tracking_location":{"city":"Earlier"}}]}`
			switch n {
			case 1, 2:
				if r.URL.String() != url || r.Method != "POST" {
					t.Fatal("unexpected create route")
				}
				body, _ := io.ReadAll(r.Body)
				if string(body) == `{"tracker":{"tracking_code":"0000000000"}}` && n == 1 {
					return reply(422, `{"error":{"message":"Sensitive"}}`), nil
				}
				if n != 2 || string(body) != `{"tracker":{"carrier":"USPS","tracking_code":"0000000000"}}` {
					t.Fatal("unexpected create body")
				}
				return reply(201, result), nil
			case 3, 4:
				if r.URL.String() != url+"/trk_demo" || r.Method != "GET" || r.Body != nil {
					t.Fatal("unexpected refresh request")
				}
				if n == 3 {
					return reply(502, "Sensitive"), nil
				}
				return reply(200, strings.Replace(result, `"in_transit"`, `"delivered"`, 1)), nil
			default:
				t.Fatal("unexpected network request")
				return nil, nil
			}
		})
		req := Request{Code: "0000000000"}
		if _, err = c.Create(t.Context(), req); err != ErrCarrier {
			t.Fatal(err)
		}
		req.Carrier = "USPS"
		s, err := c.Create(t.Context(), req)
		data, _ := json.Marshal(s)
		if err != nil || s.Code != req.Code || s.ETA != "2027-04-03" || s.Detail != "weather_delay" || s.Location != "Boston, MA" || strings.Contains(strings.ToLower(string(data)), "sensitive") {
			t.Fatalf("%v: %s", err, data)
		}
		s, err = c.Refresh(t.Context(), s)
		if err != nil || n != 4 || !s.Terminal() || s.ETA != "" {
			t.Fatalf("%+v %v", s, err)
		}
	})
}

func TestProviderBoundaries(t *testing.T) {
	for mode, key := range map[string]string{"test": "EZAK-fixture", "live": "EZTK-fixture", "production": "EZAK-fixture"} {
		if _, err := New(mode, key); err != ErrConfig {
			t.Fatal("wrong key type accepted")
		}
	}
	c, _ := New("test", "EZTK-fixture")
	c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "POST" || r.URL.String() != trackersURL {
			t.Fatal("unsafe request")
		}
		body, _ := io.ReadAll(r.Body)
		if string(body) != `{"tracker":{"carrier":"USPS","tracking_code":"EZ3000000003"}}` {
			t.Fatal("unexpected data sent to test mode")
		}
		res := reply(307, "Sensitive")
		res.Header.Set("Location", "https://private.example/collect")
		return res, nil
	})
	if _, err := c.Create(t.Context(), Request{Code: "0000000000"}); err != ErrInvalid {
		t.Fatal(err)
	}
	if _, err := c.Refresh(t.Context(), Snapshot{ID: "trk_../../", Code: "EZ3000000003"}); err != ErrInvalid {
		t.Fatal(err)
	}
	if _, err := c.Create(t.Context(), Request{Code: "EZ3000000003"}); err != ErrTemporary {
		t.Fatal("redirect must fail closed")
	}
}

func TestRateLimitAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _ := New("test", "EZTK-fixture")
		count := 0
		c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
			count++
			res := reply(429, "Sensitive")
			res.Header.Set("Retry-After", "60")
			return res, nil
		})
		req := Request{Code: "EZ3000000003"}
		if _, err := c.Create(t.Context(), req); err != ErrTemporary {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		if _, err := c.Create(ctx, req); err != context.DeadlineExceeded || count != 1 {
			t.Error("ignored Retry-After or deadline")
		}
	})
}
