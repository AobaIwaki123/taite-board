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
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/AobaIwaki123/taite-board/internal/gcs"
	"github.com/AobaIwaki123/taite-board/internal/groups"
	"github.com/AobaIwaki123/taite-board/internal/schedule"
	"github.com/AobaIwaki123/taite-board/internal/scrape"
	"github.com/AobaIwaki123/taite-board/internal/validate"
)

type validationError struct {
	Errors []string
}

func (e *validationError) Error() string {
	return "schedule validation failed: " + strings.Join(e.Errors, "; ")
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

func (a *monitorScheduleAccessor) UpdateSchedule(ctx context.Context, group string, transform func([]byte) ([]byte, error)) error {
	return updateGroupSchedule(ctx, a.cfg, a.locker, group, transform)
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

func scrapeQueueStore(cfg HandlerConfig) scrape.QueueStore {
	if cfg.Store != nil && cfg.StateBucket != "" {
		return &scrape.GCSQueueStore{
			Store:  cfg.Store,
			Bucket: cfg.StateBucket,
			Object: scrape.DefaultGCSQueueObject,
		}
	}
	path := strings.TrimSpace(cfg.ScrapeQueuePath)
	if path == "" {
		if _, err := os.Stat("/var/log/ribonclock"); err == nil {
			path = "/var/log/ribonclock/scrape_queue.json"
		} else {
			path = "data/scrape_queue.json"
		}
	}
	return &scrape.FileQueueStore{Path: path}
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
