// Package ticketdive provides a client for TicketDive artist and event data
// exposed via lumidive (https://lumidive.aooba.net).
package ticketdive

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

const defaultLumidiveBaseURL = "https://lumidive.aooba.net"

var (
	artistPathRegex    = regexp.MustCompile(`^/artist/([^/?#]+)`)
	lumidiveArtistPath = regexp.MustCompile(`^/api/v1/artists/([^/?#]+)`)
	eventPathRegex     = regexp.MustCompile(`^/event(?:/fc)?/([^/?#]+)`)
	shortEventRegex    = regexp.MustCompile(`^/([^/?#]+)`)
	rawIDRegex         = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
)

// Client calls lumidive endpoints to retrieve TicketDive artist events and details.
type Client struct {
	HTTPClient      *http.Client
	LumidiveBaseURL string
}

// NewClient constructs a ticketdive source client configured via LUMIDIVE_BASE_URL.
func NewClient(timeout time.Duration) *Client {
	base := strings.TrimSpace(os.Getenv("LUMIDIVE_BASE_URL"))
	if base == "" {
		base = defaultLumidiveBaseURL
	}
	return &Client{
		HTTPClient:      &http.Client{Timeout: timeout},
		LumidiveBaseURL: strings.TrimRight(base, "/"),
	}
}

// ArtistDetail represents the data payload returned by GET /api/v1/artists/{artistId}.
type ArtistDetail struct {
	ID     string        `json:"id"`
	Name   string        `json:"name"`
	URL    string        `json:"url"`
	Events []ArtistEvent `json:"events"`
}

// ArtistEvent summarizes one scheduled/active TicketDive event listed on an artist page.
type ArtistEvent struct {
	ID          string `json:"id"`
	Slug        string `json:"slug"`
	Title       string `json:"title"`
	URL         string `json:"url"`
	ImageSource string `json:"imageSource"`
	StartAt     string `json:"startAt"`
	EndAt       string `json:"endAt"`
	VenueName   string `json:"venueName"`
	SalesStatus string `json:"salesStatus"`
}

// Event represents detailed metadata returned by GET /api/v1/events/{eventId}.
type Event struct {
	ID           string        `json:"id"`
	Slug         string        `json:"slug"`
	Name         string        `json:"name"`
	Detail       string        `json:"detail"`
	Release      string        `json:"release"`
	URL          string        `json:"url"`
	ShortURL     string        `json:"shortUrl"`
	Stages       []Stage       `json:"stages"`
	Artists      []Artist      `json:"artists"`
	TicketGroups []TicketGroup `json:"ticketGroups"`
	Images       []string      `json:"images"`
}

// Stage represents a TicketDive stage schedule and venue entry.
type Stage struct {
	ID        string   `json:"id"`
	StageName string   `json:"stageName"`
	OpenAt    string   `json:"openAt"`
	StartAt   string   `json:"startAt"`
	Venue     Venue    `json:"venue"`
	Artists   []Artist `json:"artists"`
}

// Venue represents venue metadata inside a TicketDive stage.
type Venue struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

// Artist identifies a performer entry listed on an event.
type Artist struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
}

// TicketGroup groups ticket types under a sale phase (e.g. 一般販売).
type TicketGroup struct {
	ID            string       `json:"id"`
	Name          string       `json:"name"`
	ReceptionType string       `json:"receptionType"`
	Status        string       `json:"status"`
	Types         []TicketType `json:"types"`
}

// TicketType defines a concrete ticket tier and price.
type TicketType struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Detail    string `json:"detail"`
	Currency  string `json:"currency"`
	Price     int    `json:"price"`
	Fee       int    `json:"fee"`
	IsSoldOut bool   `json:"isSoldOut"`
	Status    string `json:"status"`
}

// ParseArtistID extracts a TicketDive artist ID/slug from either a raw ID or supported URL.
func ParseArtistID(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("ticketdive artist id or url is empty")
	}
	if !strings.Contains(trimmed, "://") && !strings.ContainsAny(trimmed, "/?#") {
		if !rawIDRegex.MatchString(trimmed) {
			return "", fmt.Errorf("invalid ticketdive artist id: %q", trimmed)
		}
		return trimmed, nil
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("invalid ticketdive artist url: %q", trimmed)
	}
	host := strings.ToLower(u.Hostname())
	var candidate string
	switch host {
	case "ticketdive.com", "www.ticketdive.com":
		if m := artistPathRegex.FindStringSubmatch(u.Path); len(m) == 2 {
			candidate = m[1]
		}
	case "lumidive.aooba.net":
		if m := lumidiveArtistPath.FindStringSubmatch(u.Path); len(m) == 2 {
			candidate = m[1]
		}
	default:
		if m := lumidiveArtistPath.FindStringSubmatch(u.Path); len(m) == 2 {
			candidate = m[1]
		}
	}
	if !rawIDRegex.MatchString(candidate) {
		return "", fmt.Errorf("unsupported ticketdive artist url: %q", trimmed)
	}
	return candidate, nil
}

