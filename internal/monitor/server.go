package monitor

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/AobaIwaki123/taite-board/internal/candidate"
	"github.com/AobaIwaki123/taite-board/internal/gcs"
	"github.com/AobaIwaki123/taite-board/internal/groups"
	"github.com/AobaIwaki123/taite-board/internal/parser"
	"github.com/AobaIwaki123/taite-board/internal/raw"
	"github.com/AobaIwaki123/taite-board/internal/reconcile"
	"github.com/AobaIwaki123/taite-board/internal/resolve"
	"github.com/AobaIwaki123/taite-board/internal/schedule"
	"github.com/AobaIwaki123/taite-board/internal/scrape"
	"github.com/AobaIwaki123/taite-board/internal/validate"
)

//go:embed dashboard.html
var DashboardHTML []byte

// HandlerConfig configures optional cloud storage, notifications, and Cloud Run Jobs for the monitor server.
type HandlerConfig struct {
	Store               gcs.ObjectStore
	DataBucket          string
	StateBucket         string
	WebhookURL          string
	NotifyHTTPClient    *http.Client
	NotifySync          bool
	CloudRunJob         string
	CloudRunAPIBase     string
	ScrapeStatePath     string
	DocsDir             string
	TriggerReconcileJob func(ctx context.Context, group string, dryRun bool) (string, error)
	ImageFingerprinter  schedule.ImageFingerprinter
}

type validationError struct {
	Errors []string
}

func (e *validationError) Error() string {
	return "schedule validation failed: " + strings.Join(e.Errors, "; ")
}

// PostFetcher defines the interface for retrieving raw post data.
type PostFetcher interface {
	FetchPost(ctx context.Context, postURL string) (*raw.Post, error)
}

// IntakeResolver defines the interface for resolving post text to candidates.
type IntakeResolver interface {
	Resolve(text string, images []string) (candidate.EventCandidate, []candidate.Evidence, bool)
}

// MultiIntakeResolver is optionally implemented by resolvers capable of splitting multi-event posts.
type MultiIntakeResolver interface {
	ResolveMulti(text string, images []string, opts ...resolve.ResolveOption) ([]candidate.EventCandidate, []candidate.Evidence, bool)
}

// Handler creates an http.Handler that serves the dashboard, API, metrics, and intake endpoint.
func NewHandler(collector *Collector) http.Handler {
	dataBucket := strings.TrimSpace(os.Getenv("GCS_DATA_BUCKET"))
	stateBucket := strings.TrimSpace(os.Getenv("GCS_STATE_BUCKET"))
	webhookURL := strings.TrimSpace(os.Getenv("DISCORD_WEBHOOK_URL"))
	var store gcs.ObjectStore
	if dataBucket != "" || stateBucket != "" {
		if client, err := gcs.NewClientFromEnv(); err == nil && client != nil {
			store = client
			if collector != nil {
				collector.SetCloudStorage(store, dataBucket, stateBucket)
			}
		}
	}
	if collector != nil {
		collector.SetDiscordNotifyEnabled(webhookURL != "")
	}
	return NewHandlerWithConfig(collector, nil, nil, HandlerConfig{
		Store:              store,
		DataBucket:         dataBucket,
		StateBucket:        stateBucket,
		WebhookURL:         webhookURL,
		CloudRunJob:        strings.TrimSpace(os.Getenv("CLOUD_RUN_RECONCILE_JOB")),
		CloudRunAPIBase:    strings.TrimSpace(os.Getenv("CLOUD_RUN_API_BASE")),
		ImageFingerprinter: schedule.NewHTTPImageFingerprinter(8 * time.Second),
	})
}

// NewHandlerWithDependencies provides dependency injection for testing in local filesystem mode.
func NewHandlerWithDependencies(collector *Collector, fetcher PostFetcher, resolver IntakeResolver) http.Handler {
	return NewHandlerWithConfig(collector, fetcher, resolver, HandlerConfig{})
}

