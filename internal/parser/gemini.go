package parser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/AobaIwaki123/taite-board/internal/candidate"
)

const (
	DefaultParserVersion = "2026-11-29.1"
	DefaultModelID       = "gemini-2.5-flash"
	DefaultPromptVersion = "event-v2"
)

// GeminiClient implements VisionParser using Google Gemini 2.5 Flash REST API (AI Studio or Vertex AI).
type GeminiClient struct {
	APIKey     string
	ProjectID  string
	HTTPClient *http.Client
	Endpoint   string
}

// NewGeminiClient creates a client for the Gemini REST endpoint.
func NewGeminiClient(apiKey string, timeout time.Duration) *GeminiClient {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	projectID := os.Getenv("GCP_PROJECT")
	if projectID == "" {
		projectID = "taite-board"
	}
	return &GeminiClient{
		APIKey:    apiKey,
		ProjectID: projectID,
		HTTPClient: &http.Client{
			Timeout: timeout,
		},
		Endpoint: "https://generativelanguage.googleapis.com/v1beta/models/gemini-2.5-flash:generateContent",
	}
}

func (c *GeminiClient) getAccessToken(ctx context.Context) (string, error) {
	if token := os.Getenv("GOOGLE_OAUTH_ACCESS_TOKEN"); token != "" {
		return token, nil
	}
	// Try GCP Compute / Cloud Run metadata server
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Metadata-Flavor", "Google")
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("metadata server unavailable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("metadata server returned status %d", resp.StatusCode)
	}
	var res struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return "", err
	}
	return res.AccessToken, nil
}

type geminiPart struct {
	Text       string           `json:"text,omitempty"`
	InlineData *geminiBlobData `json:"inline_data,omitempty"`
}

