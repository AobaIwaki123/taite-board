package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/AobaIwaki123/taite-board/internal/reconcile"
	"github.com/AobaIwaki123/taite-board/internal/scrape"
)

func registerOpsRoutes(mux *http.ServeMux, collector *Collector, fetcher PostFetcher, cfg HandlerConfig, locker *groupLocker, heavySem chan struct{}) {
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
			Group:              group,
			UserID:             strings.TrimSpace(req.UserID),
			SinceID:            strings.TrimSpace(req.SinceID),
			IgnoreCheckpoint:   req.IgnoreCheckpoint,
			RequireMedia:       req.RequireMedia,
			MaxAgeHours:        maxAge,
			AutoUpsert:         req.AutoUpsert,
			DryRun:             req.DryRun,
			RegistryStore:      cfg.Store,
			RegistryBucket:     cfg.DataBucket,
			Source:             src,
			State:              scrapeStateStore(cfg),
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
}