// NewHandlerWithConfig provides full dependency and storage injection for testing and production.
func NewHandlerWithConfig(collector *Collector, fetcher PostFetcher, resolver IntakeResolver, cfg HandlerConfig) http.Handler {
	if fetcher == nil {
		fetcher = newDefaultSourceFetcher()
	}
	if resolver == nil {
		resolver, _ = resolve.NewResolver("")
	}
	if collector != nil {
		collector.SetDiscordNotifyEnabled(strings.TrimSpace(cfg.WebhookURL) != "")
	}
	locker := newGroupLocker()
	heavySem := make(chan struct{}, 1)
	mux := http.NewServeMux()

	// 1. JSON Stats API for Dashboard
	mux.HandleFunc("/api/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		w.WriteHeader(http.StatusOK)
		snap := collector.Snapshot()
		_ = json.NewEncoder(w).Encode(snap)
	})

	// 3. Prometheus /metrics Endpoint
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		metrics := collector.PrometheusMetrics()
		fmt.Fprint(w, metrics)
	})

	// 4. Health check
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusOK)
		fmt.Fprintln(w, "ok")
	})

	docsDir := strings.TrimSpace(cfg.DocsDir)
	if docsDir == "" {
		docsDir = "docs"
	}
	registerDocEndpoint(mux, "/api/system-graph", docsDir, "system-graph.json", "application/json; charset=utf-8")
	registerDocEndpoint(mux, "/api/graph-overview.svg", docsDir, "graph-overview.svg", "image/svg+xml; charset=utf-8")
	registerDocEndpoint(mux, "/api/graph-dataflow.svg", docsDir, "graph-dataflow.svg", "image/svg+xml; charset=utf-8")
	registerDocEndpoint(mux, "/api/architecture-manifest", docsDir, "architecture.manifest.json", "application/json; charset=utf-8")

	// 5. Intake API (Fetch & Resolve X Post)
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

	// 5.5 Sessions list API (for selecting patch target session on mobile)
	mux.HandleFunc("/api/sessions", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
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
				AdmissionBonus string `json:"admission_bonus"`
				Photo          *struct {
					Rule string `json:"rule"`
				} `json:"photo"`
			} `json:"sessions"`
		}
		if err := json.Unmarshal(rawBytes, &doc); err != nil {
			writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("parsing schedule json: %v", err))
			return
		}

		type sessionSummary struct {
			ID             string `json:"id"`
			Date           string `json:"date"`
			Title          string `json:"title"`
			Venue          string `json:"venue"`
			LiveStart      string `json:"live_start"`
			LiveEnd        string `json:"live_end"`
			BenefitStart   string `json:"benefit_start"`
			BenefitEnd     string `json:"benefit_end"`
			AdmissionBonus string `json:"admission_bonus,omitempty"`
			PhotoRule      string `json:"photo_rule,omitempty"`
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
			}
			if s.Benefit != nil {
				item.BenefitStart = s.Benefit.StartTime
				item.BenefitEnd = s.Benefit.EndTime
			}
			if s.Photo != nil {
				item.PhotoRule = s.Photo.Rule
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
	})

	// 6. Intake Promote API (Commit candidate to GCS or local schedule.json)
	type promoteRequest struct {
		TargetSessionID string `json:"target_session_id"`
		Overwrite       bool   `json:"overwrite"`
		SessionName     string `json:"session_name"`
		Group           string `json:"group"`
		SourceID        string `json:"source_id"`
		SourceURL       string `json:"source_url"`
		Author          string `json:"author"`
		Title           string `json:"title"`
		Date            string `json:"date"`
		Venue           string `json:"venue"`
		LiveStart       string `json:"live_start"`
		LiveEnd         string `json:"live_end"`
		BenefitStart    string `json:"benefit_start"`
		BenefitEnd      string `json:"benefit_end"`
		Booth           string                  `json:"booth"`
		TicketURL       string                  `json:"ticket_url"`
		TicketPrices    []schedule.TicketPrice  `json:"ticket_prices"`
		ImageURL        string                  `json:"image_url"`
		Images          []string `json:"images"`
		AdmissionBonus  string   `json:"admission_bonus"`
		SpecialNotes    string `json:"special_notes"`
		PhotoSong       string `json:"photo_song"`
		PhotoSongNumber int    `json:"photo_song_number"`
		PhotoDevice     string `json:"photo_device"`
		PhotoRule       string `json:"photo_rule"`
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

	// 7. Intake Patch API (Update perks, photo rules, and special notes on an existing session)
	type patchRequest struct {
		Group             string `json:"group"`
		SessionID         string `json:"session_id"`
		Date              string `json:"date"`
		AdmissionBonus    string                 `json:"admission_bonus"`
		TicketURL         string                 `json:"ticket_url"`
		TicketPrices      []schedule.TicketPrice `json:"ticket_prices"`
		PhotoSong         string                 `json:"photo_song"`
		PhotoSongNumber   int    `json:"photo_song_number"`
		PhotoDevice       string `json:"photo_device"`
		PhotoRule         string `json:"photo_rule"`
		SpecialNotes      string `json:"special_notes"`
		SourceURL         string `json:"source_url"`
		UpdateOfficialURL bool   `json:"update_official_url"`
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

	// 6. AI Parser Proxy (forwards to Cloud Run)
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
			// Dry-run / mock mode when Cloud Run URL is not configured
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

		// Forward to Cloud Run AI Parser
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

	// 7. Test Discord Notification Endpoint & Process Start Notification Endpoint
	mux.HandleFunc("/api/notify/start", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Action    string `json:"action"`
			Group     string `json:"group"`
			Title     string `json:"title"`
			Summary   string `json:"summary"`
			SourceURL string `json:"source_url"`
		}
		if !decodeJSONBody(w, r, &req, false) {
			return
		}
		action := strings.TrimSpace(req.Action)
		if action != "intake_start" && action != "promote_start" {
			action = "intake_start"
		}
		group := normalizeGroupName(req.Group)
		act := recordAndNotifyActivity(collector, cfg, ActivityEntry{
			ID:        fmt.Sprintf("act-%d", time.Now().UnixNano()),
			Timestamp: time.Now().In(time.FixedZone("Asia/Tokyo", 9*60*60)).Format(time.RFC3339),
			Action:    action,
			Group:     group,
			Title:     strings.TrimSpace(req.Title),
			Summary:   strings.TrimSpace(req.Summary),
			SourceURL: strings.TrimSpace(req.SourceURL),
			Domain:    fmt.Sprintf("%s.iorin.net", group),
		})
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":   "ok",
			"activity": act,
		})
	})

	mux.HandleFunc("/api/notify/test", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		webhookURL := strings.TrimSpace(cfg.WebhookURL)
		if webhookURL == "" {
			writeJSONError(w, http.StatusBadRequest, "DISCORD_WEBHOOK_URL が設定されていません")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		msg := "**[Ribbon Clock Admin] テスト通知**\n管理画面からの通知連携テストです。ライブ追加・更新時にこのチャンネルへ通知されます。"
		if err := SendDiscordWebhook(ctx, cfg.NotifyHTTPClient, webhookURL, msg); err != nil {
			writeJSONError(w, http.StatusBadGateway, fmt.Sprintf("Discord 通知エラー: %v", err))
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"status":  "sent",
			"message": "Discord へテスト通知を送信しました。",
		})
	})

	// 8. On-demand Entity Resolution / Reconcile Cloud Run Job trigger
	mux.HandleFunc("/api/reconcile", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Group  string `json:"group"`
			DryRun bool   `json:"dry_run"`
		}
		if !decodeJSONBody(w, r, &req, true) {
			return
		}
		group := strings.TrimSpace(strings.ToLower(req.Group))
		if group == "" {
			group = "all"
		} else if group != "all" {
			group = normalizeGroupName(group)
		}

		modeLabel := "本番反映"
		if req.DryRun {
			modeLabel = "Dry Run"
		}

		recordAndNotifyActivity(collector, cfg, ActivityEntry{
			ID:        fmt.Sprintf("act-%d", time.Now().UnixNano()),
			Timestamp: time.Now().In(time.FixedZone("Asia/Tokyo", 9*60*60)).Format(time.RFC3339),
			Action:    "reconcile_start",
			Group:     group,
			Title:     "名寄せ・重複整理ジョブ",
			Summary:   fmt.Sprintf("ジョブ起動 (%s)", modeLabel),
			Domain:    fmt.Sprintf("%s.iorin.net", normalizeGroupName(group)),
		})

		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()

		// Path A: Cloud Run Job trigger (custom hook or real GCP Cloud Run Jobs v2 API)
		if cfg.TriggerReconcileJob != nil || strings.TrimSpace(cfg.CloudRunJob) != "" {
			var execName string
			var err error
			if cfg.TriggerReconcileJob != nil {
				execName, err = cfg.TriggerReconcileJob(ctx, group, req.DryRun)
			} else {
				execName, err = defaultTriggerCloudRunJob(ctx, cfg, group, req.DryRun)
			}
			if err != nil {
				errMsg := err.Error()
				recordAndNotifyFailure(collector, cfg, "reconcile_error", group, "", "名寄せ・重複整理ジョブ", "", "", errMsg)
				writeJSONError(w, http.StatusBadGateway, errMsg)
				return
			}

			act := recordAndNotifyActivity(collector, cfg, ActivityEntry{
				ID:        fmt.Sprintf("act-%d", time.Now().UnixNano()),
				Timestamp: time.Now().In(time.FixedZone("Asia/Tokyo", 9*60*60)).Format(time.RFC3339),
				Action:    "reconcile",
				Group:     group,
				Title:     "名寄せ・重複整理ジョブ",
				Summary:   fmt.Sprintf("Cloud Run Job 実行開始: %s (%s)", execName, modeLabel),
				Domain:    fmt.Sprintf("%s.iorin.net", normalizeGroupName(group)),
			})
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":    "triggered",
				"mode":      "cloud_run_job",
				"group":     group,
				"dry_run":   req.DryRun,
				"execution": execName,
				"activity":  act,
				"message":   fmt.Sprintf("Cloud Run Job を起動しました (%s)", execName),
			})
			return
		}

		// Path B: In-process GCS fallback when CLOUD_RUN_RECONCILE_JOB is unset
		if cfg.Store != nil && cfg.DataBucket != "" {
			select {
			case heavySem <- struct{}{}:
				defer func() { <-heavySem }()
			case <-ctx.Done():
				writeJSONError(w, http.StatusServiceUnavailable, "別の重処理が実行中です。少し待ってから再実行してください")
				return
			}
			summary, err := reconcile.Run(ctx, reconcile.RunOptions{
				Store:         cfg.Store,
				Bucket:        cfg.DataBucket,
				Group:         group,
				DryRun:        req.DryRun,
				TriggerSource: "monitor-inline",
			})
			if err != nil {
				errMsg := err.Error()
				recordAndNotifyFailure(collector, cfg, "reconcile_error", group, "", "名寄せ・重複整理ジョブ", "", "", errMsg)
				writeJSONError(w, http.StatusInternalServerError, errMsg)
				return
			}
			act := recordAndNotifyActivity(collector, cfg, ActivityEntry{
				ID:        fmt.Sprintf("act-%d", time.Now().UnixNano()),
				Timestamp: time.Now().In(time.FixedZone("Asia/Tokyo", 9*60*60)).Format(time.RFC3339),
				Action:    "reconcile",
				Group:     group,
				Title:     "名寄せ・重複整理 (インライン実行)",
				Summary:   fmt.Sprintf("changed=%t / %d グループ (%s)", summary.AnyChanged, len(summary.Results), modeLabel),
				Domain:    fmt.Sprintf("%s.iorin.net", normalizeGroupName(group)),
			})
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":   "completed",
				"mode":     "inline",
				"summary":  summary,
				"activity": act,
				"message":  "名寄せ・重複整理を実行しました。",
			})
			return
		}

		errMsg := "CLOUD_RUN_RECONCILE_JOB または GCS ストアが設定されていません"
		recordAndNotifyFailure(collector, cfg, "reconcile_error", group, "", "名寄せ・重複整理ジョブ", "", "", errMsg)
		writeJSONError(w, http.StatusServiceUnavailable, errMsg)
	})

	// 9. Scrape pipeline pending queue (GET list, DELETE dismiss)
	mux.HandleFunc("/api/scrape/pending", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		stStore := scrapeStateStore(cfg)

		switch r.Method {
		case http.MethodGet:
			doc, err := stStore.Load(ctx)
			if err != nil {
				writeJSONError(w, http.StatusInternalServerError, err.Error())
				return
			}
			groupFilter := strings.TrimSpace(r.URL.Query().Get("group"))
			if groupFilter != "" {
				groupFilter = normalizeGroupName(groupFilter)
			}
			items := make([]scrape.PendingItem, 0)
			for _, item := range doc.PendingQueue {
				if item.Status != scrape.StatusPending && item.Status != scrape.StatusAmbiguous {
					continue
				}
				if groupFilter != "" && item.Group != groupFilter {
					continue
				}
				items = append(items, item)
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": items,
			})
		case http.MethodDelete:
			id := strings.TrimSpace(r.URL.Query().Get("id"))
			if id == "" {
				writeJSONError(w, http.StatusBadRequest, "id query parameter is required")
				return
			}
			err := scrape.UpdateState(ctx, stStore, func(doc *scrape.StateDoc) (bool, error) {
				if !doc.UpdatePendingStatus(id, scrape.StatusDismissed) {
					return false, &httpStatusError{status: http.StatusNotFound, msg: "pending item not found"}
				}
				return true, nil
			})
			if err != nil {
				var statusErr *httpStatusError
				if errors.As(err, &statusErr) {
					writeJSONError(w, statusErr.status, statusErr.msg)
					return
				}
				writeJSONError(w, http.StatusInternalServerError, err.Error())
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"status": "dismissed",
				"id":     id,
			})
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})

	// 10. Scrape pipeline execution (mock URLs, fixture file, or official X API v2)
	mux.HandleFunc("/api/scrape/run", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Group            string   `json:"group"`
			URLs             []string `json:"urls"`
			FixturePath      string   `json:"fixture_path"`
			UseXAPI          bool     `json:"use_x_api"`
			UserID           string   `json:"user_id"`
			SinceID          string   `json:"since_id"`
			IgnoreCheckpoint bool     `json:"ignore_checkpoint"`
			MaxAgeHours      int      `json:"max_age_hours"`
			RequireMedia     *bool    `json:"require_media"`
			AutoUpsert       bool     `json:"auto_upsert"`
			DryRun           bool     `json:"dry_run"`
		}
		if !decodeJSONBody(w, r, &req, false) {
			return
		}

		if strings.TrimSpace(req.FixturePath) != "" {
			writeJSONError(w, http.StatusForbidden, "fixture_path is only supported via CLI")
			return
		}

		group := normalizeGroupName(req.Group)
		var src scrape.TimelineSource
		switch {
		case req.UseXAPI:
			token := strings.TrimSpace(os.Getenv("X_BEARER_TOKEN"))
			src = scrape.NewXAPISource(token, 15*time.Second)
		case len(req.URLs) > 0:
			src = &scrape.URLListSource{URLs: req.URLs, Fetcher: fetcher, Timeout: 12 * time.Second, Workers: 4}
		default:
			writeJSONError(w, http.StatusBadRequest, "urls or use_x_api=true is required")
			return
		}

		var aiClient scrape.AIParserClient
		if parserURL := strings.TrimSpace(os.Getenv("AI_PARSER_URL")); parserURL != "" {
			aiClient = &scrape.HTTPAIParserClient{
				BaseURL: parserURL,
				Token:   strings.TrimSpace(os.Getenv("AI_PARSER_TOKEN")),
			}
		}

		runner, err := scrape.NewRunner("")
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
		defer cancel()

		maxAge := req.MaxAgeHours
		if maxAge == 0 {
			maxAge = -1
		}

		report, err := runner.Run(ctx, scrape.RunOptions{
			Group:            group,
			UserID:           strings.TrimSpace(req.UserID),
			SinceID:          strings.TrimSpace(req.SinceID),
			IgnoreCheckpoint: req.IgnoreCheckpoint,
			RequireMedia:     req.RequireMedia,
			MaxAgeHours:      maxAge,
			AutoUpsert:       req.AutoUpsert,
			DryRun:             req.DryRun,
			RegistryStore:      cfg.Store,
			RegistryBucket:     cfg.DataBucket,
			Source:             src,
			State:            scrapeStateStore(cfg),
			Schedule:           &monitorScheduleAccessor{cfg: cfg, locker: locker},
			AIParser:           aiClient,
			ImageFingerprinter: cfg.ImageFingerprinter,
		})
		if err != nil {
			writeJSONError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(report)
	})

	return mux
}

