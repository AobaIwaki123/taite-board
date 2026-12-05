package resolve

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/AobaIwaki123/taite-board/internal/raw"
)

// GoldenVerifyFlags enables explicit assertions on intentionally empty boundaries
// (for example guaranteeing open-ended live times do not absorb pre-merch end times).
type GoldenVerifyFlags struct {
	AssertEmptyTitle      bool `json:"assert_empty_title,omitempty"`
	AssertIsPatch         bool `json:"assert_is_patch,omitempty"`
	AssertEmptyLiveEnd    bool `json:"assert_empty_live_end,omitempty"`
	AssertEmptyBenefitEnd bool `json:"assert_empty_benefit_end,omitempty"`
}

// GoldenExpectation specifies expected extracted fields for one event in a fixture.
type GoldenExpectation struct {
	Title               string            `json:"title,omitempty"`
	Date                string            `json:"date,omitempty"`
	VenueRaw            string            `json:"venue_raw,omitempty"`
	LiveStartRaw        string            `json:"live_start_raw,omitempty"`
	LiveEndRaw          string            `json:"live_end_raw,omitempty"`
	BenefitStartRaw     string            `json:"benefit_start_raw,omitempty"`
	BenefitEndRaw       string            `json:"benefit_end_raw,omitempty"`
	BenefitBoothRaw     string            `json:"benefit_booth_raw,omitempty"`
	AdmissionBonus      string            `json:"admission_bonus,omitempty"`
	TicketURL           string            `json:"ticket_url,omitempty"`
	PhotoAllowed        *bool             `json:"photo_allowed,omitempty"`
	PhotoSong           string            `json:"photo_song,omitempty"`
	PhotoSongNumber     int               `json:"photo_song_number,omitempty"`
	PhotoDevice         string            `json:"photo_device,omitempty"`
	SpecialNotesSub     []string          `json:"special_notes_contains,omitempty"`
	SpecialNotesNot     []string          `json:"special_notes_excludes,omitempty"`
	EventStatus         string            `json:"event_status,omitempty"`
	ImageIndices        []int             `json:"image_indices,omitempty"`
	Verify              GoldenVerifyFlags `json:"verify,omitempty"`
}

// GoldenCase represents a deterministic regression fixture under internal/resolve/testdata/cases/.
type GoldenCase struct {
	ID             string              `json:"id"`
	Description    string              `json:"description,omitempty"`
	Group          string              `json:"group,omitempty"`
	SourceURL      string              `json:"source_url,omitempty"`
	FetchedAt      string              `json:"fetched_at,omitempty"`
	ReviewRequired bool                `json:"review_required,omitempty"`
	Text           string              `json:"text"`
	Images         []string            `json:"images,omitempty"`
	Expected       []GoldenExpectation `json:"expected"`
}

// BuildGoldenCaseFromSession creates a GoldenCase draft from a verified schedule.json
// session object and raw post snapshot so operators only double-check rather than write from scratch.
func BuildGoldenCaseFromSession(group string, sess map[string]any, post *raw.Post) (GoldenCase, error) {
	if sess == nil {
		return GoldenCase{}, fmt.Errorf("session is nil")
	}
	sessID, _ := sess["id"].(string)
	if strings.TrimSpace(sessID) == "" {
		return GoldenCase{}, fmt.Errorf("session id is empty")
	}

	var exp GoldenExpectation
	exp.Title, _ = sess["title"].(string)
	// Strip trailing "@Area" if present in schedule title so it reflects base title cleanly when applicable
	exp.Date, _ = sess["date"].(string)
	if venue, ok := sess["venue"].(map[string]any); ok {
		exp.VenueRaw, _ = venue["name"].(string)
	}
	if live, ok := sess["live"].(map[string]any); ok {
		if st, _ := live["start_time"].(string); st != "" && st != "--:--" {
			exp.LiveStartRaw = st
		}
		if et, _ := live["end_time"].(string); et != "" && et != "--:--" {
			exp.LiveEndRaw = et
		} else if exp.LiveStartRaw != "" {
			exp.Verify.AssertEmptyLiveEnd = true
		}
	}
	if ben, ok := sess["benefit"].(map[string]any); ok {
		if st, _ := ben["start_time"].(string); st != "" && st != "--:--" {
			exp.BenefitStartRaw = st
		}
		if et, _ := ben["end_time"].(string); et != "" && et != "--:--" {
			exp.BenefitEndRaw = et
		} else if exp.BenefitStartRaw != "" {
			exp.Verify.AssertEmptyBenefitEnd = true
		}
		exp.BenefitBoothRaw, _ = ben["booth"].(string)
	}
	exp.AdmissionBonus, _ = sess["admission_bonus"].(string)
	if ticket, ok := sess["ticket"].(map[string]any); ok {
		exp.TicketURL, _ = ticket["url"].(string)
	}
	if photo, ok := sess["photo"].(map[string]any); ok {
		if allowed, ok := photo["allowed"].(bool); ok {
			exp.PhotoAllowed = &allowed
		}
		exp.PhotoSong, _ = photo["song"].(string)
		if num, ok := photo["song_number"].(float64); ok && num > 0 {
			exp.PhotoSongNumber = int(num)
		}
		exp.PhotoDevice, _ = photo["device"].(string)
	}
	if notes, _ := sess["special_notes"].(string); strings.TrimSpace(notes) != "" {
		for _, part := range strings.Split(notes, " / ") {
			t := strings.TrimSpace(part)
			if t != "" {
				exp.SpecialNotesSub = append(exp.SpecialNotesSub, t)
			}
		}
	}

	gc := GoldenCase{
		ID:             sessID,
		Description:    strings.TrimSpace(fmt.Sprintf("%s (%s) — double-check expected fields against raw text & flyer images", exp.Title, exp.Date)),
		Group:          group,
		ReviewRequired: true,
		Expected:       []GoldenExpectation{exp},
	}
	if post != nil {
		gc.SourceURL = post.URL
		gc.FetchedAt = post.FetchedAt
		gc.Text = post.Text
		gc.Images = append([]string(nil), post.Images...)
	}
	if gc.FetchedAt == "" {
		gc.FetchedAt = time.Now().Format(time.RFC3339)
	}
	return gc, nil
}

// MarshalGoldenCase serializes a GoldenCase into pretty JSON with trailing newline.
func MarshalGoldenCase(gc GoldenCase) ([]byte, error) {
	b, err := json.MarshalIndent(gc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}
