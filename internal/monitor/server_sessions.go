package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/AobaIwaki123/taite-board/internal/schedule"
)

func registerSessionRoutes(mux *http.ServeMux, cfg HandlerConfig, locker *groupLocker) {
	mux.HandleFunc("/api/sessions", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			handleListSessions(w, r, cfg)
		case http.MethodDelete:
			handleDeleteSession(w, r, cfg, locker)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})

	mux.HandleFunc("/api/sessions/remove-image", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Group     string `json:"group"`
			SessionID string `json:"session_id"`
			ImageURL  string `json:"image_url"`
		}
		if !decodeJSONBody(w, r, &req, false) {
			return
		}
		group := normalizeGroupName(req.Group)
		sessionID := strings.TrimSpace(req.SessionID)
		imageURL := strings.TrimSpace(req.ImageURL)
		if sessionID == "" || imageURL == "" {
			writeJSONError(w, http.StatusBadRequest, "session_id and image_url are required")
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()

		remaining := 0
		err := updateGroupSchedule(ctx, cfg, locker, group, func(rawBytes []byte) ([]byte, error) {
			updated, rem, remErr := schedule.ApplyRemoveSessionImage(rawBytes, sessionID, imageURL)
			if remErr != nil {
				return nil, remErr
			}
			remaining = rem
			return updated, nil
		})
		if err != nil {
			if errors.Is(err, schedule.ErrSessionNotFound) || errors.Is(err, schedule.ErrImageNotFound) {
				writeJSONError(w, http.StatusNotFound, err.Error())
				return
			}
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":           "removed",
			"group":            group,
			"session_id":       sessionID,
			"remaining_images": remaining,
		})
	})
}

func handleListSessions(w http.ResponseWriter, r *http.Request, cfg HandlerConfig) {
	group := normalizeGroupName(r.URL.Query().Get("group"))
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	rawBytes, _, err := readGroupSchedule(ctx, cfg, group)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("reading schedule for %s: %v", group, err))
		return
	}

	var doc struct {
		CurrentNextID string `json:"current_next_id"`
		Sessions      []struct {
			ID    string `json:"id"`
			Date  string `json:"date"`
			Title string `json:"title"`
			Venue struct {
				Name string `json:"name"`
			} `json:"venue"`
			Live struct {
				StartTime string `json:"start_time"`
				EndTime   string `json:"end_time"`
			} `json:"live"`
			Benefit *struct {
				StartTime string `json:"start_time"`
				EndTime   string `json:"end_time"`
				Booth     string `json:"booth"`
			} `json:"benefit"`
			Ticket *struct {
				URL    string                 `json:"url"`
				Prices []schedule.TicketPrice `json:"prices"`
			} `json:"ticket"`
			AdmissionBonus string `json:"admission_bonus"`
			Photo          *struct {
				Rule         string   `json:"rule"`
				AllowedSongs []string `json:"allowed_songs"`
				SongNumber   int      `json:"song_number"`
				Device       string   `json:"device"`
			} `json:"photo"`
			SpecialNotes string `json:"special_notes"`
			ImageURL     string `json:"image_url"`
			Images       []struct {
				URL string `json:"url"`
			} `json:"images"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(rawBytes, &doc); err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("parsing schedule json: %v", err))
		return
	}

	type sessionSummary struct {
		ID              string                 `json:"id"`
		Date            string                 `json:"date"`
		Title           string                 `json:"title"`
		Venue           string                 `json:"venue"`
		LiveStart       string                 `json:"live_start"`
		LiveEnd         string                 `json:"live_end"`
		BenefitStart    string                 `json:"benefit_start"`
		BenefitEnd      string                 `json:"benefit_end"`
		Booth           string                 `json:"booth,omitempty"`
		TicketURL       string                 `json:"ticket_url,omitempty"`
		TicketPrices    []schedule.TicketPrice `json:"ticket_prices,omitempty"`
		AdmissionBonus  string                 `json:"admission_bonus,omitempty"`
		PhotoRule       string                 `json:"photo_rule,omitempty"`
		PhotoSong       string                 `json:"photo_song,omitempty"`
		PhotoSongNumber int                    `json:"photo_song_number,omitempty"`
		PhotoDevice     string                 `json:"photo_device,omitempty"`
		SpecialNotes    string                 `json:"special_notes,omitempty"`
		Images          []string               `json:"images,omitempty"`
	}
	items := make([]sessionSummary, 0, len(doc.Sessions))
	for _, s := range doc.Sessions {
		item := sessionSummary{
			ID:             s.ID,
			Date:           s.Date,
			Title:          s.Title,
			Venue:          s.Venue.Name,
			LiveStart:      s.Live.StartTime,
			LiveEnd:        s.Live.EndTime,
			AdmissionBonus: s.AdmissionBonus,
			SpecialNotes:   s.SpecialNotes,
		}
		if s.Benefit != nil {
			item.BenefitStart = s.Benefit.StartTime
			item.BenefitEnd = s.Benefit.EndTime
			item.Booth = s.Benefit.Booth
		}
		if s.Ticket != nil {
			item.TicketURL = s.Ticket.URL
			item.TicketPrices = s.Ticket.Prices
		}
		if s.Photo != nil {
			item.PhotoRule = s.Photo.Rule
			item.PhotoSongNumber = s.Photo.SongNumber
			item.PhotoDevice = s.Photo.Device
			if len(s.Photo.AllowedSongs) > 0 {
				item.PhotoSong = s.Photo.AllowedSongs[0]
			}
		}
		if len(s.Images) > 0 {
			for _, im := range s.Images {
				if u := strings.TrimSpace(im.URL); u != "" {
					item.Images = append(item.Images, u)
				}
			}
		} else if u := strings.TrimSpace(s.ImageURL); u != "" {
			item.Images = []string{u}
		}
		items = append(items, item)
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"group":           group,
		"current_next_id": doc.CurrentNextID,
		"storage":         storageModeLabel(cfg),
		"sessions":        items,
	})
}

func handleDeleteSession(w http.ResponseWriter, r *http.Request, cfg HandlerConfig, locker *groupLocker) {
	group := normalizeGroupName(r.URL.Query().Get("group"))
	sessionID := strings.TrimSpace(r.URL.Query().Get("id"))
	if sessionID == "" {
		writeJSONError(w, http.StatusBadRequest, "id query parameter is required")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	err := updateGroupSchedule(ctx, cfg, locker, group, func(rawBytes []byte) ([]byte, error) {
		return schedule.ApplyDeleteSession(rawBytes, sessionID)
	})
	if err != nil {
		if errors.Is(err, schedule.ErrSessionNotFound) {
			writeJSONError(w, http.StatusNotFound, err.Error())
			return
		}
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"status":     "deleted",
		"group":      group,
		"session_id": sessionID,
	})
}