type monitorScheduleAccessor struct {
	cfg    HandlerConfig
	locker *groupLocker
}

func (a *monitorScheduleAccessor) ReadSchedule(ctx context.Context, group string) ([]byte, error) {
	data, _, err := readGroupSchedule(ctx, a.cfg, group)
	return data, err
}

func (a *monitorScheduleAccessor) WriteSchedule(ctx context.Context, group string, data []byte) error {
	if a.locker != nil {
		unlock := a.locker.Lock(group)
		defer unlock()
	}
	return writeGroupSchedule(ctx, a.cfg, group, data)
}

func scrapeStateStore(cfg HandlerConfig) scrape.StateStore {
	if cfg.Store != nil && cfg.StateBucket != "" {
		return &scrape.GCSStateStore{
			Store:  cfg.Store,
			Bucket: cfg.StateBucket,
			Object: scrape.DefaultGCSStateObject,
		}
	}
	path := strings.TrimSpace(cfg.ScrapeStatePath)
	if path == "" {
		if _, err := os.Stat("/var/log/ribonclock"); err == nil {
			path = "/var/log/ribonclock/scrape_state.json"
		} else {
			path = "data/scrape_state.json"
		}
	}
	return &scrape.FileStateStore{Path: path}
}

func defaultTriggerCloudRunJob(ctx context.Context, cfg HandlerConfig, group string, dryRun bool) (string, error) {
	jobName := strings.TrimSpace(cfg.CloudRunJob)
	client, ok := cfg.Store.(*gcs.Client)
	if !ok || client == nil {
		var err error
		client, err = gcs.NewClientFromEnvOrMetadata(ctx)
		if err != nil {
			return "", fmt.Errorf("initializing GCP credentials: %w", err)
		}
	}
	token, err := client.TokenForScope(ctx, "https://www.googleapis.com/auth/cloud-platform")
	if err != nil {
		return "", fmt.Errorf("acquiring GCP token for Cloud Run Job: %w", err)
	}

	apiBase := strings.TrimRight(strings.TrimSpace(cfg.CloudRunAPIBase), "/")
	if apiBase == "" {
		apiBase = "https://run.googleapis.com"
	}
	endpoint := fmt.Sprintf("%s/v2/%s:run", apiBase, strings.TrimPrefix(jobName, "/"))

	payload := map[string]any{
		"overrides": map[string]any{
			"containerOverrides": []map[string]any{
				{
					"env": []map[string]string{
						{"name": "TARGET_GROUP", "value": group},
						{"name": "DRY_RUN", "value": fmt.Sprintf("%t", dryRun)},
						{"name": "TRIGGER_SOURCE", "value": "admin-ui"},
					},
				},
			},
		},
	}
	bodyBytes, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", fmt.Errorf("building Cloud Run Job request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	httpClient := cfg.NotifyHTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("invoking Cloud Run Job: %w", err)
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("Cloud Run Job API returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}

	var op struct {
		Name     string `json:"name"`
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
	}
	_ = json.Unmarshal(respBytes, &op)
	if op.Metadata.Name != "" {
		return op.Metadata.Name, nil
	}
	if op.Name != "" {
		return op.Name, nil
	}
	return jobName, nil
}

func recordAndNotifyFailure(collector *Collector, cfg HandlerConfig, action, group, date, title, venue, sourceURL, errMsg string) ActivityEntry {
	return recordAndNotifyActivity(collector, cfg, ActivityEntry{
		ID:        fmt.Sprintf("act-%d", time.Now().UnixNano()),
		Timestamp: time.Now().In(time.FixedZone("Asia/Tokyo", 9*60*60)).Format(time.RFC3339),
		Action:    action,
		Group:     normalizeGroupName(group),
		Date:      date,
		Title:     title,
		Venue:     venue,
		Error:     errMsg,
		SourceURL: sourceURL,
		Domain:    fmt.Sprintf("%s.iorin.net", normalizeGroupName(group)),
	})
}

func recordAndNotifyActivity(collector *Collector, cfg HandlerConfig, entry ActivityEntry) ActivityEntry {
	if strings.TrimSpace(entry.GroupName) == "" {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if reg, err := groups.Load(ctx, cfg.Store, cfg.DataBucket, groups.DefaultRegistryPath, groups.DefaultRegistryPath); err == nil {
			entry.GroupName = groups.DisplayName(reg, entry.Group)
		}
		cancel()
	}
	webhookURL := strings.TrimSpace(cfg.WebhookURL)
	if webhookURL == "" {
		entry.NotificationStatus = "skipped_unconfigured"
		if collector != nil {
			collector.RecordActivity(entry)
		}
		return entry
	}

	dispatch := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		msg := FormatDiscordNotification(entry)
		err := SendDiscordWebhook(ctx, cfg.NotifyHTTPClient, webhookURL, msg)
		if err != nil {
			entry.NotificationStatus = "failed"
			entry.NotificationDetail = err.Error()
		} else {
			entry.NotificationStatus = "sent"
			entry.NotificationDetail = ""
		}
		if collector != nil && !cfg.NotifySync {
			collector.UpdateActivityNotificationStatus(entry.ID, entry.NotificationStatus, entry.NotificationDetail)
		}
	}

	if cfg.NotifySync {
		dispatch()
		if collector != nil {
			collector.RecordActivity(entry)
		}
		return entry
	}

	entry.NotificationStatus = "pending"
	if collector != nil {
		collector.RecordActivity(entry)
	}
	go dispatch()
	return entry
}