// ExtractEventID returns the TicketDive event slug/ID when rawURL points to a TicketDive event page.
func ExtractEventID(rawURL string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	switch host {
	case "ticketdive.com", "www.ticketdive.com":
		if m := eventPathRegex.FindStringSubmatch(u.Path); len(m) == 2 && m[1] != "" {
			return m[1], true
		}
	case "t-dv.com", "www.t-dv.com":
		if m := shortEventRegex.FindStringSubmatch(u.Path); len(m) == 2 && m[1] != "" {
			return m[1], true
		}
	}
	return "", false
}

// CanonicalEventURL normalizes a TicketDive event URL using slug, id, or fallback URL.
func CanonicalEventURL(slug, id, fallbackURL string) string {
	s := strings.TrimSpace(slug)
	if s != "" {
		return "https://ticketdive.com/event/" + s
	}
	if extracted, ok := ExtractEventID(fallbackURL); ok {
		return "https://ticketdive.com/event/" + extracted
	}
	if i := strings.TrimSpace(id); i != "" {
		return "https://ticketdive.com/event/" + i
	}
	return strings.TrimSpace(fallbackURL)
}

type artistAPIEnvelope struct {
	Success bool         `json:"success"`
	Error   string       `json:"error"`
	Data    ArtistDetail `json:"data"`
}

type eventAPIEnvelope struct {
	Success bool   `json:"success"`
	Error   string `json:"error"`
	Data    Event  `json:"data"`
}

// GetArtist fetches artist metadata and associated events from lumidive.
func (c *Client) GetArtist(ctx context.Context, artistIDOrURL string) (ArtistDetail, error) {
	artistID, err := ParseArtistID(artistIDOrURL)
	if err != nil {
		return ArtistDetail{}, err
	}
	endpoint := fmt.Sprintf("%s/api/v1/artists/%s", strings.TrimRight(c.LumidiveBaseURL, "/"), url.PathEscape(artistID))
	var env artistAPIEnvelope
	if err := c.getJSON(ctx, endpoint, &env); err != nil {
		return ArtistDetail{}, fmt.Errorf("ticketdive artist %s: %w", artistID, err)
	}
	if !env.Success {
		return ArtistDetail{}, fmt.Errorf("ticketdive artist %s: %s", artistID, nonEmpty(env.Error, "unsuccessful response"))
	}
	return env.Data, nil
}

// GetEvent fetches full structured details for a single TicketDive event from lumidive.
func (c *Client) GetEvent(ctx context.Context, eventIDOrSlug string) (Event, error) {
	slug := strings.TrimSpace(eventIDOrSlug)
	if extracted, ok := ExtractEventID(slug); ok {
		slug = extracted
	}
	if slug == "" {
		return Event{}, fmt.Errorf("ticketdive event id is empty")
	}
	endpoint := fmt.Sprintf("%s/api/v1/events/%s", strings.TrimRight(c.LumidiveBaseURL, "/"), url.PathEscape(slug))
	var env eventAPIEnvelope
	if err := c.getJSON(ctx, endpoint, &env); err != nil {
		return Event{}, fmt.Errorf("ticketdive event %s: %w", slug, err)
	}
	if !env.Success {
		return Event{}, fmt.Errorf("ticketdive event %s: %s", slug, nonEmpty(env.Error, "unsuccessful response"))
	}
	return env.Data, nil
}

func (c *Client) getJSON(ctx context.Context, endpoint string, out interface{}) error {
	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 20 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		var errBody struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &errBody) == nil && errBody.Error != "" {
			return fmt.Errorf("status %d: %s", resp.StatusCode, errBody.Error)
		}
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

func nonEmpty(v, fallback string) string {
	if strings.TrimSpace(v) != "" {
		return v
	}
	return fallback
}
