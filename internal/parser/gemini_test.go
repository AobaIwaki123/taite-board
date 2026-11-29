package parser

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestGeminiClient_Parse_AIStudioMode(t *testing.T) {
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.RawQuery, "key=test-api-key") {
			t.Errorf("expected query param key=test-api-key, got %s", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(geminiResponse{
			Candidates: []struct {
				Content struct {
					Parts []struct {
						Text string `json:"text"`
					} `json:"parts"`
				} `json:"content"`
			}{
				{
					Content: struct {
						Parts []struct {
							Text string `json:"text"`
						} `json:"parts"`
					}{
						Parts: []struct {
							Text string `json:"text"`
						}{
							{Text: `{"date":"2026-11-04","venue_raw":"渋谷VIDENT","live_start_raw":"18:35","live_end_raw":"18:55","special_notes":"動員重要ライブ / クレジットカードのみ"}`},
						},
					},
				},
			},
		})
	}))
	defer mockServer.Close()

	client := NewGeminiClient("test-api-key", 5*time.Second)
	client.Endpoint = mockServer.URL

	resp, err := client.Parse(context.Background(), &ParseRequest{
		RequestID: "req-1",
		Text:      "11/4 渋谷VIDENT",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if resp.Candidate.Date != "2026-11-04" {
		t.Errorf("expected date 2026-11-04, got %s", resp.Candidate.Date)
	}
	if resp.Candidate.LiveStartRaw != "18:35" {
		t.Errorf("expected live_start_raw 18:35, got %s", resp.Candidate.LiveStartRaw)
	}
	if resp.Candidate.SpecialNotes != "動員重要ライブ / クレジットカードのみ" {
		t.Errorf("expected special_notes preserved, got %q", resp.Candidate.SpecialNotes)
	}
}

func TestGeminiClient_Parse_VertexAIKeylessMode(t *testing.T) {
	var capturedAuth string
	var capturedProject string

	mockVertexServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedAuth = r.Header.Get("Authorization")
		capturedProject = r.Header.Get("X-Goog-User-Project")

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(geminiResponse{
			Candidates: []struct {
				Content struct {
					Parts []struct {
						Text string `json:"text"`
					} `json:"parts"`
				} `json:"content"`
			}{
				{
					Content: struct {
						Parts []struct {
							Text string `json:"text"`
						} `json:"parts"`
					}{
						Parts: []struct {
							Text string `json:"text"`
						}{
							{Text: `{"date":"2026-11-04","venue_raw":"渋谷VIDENT","live_start_raw":"18:35","live_end_raw":"18:55","special_notes":"動員重要ライブ / クレジットカードのみ"}`},
						},
					},
				},
			},
		})
	}))
	defer mockVertexServer.Close()

	os.Setenv("GOOGLE_OAUTH_ACCESS_TOKEN", "mock-vertex-access-token")
	defer os.Unsetenv("GOOGLE_OAUTH_ACCESS_TOKEN")

	client := NewGeminiClient("", 5*time.Second)
	client.Endpoint = mockVertexServer.URL
	client.ProjectID = "test-project-123"

	// Point client HTTPClient transport to mockVertexServer to intercept the Vertex AI request
	client.HTTPClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		req.URL.Scheme = "http"
		req.URL.Host = mockVertexServer.Listener.Addr().String()
		return http.DefaultTransport.RoundTrip(req)
	})

	resp, err := client.Parse(context.Background(), &ParseRequest{
		RequestID: "req-keyless",
		Text:      "11/4 渋谷VIDENT",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if capturedAuth != "Bearer mock-vertex-access-token" {
		t.Errorf("expected Bearer mock-vertex-access-token, got %s", capturedAuth)
	}
	if capturedProject != "test-project-123" {
		t.Errorf("expected X-Goog-User-Project test-project-123, got %s", capturedProject)
	}
	if resp.Candidate.VenueRaw != "渋谷VIDENT" {
		t.Errorf("expected venue 渋谷VIDENT, got %s", resp.Candidate.VenueRaw)
	}
}

func TestGeminiClient_Parse_MultiEventArrayWithImageIndices(t *testing.T) {
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(geminiResponse{
			Candidates: []struct {
				Content struct {
					Parts []struct {
						Text string `json:"text"`
					} `json:"parts"`
				} `json:"content"`
			}{
				{
					Content: struct {
						Parts []struct {
							Text string `json:"text"`
						} `json:"parts"`
					}{
						Parts: []struct {
							Text string `json:"text"`
						}{
							{Text: `{"events":[{"title":"はなまるっVol.161","date":"2026-11-29","venue_raw":"SHIBUYA RING","live_start_raw":"12:30","live_end_raw":"12:50","photo_song":"いろとりどりのパレード","photo_song_number":4,"image_indices":[0,1]},{"title":"アイコレ","date":"2026-11-29","venue_raw":"横浜ランドマークホール","live_start_raw":"18:30","live_end_raw":"18:55","photo_song":"歌は甘い砂糖菓子","photo_song_number":1,"image_indices":[2,3]}]}`},
						},
					},
				},
			},
		})
	}))
	defer mockServer.Close()

	client := NewGeminiClient("test-key", 5*time.Second)
	client.Endpoint = mockServer.URL

	resp, err := client.Parse(context.Background(), &ParseRequest{RequestID: "req-multi", Text: "multi"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(resp.Candidates) != 2 {
		t.Fatalf("expected 2 candidates, got %d", len(resp.Candidates))
	}
	if resp.Candidate.Title != "はなまるっVol.161" || resp.Candidates[1].Title != "アイコレ" {
		t.Errorf("unexpected parsed titles: %+v", resp.Candidates)
	}
	if len(resp.Candidates[1].ImageIndices) != 2 || resp.Candidates[1].ImageIndices[0] != 2 || resp.Candidates[1].ImageIndices[1] != 3 {
		t.Errorf("expected image_indices [2 3], got %v", resp.Candidates[1].ImageIndices)
	}
}

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestCleanJSONText(t *testing.T) {
	cases := []struct {
		input    string
		expected string
	}{
		{"{\"key\": \"val\"}", "{\"key\": \"val\"}"},
		{"```json\n{\"key\": \"val\"}\n```", "{\"key\": \"val\"}"},
		{"```\n{\"key\": \"val\"}\n```", "{\"key\": \"val\"}"},
	}
	for _, tc := range cases {
		got := cleanJSONText(tc.input)
		if got != tc.expected {
			t.Errorf("cleanJSONText(%q) = %q, want %q", tc.input, got, tc.expected)
		}
	}
}