func parseReferenceTime(raw string) (time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, fmt.Errorf("empty timestamp")
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, time.RubyDate, "Mon Jan 02 15:04:05 -0700 2006"} {
		if t, err := time.Parse(layout, trimmed); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unsupported timestamp format: %s", trimmed)
}

func normalizeGroupName(raw string) string {
	group := strings.TrimSpace(strings.ToLower(raw))
	if group == "" || group == "all" || group == "rincent" {
		return "ribonclock"
	}
	return group
}

func scheduleTargetsForGroup(group string) (gcsPrimary string, localPrimary string, localSyncTargets []string) {
	if group == "ribonclock" {
		return "data/groups/ribonclock/schedule.json",
			"data/generated/schedule.json",
			[]string{
				"apps/web/public/schedule.json",
				"apps/web/public/mock_schedule.json",
				"data/groups/ribonclock/schedule.json",
				"apps/web/public/data/groups/ribonclock/schedule.json",
			}
	}
	path := fmt.Sprintf("data/groups/%s/schedule.json", group)
	return path,
		path,
		[]string{
			fmt.Sprintf("apps/web/public/data/groups/%s/schedule.json", group),
			fmt.Sprintf("apps/web/dist/data/groups/%s/schedule.json", group),
		}
}

type groupLocker struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

