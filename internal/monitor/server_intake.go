package monitor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/AobaIwaki123/taite-board/internal/candidate"
	"github.com/AobaIwaki123/taite-board/internal/parser"
	"github.com/AobaIwaki123/taite-board/internal/resolve"
	"github.com/AobaIwaki123/taite-board/internal/schedule"
	"github.com/AobaIwaki123/taite-board/internal/scrape"
)

func registerIntakeRoutes(mux *http.ServeMux, collector *Collector, fetcher PostFetcher, resolver IntakeResolver, cfg HandlerConfig, locker *groupLocker) {
	type intakeRequest struct {
		URL string `json:"url"`
	}

	mux.HandleFunc("/api/intake", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		var req intakeRequest
		if !decodeJSONBody(w, r, &req, false) {
			return
		}

		targetURL := strings.TrimSpace(req.URL)
		if targetURL == "" {
			http.Error(w, "url is required", http.StatusBadRequest)
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()

		post, err := fetcher.FetchPost(ctx, targetURL)
		if err != nil {
			errMsg := fmt.Sprintf("failed to fetch post: %v", err)
			recordAndNotifyFailure(collector, cfg, "intake_error", "ribonclock", "", "", "", targetURL, errMsg)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"error": errMsg,
			})
			return
		}

		var (
			cands     []candidate.EventCandidate
			evidences []candidate.Evidence
			needsAI   bool
		)
		if mr, ok := resolver.(MultiIntakeResolver); ok {
			var opts []resolve.ResolveOption
			if refTime, err := parseReferenceTime(post.FetchedAt); err == nil {
				opts = append(opts, resolve.WithReferenceTime(refTime))
			}
			cands, evidences, needsAI = mr.ResolveMulti(post.Text, post.Images, opts...)
		} else {
			cand, evs, ai := resolver.Resolve(post.Text, post.Images)
			cands = []candidate.EventCandidate{cand}
			evidences = evs
			needsAI = ai
		}
		if len(cands) == 0 {
			cands = []candidate.EventCandidate{{}}
		}
		fp := candidate.ComputeRawFingerprint(post.Source, post.SourceID, post.Text, post.Images)

		status := candidate.StatusSkippedDeterministic
		anyComplete := false
		for _, c := range cands {
			if (c.Date != "" && c.LiveStartRaw != "") || c.IsPatch {
				anyComplete = true
				break
			}
		}
		if anyComplete {
			status = candidate.StatusCompleted
		} else if needsAI {
			status = candidate.StatusNeedsReview
		}

		result := candidate.IntakeResult{
			Source:         post.Source,
			SourceID:       post.SourceID,
			URL:            post.URL,
			Author:         post.Author,
			Text:           post.Text,
			Images:         post.Images,
			RawFingerprint: fp,
			NeedsAI:        needsAI,
			Status:         status,
			Candidate:      cands[0],
			Candidates:     cands,
			Evidence:       evidences,
		}

		collector.AddIntake(result)

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(result)
	})

	type promoteRequest struct {
		TargetSessionID string                 `json:"target_session_id"`
		Overwrite       bool                   `json:"overwrite"`
		SessionName     string                 `json:"session_name"`
		Group           string                 `json:"group"`
		SourceID        string                 `json:"source_id"`
		SourceURL       string                 `json:"source_url"`
		Author          string                 `json:"author"`
		Title           string                 `json:"title"`
		Date            string                 `json:"date"`
		Venue           string                 `json:"venue"`
		LiveStart       string                 `json:"live_start"`
		LiveEnd         string                 `json:"live_end"`
		BenefitStart    string                 `json:"benefit_start"`
		BenefitEnd      string                 `json:"benefit_end"`
		Booth           string                 `json:"booth"`
		TicketURL       string                 `json:"ticket_url"`
		TicketPrices    []schedule.TicketPrice `json:"ticket_prices"`
		ImageURL        string                 `json:"image_url"`
		Images          []string               `json:"images"`
		AdmissionBonus  string                 `json:"admission_bonus"`
		PhotoSong       string                 `json:"photo_song"`
		PhotoSongNumber int                    `json:"photo_song_number"`
		PhotoDevice     string                 `json:"photo_device"`
		PhotoRule       string                 `json:"photo_rule"`
		SpecialNotes    string                 `json:"special_notes"`
	}

	mux.HandleFunc("/api/intake/promote", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		var req promoteRequest
		if !decodeJSONBody(w, r, &req, false) {
			return
		}

		group := normalizeGroupName(req.Group)
		title := strings.TrimSpace(req.Title)
		title = strings.Trim(title, "🎀✨🎂🤍🕰️ \t")
		title = strings.NewReplacer("『", "", "』", "", "｢", "", "｣", "").Replace(title)
		title = strings.TrimSpace(title)
		if title == "" {
			title = fmt.Sprintf("ライブ出演 (%s)", req.Date)
		}
		venue := strings.TrimSpace(req.Venue)
		venueCanonicalID := ""
		if venue == "" {
			venue = "未定"
		} else if vr, rErr := resolve.NewResolver(""); rErr == nil && vr != nil {
			cid, display := vr.ResolveVenueName(venue)
			if cid != "" {
				venueCanonicalID = cid
			}
			if display != "" {
				venue = display
			}
		}

		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()

		var sessionID string
		action := "created"
		err := updateGroupSchedule(ctx, cfg, locker, group, func(currentBytes []byte) ([]byte, error) {
			updatedBytes, sid, addErr := schedule.ApplyAddSession(currentBytes, schedule.AddSessionOptions{
				TargetSessionID:  strings.TrimSpace(req.TargetSessionID),
				Overwrite:        req.Overwrite,
				SessionName:      strings.TrimSpace(req.SessionName),
				Date:             strings.TrimSpace(req.Date),
				Title:            title,
				VenueName:        venue,
				VenueCanonicalID: venueCanonicalID,
				LiveStartTime:    strings.TrimSpace(req.LiveStart),
				LiveEndTime:      strings.TrimSpace(req.LiveEnd),
				BenefitStartTime: strings.TrimSpace(req.BenefitStart),
				BenefitEndTime:   strings.TrimSpace(req.BenefitEnd),
				Booth:            strings.TrimSpace(req.Booth),
				TicketURL:        strings.TrimSpace(req.TicketURL),
				TicketPrices:     req.TicketPrices,
				ImageURL:         strings.TrimSpace(req.ImageURL),
				ImageURLs:        req.Images,
				SourceTweetURL:   strings.TrimSpace(req.SourceURL),
				SpecialNotes:     strings.TrimSpace(req.SpecialNotes),
				AdmissionBonus:   strings.TrimSpace(req.AdmissionBonus),
				PhotoSong:        strings.TrimSpace(req.PhotoSong),
				PhotoSongNumber:  req.PhotoSongNumber,
				PhotoDevice:      strings.TrimSpace(req.PhotoDevice),
				PhotoRule:        strings.TrimSpace(req.PhotoRule),
			})
			if addErr != nil {
				return nil, &addSessionError{err: addErr}
			}
			if cfg.ImageFingerprinter != nil {
				if deduped, _, dedupeErr := schedule.VisualDedupeSessionByIDBytes(ctx, updatedBytes, sid, cfg.ImageFingerprinter); dedupeErr == nil {
					updatedBytes = deduped
				}
			}
			var previous struct {
				Sessions []struct {
					ID string `json:"id"`
				} `json:"sessions"`
			}
			if uErr := json.Unmarshal(currentBytes, &previous); uErr != nil {
				return nil, fmt.Errorf("invalid existing schedule")
			}
			sessionID = sid
			if req.Overwrite {
				action = "overwritten"
			} else {
				action = "created"
				for _, session := range previous.Sessions {
					if session.ID == sid {
						action = "merged"
						break
					}
				}
			}
			return updatedBytes, nil
		})
		if err != nil {
			var addErr *addSessionError
			if errors.As(err, &addErr) {
				errMsg := fmt.Sprintf("failed to add session: %v", addErr.err)
				recordAndNotifyFailure(collector, cfg, "promote_error", group, strings.TrimSpace(req.Date), title, venue, strings.TrimSpace(req.SourceURL), errMsg)
				status := http.StatusUnprocessableEntity
				if errors.Is(addErr.err, schedule.ErrAmbiguousSession) {
					status = http.StatusConflict
				}
				writeJSONError(w, status, errMsg)
				return
			}
			var vErr *validationError
			if errors.As(err, &vErr) {
				recordAndNotifyFailure(collector, cfg, "promote_error", group, strings.TrimSpace(req.Date), title, venue, strings.TrimSpace(req.SourceURL), vErr.Error())
				writeJSONError(w, http.StatusUnprocessableEntity, vErr.Error())
				return
			}
			errMsg := fmt.Sprintf("saving schedule: %v", err)
			recordAndNotifyFailure(collector, cfg, "promote_error", group, strings.TrimSpace(req.Date), title, venue, strings.TrimSpace(req.SourceURL), errMsg)
			writeJSONError(w, http.StatusInternalServerError, errMsg)
			return
		}

		if collector != nil {
			collector.IncrementPromoted()
		}

		if sid := strings.TrimSpace(req.SourceID); sid != "" && (cfg.ScrapeStatePath != "" || (cfg.Store != nil && cfg.StateBucket != "")) {
			stStore := scrapeStateStore(cfg)
			_ = scrape.UpdateState(ctx, stStore, func(stDoc *scrape.StateDoc) (bool, error) {
				return stDoc.UpdatePendingStatus(fmt.Sprintf("%s:%s", group, sid), scrape.StatusPromoted), nil
			})
		}

		domain := fmt.Sprintf("%s.iorin.net", group)
		summaryParts := []string{}
		if strings.TrimSpace(req.LiveStart) != "" {
			t := strings.TrimSpace(req.LiveStart)
			if strings.TrimSpace(req.LiveEnd) != "" {
				t += "-" + strings.TrimSpace(req.LiveEnd)
			}
			summaryParts = append(summaryParts, "出演 "+t)
		}
		if strings.TrimSpace(req.BenefitStart) != "" {
			b := strings.TrimSpace(req.BenefitStart)
			if strings.TrimSpace(req.BenefitEnd) != "" {
				b += "-" + strings.TrimSpace(req.BenefitEnd)
			}
			summaryParts = append(summaryParts, "特典会 "+b)
		}
		if strings.TrimSpace(req.AdmissionBonus) != "" {
			summaryParts = append(summaryParts, "入場特典: "+strings.TrimSpace(req.AdmissionBonus))
		}
		if strings.TrimSpace(req.PhotoSong) != "" {
			summaryParts = append(summaryParts, "撮可: "+strings.TrimSpace(req.PhotoSong))
		} else if strings.TrimSpace(req.PhotoRule) != "" {
			summaryParts = append(summaryParts, strings.TrimSpace(req.PhotoRule))
		}
		act := recordAndNotifyActivity(collector, cfg, ActivityEntry{
			ID:        fmt.Sprintf("act-%d", time.Now().UnixNano()),
			Timestamp: time.Now().In(time.FixedZone("Asia/Tokyo", 9*60*60)).Format(time.RFC3339),
			Action:    "promote",
			Group:     group,
			SessionID: sessionID,
			Date:      strings.TrimSpace(req.Date),
			Title:     title,
			Venue:     venue,
			Summary:   strings.Join(summaryParts, " / "),
			SourceURL: strings.TrimSpace(req.SourceURL),
			Domain:    domain,
		})

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"status":     "success",
			"action":     action,
			"session_id": sessionID,
			"group":      group,
			"domain":     domain,
			"storage":    storageModeLabel(cfg),
			"bucket":     cfg.DataBucket,
			"activity":   act,
			"message":    fmt.Sprintf("Session %s successfully committed to %s (%s)", sessionID, domain, storageModeLabel(cfg)),
		})
	})

	type patchRequest struct {
		Group             string                 `json:"group"`
		SessionID         string                 `json:"session_id"`
		Date              string                 `json:"date"`
		AdmissionBonus    string                 `json:"admission_bonus"`
		TicketURL         string                 `json:"ticket_url"`
		TicketPrices      []schedule.TicketPrice `json:"ticket_prices"`
		PhotoSong         string                 `json:"photo_song"`
		PhotoSongNumber   int                    `json:"photo_song_number"`
		PhotoDevice       string                 `json:"photo_device"`
		PhotoRule         string                 `json:"photo_rule"`
		SpecialNotes      string                 `json:"special_notes"`
		SourceURL         string                 `json:"source_url"`
		UpdateOfficialURL bool                   `json:"update_official_url"`
	}

	mux.HandleFunc("/api/intake/patch", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		var req patchRequest
		if !decodeJSONBody(w, r, &req, false) {
			return
		}

		group := normalizeGroupName(req.Group)
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()

		photoRule := strings.TrimSpace(req.PhotoRule)
		var sessionID, targetDate, targetTitle, targetVenue string
		err := updateGroupSchedule(ctx, cfg, locker, group, func(rawBytes []byte) ([]byte, error) {
			var schedDoc struct {
				CurrentNextID string `json:"current_next_id"`
				Sessions      []struct {
					ID    string `json:"id"`
					Date  string `json:"date"`
					Title string `json:"title"`
					Venue struct {
						Name string `json:"name"`
					} `json:"venue"`
				} `json:"sessions"`
			}
			_ = json.Unmarshal(rawBytes, &schedDoc)

			sid := strings.TrimSpace(req.SessionID)
			if sid == "" {
				if req.Date != "" {
					matches := 0
					for _, s := range schedDoc.Sessions {
						if s.Date == req.Date {
							sid = s.ID
							matches++
						}
					}
					if matches > 1 {
						return nil, &httpStatusError{status: http.StatusConflict, msg: "ambiguous sessions; specify session_id"}
					}
					if matches == 0 {
						return nil, &httpStatusError{status: http.StatusNotFound, msg: "target session not found on date"}
					}
				}
				if sid == "" && schedDoc.CurrentNextID != "" {
					sid = schedDoc.CurrentNextID
				}
				if sid == "" && len(schedDoc.Sessions) > 0 {
					sid = schedDoc.Sessions[0].ID
				}
			}
			if sid == "" {
				return nil, &httpStatusError{status: http.StatusNotFound, msg: "target session not found in schedule"}
			}

			var tDate, tTitle, tVenue string
			for _, s := range schedDoc.Sessions {
				if s.ID == sid {
					tDate = s.Date
					tTitle = s.Title
					tVenue = s.Venue.Name
					break
				}
			}

			var photoAvailable *bool
			if photoRule != "" || strings.TrimSpace(req.PhotoSong) != "" || req.PhotoSongNumber > 0 {
				t := true
				photoAvailable = &t
			}

			updatedBytes, updErr := schedule.ApplyUpdateSession(rawBytes, schedule.UpdateSessionOptions{
				SessionID:         sid,
				PhotoRule:         photoRule,
				PhotoSong:         strings.TrimSpace(req.PhotoSong),
				PhotoSongNumber:   req.PhotoSongNumber,
				PhotoDevice:       strings.TrimSpace(req.PhotoDevice),
				PhotoAvailable:    photoAvailable,
				AdmissionBonus:    strings.TrimSpace(req.AdmissionBonus),
				TicketURL:         strings.TrimSpace(req.TicketURL),
				TicketPrices:      req.TicketPrices,
				SpecialNotes:      strings.TrimSpace(req.SpecialNotes),
				SourceTweetURL:    strings.TrimSpace(req.SourceURL),
				UpdateOfficialURL: req.UpdateOfficialURL,
			})
			if updErr != nil {
				return nil, &patchSessionError{err: updErr, date: tDate, title: tTitle, venue: tVenue}
			}
			if cfg.ImageFingerprinter != nil {
				if deduped, _, dedupeErr := schedule.VisualDedupeSessionByIDBytes(ctx, updatedBytes, sid, cfg.ImageFingerprinter); dedupeErr == nil {
					updatedBytes = deduped
				}
			}
			sessionID, targetDate, targetTitle, targetVenue = sid, tDate, tTitle, tVenue
			return updatedBytes, nil
		})
		if err != nil {
			var statusErr *httpStatusError
			if errors.As(err, &statusErr) {
				if statusErr.status == http.StatusNotFound && statusErr.msg == "target session not found in schedule" {
					recordAndNotifyFailure(collector, cfg, "patch_error", group, strings.TrimSpace(req.Date), "", "", strings.TrimSpace(req.SourceURL), statusErr.msg)
				}
				writeJSONError(w, statusErr.status, statusErr.msg)
				return
			}
			var patchErr *patchSessionError
			if errors.As(err, &patchErr) {
				errMsg := fmt.Sprintf("failed to update session: %v", patchErr.err)
				recordAndNotifyFailure(collector, cfg, "patch_error", group, patchErr.date, patchErr.title, patchErr.venue, strings.TrimSpace(req.SourceURL), errMsg)
				writeJSONError(w, http.StatusUnprocessableEntity, errMsg)
				return
			}
			var vErr *validationError
			if errors.As(err, &vErr) {
				recordAndNotifyFailure(collector, cfg, "patch_error", group, targetDate, targetTitle, targetVenue, strings.TrimSpace(req.SourceURL), vErr.Error())
				writeJSONError(w, http.StatusUnprocessableEntity, vErr.Error())
				return
			}
			errMsg := fmt.Sprintf("saving updated schedule: %v", err)
			recordAndNotifyFailure(collector, cfg, "patch_error", group, targetDate, targetTitle, targetVenue, strings.TrimSpace(req.SourceURL), errMsg)
			writeJSONError(w, http.StatusInternalServerError, errMsg)
			return
		}

		domain := fmt.Sprintf("%s.iorin.net", group)
		patchSummary := []string{}
		if strings.TrimSpace(req.AdmissionBonus) != "" {
			patchSummary = append(patchSummary, "入場特典: "+strings.TrimSpace(req.AdmissionBonus))
		}
		if photoRule != "" {
			patchSummary = append(patchSummary, photoRule)
		}
		if strings.TrimSpace(req.SpecialNotes) != "" {
			patchSummary = append(patchSummary, "メモ: "+strings.TrimSpace(req.SpecialNotes))
		}
		act := recordAndNotifyActivity(collector, cfg, ActivityEntry{
			ID:        fmt.Sprintf("act-%d", time.Now().UnixNano()),
			Timestamp: time.Now().In(time.FixedZone("Asia/Tokyo", 9*60*60)).Format(time.RFC3339),
			Action:    "patch",
			Group:     group,
			SessionID: sessionID,
			Date:      targetDate,
			Title:     targetTitle,
			Venue:     targetVenue,
			Summary:   strings.Join(patchSummary, " / "),
			SourceURL: strings.TrimSpace(req.SourceURL),
			Domain:    domain,
		})

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"status":     "success",
			"session_id": sessionID,
			"group":      group,
			"domain":     domain,
			"storage":    storageModeLabel(cfg),
			"bucket":     cfg.DataBucket,
			"activity":   act,
			"message":    fmt.Sprintf("Perks & photo regulations updated on session %s (%s)", sessionID, domain),
		})
	})

	type aiParseRequest struct {
		SourceID string   `json:"source_id"`
		Text     string   `json:"text"`
		Images   []string `json:"images"`
	}

	mux.HandleFunc("/api/intake/ai-parse", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		var req aiParseRequest
		if !decodeJSONBody(w, r, &req, false) {
			return
		}

		parserURL := os.Getenv("AI_PARSER_URL")
		if parserURL == "" {
			mockResp := parser.ParseResponse{
				RequestID: fmt.Sprintf("mock-%d", time.Now().UnixNano()),
				Status:    candidate.StatusCompleted,
				ModelID:   "mock-parser",
				Candidate: candidate.EventCandidate{
					LiveStartRaw:    "18:30",
					LiveEndRaw:      "19:00",
					BenefitStartRaw: "19:15",
					BenefitEndRaw:   "20:15",
				},
				Evidence: []candidate.Evidence{
					{
						Field:      "live_start_raw",
						Source:     "image",
						Quote:      "18:30-19:00 リボンクロック",
						Confidence: 0.95,
					},
				},
			}
			collector.UpdateIntakeAIResult(req.SourceID, mockResp.Candidate, mockResp.Evidence, mockResp.ModelID)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(mockResp)
			return
		}

		var media []parser.MediaItem
		for _, img := range req.Images {
			media = append(media, parser.MediaItem{
				InputURL: img,
			})
		}

		parseReq := parser.ParseRequest{
			RequestID: fmt.Sprintf("k8s-%d", time.Now().UnixNano()),
			Source:    "x",
			SourceID:  req.SourceID,
			Text:      req.Text,
			Media:     media,
		}

		reqBody, _ := json.Marshal(parseReq)
		httpReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, strings.TrimRight(parserURL, "/")+"/parse", bytes.NewReader(reqBody))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		httpReq.Header.Set("Content-Type", "application/json")
		if token := os.Getenv("AI_PARSER_TOKEN"); token != "" {
			httpReq.Header.Set("Authorization", "Bearer "+token)
		}

		client := &http.Client{Timeout: 35 * time.Second}
		resp, err := client.Do(httpReq)
		if err != nil {
			http.Error(w, fmt.Sprintf("calling cloud run parser: %v", err), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()

		respBytes, err := io.ReadAll(resp.Body)
		if err == nil && resp.StatusCode == http.StatusOK {
			var parseResp parser.ParseResponse
			if err := json.Unmarshal(respBytes, &parseResp); err == nil && parseResp.Status == candidate.StatusCompleted {
				collector.UpdateIntakeAIResult(req.SourceID, parseResp.Candidate, parseResp.Evidence, parseResp.ModelID)
			}
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(respBytes)
	})
}