type geminiBlobData struct {
	MimeType string `json:"mime_type"`
	Data     string `json:"data"` // base64
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

type geminiRequest struct {
	Contents          []geminiContent `json:"contents"`
	SystemInstruction *geminiContent  `json:"systemInstruction,omitempty"`
	GenerationConfig  map[string]any  `json:"generationConfig,omitempty"`
}

type geminiResponse struct {
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"content"`
	} `json:"candidates"`
	UsageMetadata struct {
		PromptTokenCount     int `json:"promptTokenCount"`
		CandidatesTokenCount int `json:"candidatesTokenCount"`
	} `json:"usageMetadata"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type extractedEvent struct {
	Title           string                  `json:"title"`
	Date            string                  `json:"date"`
	VenueRaw        string                  `json:"venue_raw"`
	LiveStartRaw    string                  `json:"live_start_raw"`
	LiveEndRaw      string                  `json:"live_end_raw"`
	BenefitStartRaw string                  `json:"benefit_start_raw"`
	BenefitEndRaw   string                  `json:"benefit_end_raw"`
	BenefitBoothRaw string                  `json:"benefit_booth_raw"`
	AdmissionBonus  string                  `json:"admission_bonus"`
	TicketURL       string                  `json:"ticket_url"`
	TicketPrices    []candidate.TicketPrice `json:"ticket_prices"`
	PhotoSong       string                  `json:"photo_song"`
	PhotoSongNumber int                     `json:"photo_song_number"`
	PhotoDevice     string                  `json:"photo_device"`
	SpecialNotes    string                  `json:"special_notes"`
	EventStatus     string                  `json:"event_status"`
	ImageIndices    []int                   `json:"image_indices"`
}

func (e extractedEvent) toCandidate() candidate.EventCandidate {
	return candidate.EventCandidate{
		Title:           strings.TrimSpace(e.Title),
		Date:            strings.TrimSpace(e.Date),
		VenueRaw:        strings.TrimSpace(e.VenueRaw),
		LiveStartRaw:    strings.TrimSpace(e.LiveStartRaw),
		LiveEndRaw:      strings.TrimSpace(e.LiveEndRaw),
		BenefitStartRaw: strings.TrimSpace(e.BenefitStartRaw),
		BenefitEndRaw:   strings.TrimSpace(e.BenefitEndRaw),
		BenefitBoothRaw: strings.TrimSpace(e.BenefitBoothRaw),
		AdmissionBonus:  strings.TrimSpace(e.AdmissionBonus),
		TicketURL:       strings.TrimSpace(e.TicketURL),
		TicketPrices:    e.TicketPrices,
		PhotoSong:       strings.TrimSpace(e.PhotoSong),
		PhotoSongNumber: e.PhotoSongNumber,
		PhotoDevice:     strings.TrimSpace(e.PhotoDevice),
		SpecialNotes:    strings.TrimSpace(e.SpecialNotes),
		EventStatus:     strings.TrimSpace(e.EventStatus),
		ImageIndices:    e.ImageIndices,
	}
}

type extractedOutput struct {
	extractedEvent
	Events   []extractedEvent `json:"events"`
	Evidence []struct {
		Field      string  `json:"field"`
		Source     string  `json:"source"`
		Quote      string  `json:"quote"`
		Confidence float64 `json:"confidence"`
	} `json:"evidence"`
}

// Parse sends the post text and timetable images to Gemini 2.5 Flash for structured extraction.
func (c *GeminiClient) Parse(ctx context.Context, req *ParseRequest) (*ParseResponse, error) {
	modelID := req.ModelID
	if modelID == "" {
		modelID = DefaultModelID
	}
	parserVer := req.ParserVersion
	if parserVer == "" {
		parserVer = DefaultParserVersion
	}
	promptVer := req.PromptVersion
	if promptVer == "" {
		promptVer = DefaultPromptVersion
	}

	// 1. Prepare User Parts
	var parts []geminiPart
	promptText := fmt.Sprintf("Tweet Text:\n%s\n\nTarget idol group: リボンクロック (リボクロ / Ribbon Clock)\nPlease extract timetable times.", req.Text)
	parts = append(parts, geminiPart{Text: promptText})

	// 2. Fetch and embed images
	imagesCount := 0
	for _, m := range req.Media {
		if m.InputURL == "" {
			continue
		}
		imgBytes, contentType, err := c.fetchImage(ctx, m.InputURL)
		if err != nil {
			continue
		}
		if contentType == "" {
			contentType = "image/jpeg"
		}
		parts = append(parts, geminiPart{
			InlineData: &geminiBlobData{
				MimeType: contentType,
				Data:     base64.StdEncoding.EncodeToString(imgBytes),
			},
		})
		imagesCount++
	}

	// 3. Build Request
	geminiReq := geminiRequest{
		SystemInstruction: &geminiContent{
			Parts: []geminiPart{
				{
					Text: `You are an accurate timetable parsing agent for Japanese idol events.
Target group: "リボンクロック" (Ribbon Clock, リボクロ).
If the post announces multiple distinct live events (e.g. ① and ②, or multiple dates/venues), return all of them in "events" with 0-based "image_indices" matching the attached image order (e.g. [0, 1] for event 1, [2, 3] for event 2).
Extract the following JSON strictly:
{
  "events": [
    {
      "title": "Event title without decorative emojis",
      "date": "YYYY-MM-DD",
      "venue_raw": "Venue name",
      "live_start_raw": "HH:MM",
      "live_end_raw": "HH:MM",
      "benefit_start_raw": "HH:MM",
      "benefit_end_raw": "HH:MM",
      "benefit_booth_raw": "Benefit booth / table / timing label (e.g. 並行A, ロビーB, 終演後)",
      "admission_bonus": "Nomination admission bonus (do NOT put benefit session times here)",
      "ticket_url": "Ticket sales URL if present",
      "ticket_prices": [
        {"tier": "Ticket tier label (e.g. 前方, 一般, 前売, 当日)", "price": "Display price (e.g. ¥4,000, ¥2,500 (+1D), 無料)", "amount": 4000}
      ],
      "photo_song": "Allowed song title if photo/video is allowed",
      "photo_song_number": 0,
      "photo_device": "still_only or video_ok or photo_ok or empty string",
      "special_notes": "Important operational caveats (動員重要, cashback/early-bird, member absence/solo, attire, multi-slots, entry/payment notes; empty string if none; do NOT duplicate venue, prices, bonus, or photo rules)",
      "event_status": "cancelled, postponed, or empty string",
      "image_indices": [0]
    }
  ],
  "evidence": [
    {"field": "live_start_raw", "source": "image", "quote": "18:30", "confidence": 0.95}
  ]
}
If a field is not found, leave as empty string. Do not hallucinate.`,
				},
			},
		},
		Contents: []geminiContent{
			{
				Role:  "user",
				Parts: parts,
			},
		},
		GenerationConfig: map[string]any{
			"temperature": 0.1,
		},
	}
	if c.APIKey != "" {
		geminiReq.GenerationConfig["response_mime_type"] = "application/json"
	}

	reqBody, err := json.Marshal(geminiReq)
	if err != nil {
		return nil, fmt.Errorf("encoding gemini request: %w", err)
	}

	var apiURL string
	var bearerToken string

	if c.APIKey != "" {
		apiURL = fmt.Sprintf("%s?key=%s", c.Endpoint, c.APIKey)
	} else {
		token, err := c.getAccessToken(ctx)
		if err != nil {
			return nil, fmt.Errorf("authenticating with gcp vertex ai: %w", err)
		}
		bearerToken = token
		project := c.ProjectID
		if project == "" {
			project = "taite-board"
		}
		apiURL = fmt.Sprintf("https://us-central1-aiplatform.googleapis.com/v1/projects/%s/locations/us-central1/publishers/google/models/gemini-2.5-flash-image:generateContent", project)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(reqBody))
	if err != nil {
		return nil, fmt.Errorf("creating http request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if bearerToken != "" {
		httpReq.Header.Set("Authorization", "Bearer "+bearerToken)
		httpReq.Header.Set("X-Goog-User-Project", c.ProjectID)
	}

	httpResp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("calling gemini api: %w", err)
	}
	defer httpResp.Body.Close()

	respBytes, err := io.ReadAll(httpResp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading gemini response body: %w", err)
	}

	var geminiResp geminiResponse
	if err := json.Unmarshal(respBytes, &geminiResp); err != nil {
		return nil, fmt.Errorf("parsing gemini response: %w", err)
	}

	if geminiResp.Error != nil {
		return nil, fmt.Errorf("gemini api error (code %d): %s", geminiResp.Error.Code, geminiResp.Error.Message)
	}

	if len(geminiResp.Candidates) == 0 || len(geminiResp.Candidates[0].Content.Parts) == 0 {
		return nil, fmt.Errorf("gemini returned no candidates")
	}

	rawText := strings.TrimSpace(geminiResp.Candidates[0].Content.Parts[0].Text)
	jsonText := cleanJSONText(rawText)
	var out extractedOutput
	if err := json.Unmarshal([]byte(jsonText), &out); err != nil {
		return nil, fmt.Errorf("parsing extracted json from gemini: %w (content: %s)", err, jsonText)
	}

	var evidences []candidate.Evidence
	for _, e := range out.Evidence {
		evidences = append(evidences, candidate.Evidence{
			Field:      e.Field,
			Source:     e.Source,
			Quote:      e.Quote,
			Confidence: e.Confidence,
		})
	}

	var cands []candidate.EventCandidate
	if len(out.Events) > 0 {
		for _, ev := range out.Events {
			cands = append(cands, ev.toCandidate())
		}
	} else {
		cands = append(cands, out.extractedEvent.toCandidate())
	}

	status := candidate.StatusNeedsReview
	for _, c := range cands {
		if c.LiveStartRaw != "" {
			status = candidate.StatusCompleted
			break
		}
	}

	return &ParseResponse{
		RequestID:     req.RequestID,
		Status:        status,
		ParserVersion: parserVer,
		ModelID:       modelID,
		PromptVersion: promptVer,
		Candidate:     cands[0],
		Candidates:    cands,
		Evidence:      evidences,
		Usage: UsageStats{
			InputImages:  imagesCount,
			InputTokens:  geminiResp.UsageMetadata.PromptTokenCount,
			OutputTokens: geminiResp.UsageMetadata.CandidatesTokenCount,
		},
	}, nil
}

func cleanJSONText(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "```json") {
		s = strings.TrimPrefix(s, "```json")
	} else if strings.HasPrefix(s, "```") {
		s = strings.TrimPrefix(s, "```")
	}
	if strings.HasSuffix(s, "```") {
		s = strings.TrimSuffix(s, "```")
	}
	return strings.TrimSpace(s)
}

func (c *GeminiClient) fetchImage(ctx context.Context, imageURL string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, imageURL, nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("downloading image returned status: %d", resp.StatusCode)
	}

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, "", err
	}
	contentType := resp.Header.Get("Content-Type")
	return data, contentType, nil
}