func newGroupLocker() *groupLocker {
	return &groupLocker{locks: make(map[string]*sync.Mutex)}
}

func (l *groupLocker) Lock(group string) func() {
	l.mu.Lock()
	gm, ok := l.locks[group]
	if !ok {
		gm = &sync.Mutex{}
		l.locks[group] = gm
	}
	l.mu.Unlock()
	gm.Lock()
	return gm.Unlock
}

type addSessionError struct{ err error }

func (e *addSessionError) Error() string { return e.err.Error() }
func (e *addSessionError) Unwrap() error { return e.err }

type patchSessionError struct {
	err   error
	date  string
	title string
	venue string
}

func (e *patchSessionError) Error() string { return e.err.Error() }
func (e *patchSessionError) Unwrap() error { return e.err }

type httpStatusError struct {
	status int
	msg    string
}

func (e *httpStatusError) Error() string { return e.msg }

func storageModeLabel(cfg HandlerConfig) string {
	if cfg.Store != nil && cfg.DataBucket != "" {
		return "gcs"
	}
	return "local"
}

func readGroupSchedule(ctx context.Context, cfg HandlerConfig, group string) ([]byte, string, error) {
	gcsPrimary, localPrimary, _ := scheduleTargetsForGroup(group)
	if cfg.Store != nil && cfg.DataBucket != "" {
		data, err := cfg.Store.GetObject(ctx, cfg.DataBucket, gcsPrimary)
		if err == nil {
			return data, gcsPrimary, nil
		}
		if !errors.Is(err, gcs.ErrObjectNotFound) {
			return nil, gcsPrimary, err
		}
	}
	data, err := os.ReadFile(localPrimary)
	if err != nil {
		return nil, localPrimary, err
	}
	return data, localPrimary, nil
}

