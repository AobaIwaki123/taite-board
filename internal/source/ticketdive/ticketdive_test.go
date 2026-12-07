package ticketdive

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestParseArtistIDAndExtractEventID(t *testing.T) {
	cases := []struct {
		raw  string
		want string
		ok   bool
	}{
		{"J3RPVcLyTmMvWcXgs7dd", "J3RPVcLyTmMvWcXgs7dd", true},
		{"https://ticketdive.com/artist/J3RPVcLyTmMvWcXgs7dd", "J3RPVcLyTmMvWcXgs7dd", true},
		{"https://lumidive.aooba.net/api/v1/artists/J3RPVcLyTmMvWcXgs7dd", "J3RPVcLyTmMvWcXgs7dd", true},
		{"https://ticketdive.com/event/idolegion153", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, err := ParseArtistID(tc.raw)
		if tc.ok && (err != nil || got != tc.want) {
			t.Fatalf("ParseArtistID(%q) = (%q, %v), want (%q, nil)", tc.raw, got, err, tc.want)
		}
		if !tc.ok && err == nil {
			t.Fatalf("ParseArtistID(%q) expected error, got %q", tc.raw, got)
		}
	}

	evCases := []struct {
		raw  string
		want string
		ok   bool
	}{
		{"https://ticketdive.com/event/idolegion153", "idolegion153", true},
		{"https://ticketdive.com/event/fc/abc123?foo=1", "abc123", true},
		{"https://t-dv.com/KP_1208", "KP_1208", true},
		{"https://tiget.net/events/123", "", false},
	}
	for _, tc := range evCases {
		got, ok := ExtractEventID(tc.raw)
		if ok != tc.ok || got != tc.want {
			t.Fatalf("ExtractEventID(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestClient_GetArtistAndGetEvent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/artists/J3RPVcLyTmMvWcXgs7dd":
			_, _ = w.Write([]byte(`{
				"success": true,
				"data": {
					"id": "J3RPVcLyTmMvWcXgs7dd",
					"name": "リボンクロック",
					"events": [
						{"id": "BnGt", "slug": "idolegion153", "title": "『NEO IDOLEGION FREELIVE Vol.153』", "url": "https://ticketdive.com/event/idolegion153", "startAt": "2026-12-09T06:40:00.000Z", "venueName": "DHNoA"}
					]
				}
			}`))
		case "/api/v1/events/idolegion153":
			_, _ = w.Write([]byte(`{
				"success": true,
				"data": {
					"id": "BnGt",
					"slug": "idolegion153",
					"name": "『NEO IDOLEGION FREELIVE Vol.153』",
					"url": "https://ticketdive.com/event/idolegion153",
					"images": ["https://example.com/flyer.webp"]
				}
			}`))
		case "/api/v1/events/KP_1208":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"success":false,"error":"upstream imageSource object"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := &Client{HTTPClient: &http.Client{Timeout: 5 * time.Second}, LumidiveBaseURL: srv.URL}
	artist, err := client.GetArtist(context.Background(), "https://ticketdive.com/artist/J3RPVcLyTmMvWcXgs7dd")
	if err != nil {
		t.Fatalf("GetArtist failed: %v", err)
	}
	if len(artist.Events) != 1 || artist.Events[0].Slug != "idolegion153" {
		t.Fatalf("unexpected artist events: %+v", artist.Events)
	}

	ev, err := client.GetEvent(context.Background(), "idolegion153")
	if err != nil {
		t.Fatalf("GetEvent failed: %v", err)
	}
	if ev.Name == "" || len(ev.Images) != 1 {
		t.Fatalf("unexpected event detail: %+v", ev)
	}

	if _, err := client.GetEvent(context.Background(), "KP_1208"); err == nil {
		t.Fatalf("expected error for HTTP 500 response")
	}
}