func updateGroupSchedule(ctx context.Context, cfg HandlerConfig, locker *groupLocker, group string, transform func([]byte) ([]byte, error)) error {
	if locker != nil {
		unlock := locker.Lock(group)
		defer unlock()
	}
	gcsPrimary, localPrimary, localSyncTargets := scheduleTargetsForGroup(group)
	if cfg.Store != nil && cfg.DataBucket != "" {
		return gcs.UpdateObjectWithGeneration(ctx, cfg.Store, cfg.DataBucket, gcsPrimary, "application/json; charset=utf-8", "no-cache, max-age=0", 5, func(before []byte) ([]byte, error) {
			current := before
			if current == nil {
				localSeed, err := os.ReadFile(localPrimary)
				if err != nil {
					return nil, err
				}
				current = localSeed
			}
			updated, err := transform(current)
			if err != nil {
				return nil, err
			}
			report, valErr := validate.ValidateBytes(updated)
			if valErr != nil {
				return nil, fmt.Errorf("validating schedule json: %w", valErr)
			}
			if !report.IsValid {
				return nil, &validationError{Errors: report.Errors}
			}
			return updated, nil
		})
	}

	current, err := os.ReadFile(localPrimary)
	if err != nil {
		return err
	}
	updated, err := transform(current)
	if err != nil {
		return err
	}
	report, valErr := validate.ValidateBytes(updated)
	if valErr != nil {
		return fmt.Errorf("validating schedule json: %w", valErr)
	}
	if !report.IsValid {
		return &validationError{Errors: report.Errors}
	}
	if err := os.WriteFile(localPrimary, updated, 0644); err != nil {
		return fmt.Errorf("writing local schedule %s: %w", localPrimary, err)
	}
	if len(localSyncTargets) > 0 {
		if _, err := schedule.Sync(localPrimary, localSyncTargets...); err != nil {
			return fmt.Errorf("syncing local targets: %w", err)
		}
	}
	return nil
}

func writeGroupSchedule(ctx context.Context, cfg HandlerConfig, group string, data []byte) error {
	report, err := validate.ValidateBytes(data)
	if err != nil {
		return fmt.Errorf("validating schedule json: %w", err)
	}
	if !report.IsValid {
		return &validationError{Errors: report.Errors}
	}

	gcsPrimary, localPrimary, localSyncTargets := scheduleTargetsForGroup(group)
	if cfg.Store != nil && cfg.DataBucket != "" {
		return gcs.UpdateObjectWithGeneration(ctx, cfg.Store, cfg.DataBucket, gcsPrimary, "application/json; charset=utf-8", "no-cache, max-age=0", 5, func(_ []byte) ([]byte, error) {
			return data, nil
		})
	}

	if err := os.WriteFile(localPrimary, data, 0644); err != nil {
		return fmt.Errorf("writing local schedule %s: %w", localPrimary, err)
	}
	if len(localSyncTargets) > 0 {
		if _, err := schedule.Sync(localPrimary, localSyncTargets...); err != nil {
			return fmt.Errorf("syncing local targets: %w", err)
		}
	}
	return nil
}

const maxMonitorJSONBytes = 1 << 20

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any, allowEmpty bool) bool {
	if r.Body == nil {
		if allowEmpty {
			return true
		}
		writeJSONError(w, http.StatusBadRequest, "request body is required")
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxMonitorJSONBytes+1))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("reading request body: %v", err))
		return false
	}
	if len(raw) > maxMonitorJSONBytes {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return false
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		if allowEmpty {
			return true
		}
		writeJSONError(w, http.StatusBadRequest, "empty json body")
		return false
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("invalid json body: %v", err))
		return false
	}
	return true
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error": msg,
	})
}

func registerDocEndpoint(mux *http.ServeMux, route, docsDir, filename, contentType string) {
	targetPath := filepath.Join(docsDir, filename)
	mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		data, err := os.ReadFile(targetPath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				writeJSONError(w, http.StatusNotFound, "architecture artifact not found")
				return
			}
			writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("reading %s: %v", filename, err))
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(data)
		}
	})
}
