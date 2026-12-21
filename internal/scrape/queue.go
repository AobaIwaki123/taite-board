package scrape

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/AobaIwaki123/taite-board/internal/gcs"
	"github.com/AobaIwaki123/taite-board/internal/source/x"
)

const (
	// DefaultGCSQueueObject stores the asynchronous X scrape ingestion queue in GCS state bucket.
	DefaultGCSQueueObject     = "scrape/queue.json"
	maxQueueItems             = 500
	defaultMaxQueueAttempts   = 3
	defaultStaleProcessingTTL = 5 * time.Minute
	defaultWorkerPollInterval = 15 * time.Second
	defaultPerItemTimeout     = 90 * time.Second
)

// QueueItemStatus represents the processing lifecycle of a queued X status URL.
type QueueItemStatus string

const (
	QueueStatusQueued     QueueItemStatus = "queued"
	QueueStatusProcessing QueueItemStatus = "processing"
	QueueStatusDone       QueueItemStatus = "done"
	QueueStatusFailed     QueueItemStatus = "failed"
)

// QueueItem is a single deduplicated X post ingestion job keyed by "<group>:<status_id>".
type QueueItem struct {
	Key        string          `json:"key"`
	Group      string          `json:"group"`
	StatusID   string          `json:"status_id"`
	URL        string          `json:"url"`
	AutoUpsert bool            `json:"auto_upsert"`
	Status     QueueItemStatus `json:"status"`
	Attempts   int             `json:"attempts"`
	EnqueuedAt string          `json:"enqueued_at"`
	UpdatedAt  string          `json:"updated_at"`
	StartedAt  string          `json:"started_at,omitempty"`
	FinishedAt string          `json:"finished_at,omitempty"`
	Outcome    string          `json:"outcome,omitempty"`
	SessionID  string          `json:"session_id,omitempty"`
	Error      string          `json:"error,omitempty"`
}

// QueueDoc is the persisted scrape queue state stored in GCS or local disk.
type QueueDoc struct {
	SchemaVersion int         `json:"schema_version"`
	UpdatedAt     string      `json:"updated_at"`
	Items         []QueueItem `json:"items"`
	generation    string
}

// QueueStore abstracts loading and saving QueueDoc locally or in GCS.
type QueueStore interface {
	Load(ctx context.Context) (*QueueDoc, error)
	Save(ctx context.Context, doc *QueueDoc) error
}

// NewEmptyQueueDoc initializes an empty QueueDoc with non-nil slices.
func NewEmptyQueueDoc() *QueueDoc {
	return &QueueDoc{
		SchemaVersion: 1,
		Items:         []QueueItem{},
	}
}

func normalizeQueueDoc(doc *QueueDoc) *QueueDoc {
	if doc == nil {
		return NewEmptyQueueDoc()
	}
	if doc.SchemaVersion < 1 {
		doc.SchemaVersion = 1
	}
	if doc.Items == nil {
		doc.Items = []QueueItem{}
	}
	return doc
}

// NormalizeQueueGroup standardizes a group identifier for queue keys.
func NormalizeQueueGroup(rawGroup string) string {
	g := strings.TrimSpace(strings.ToLower(rawGroup))
	if g == "" || g == "all" || g == "rincent" {
		return "ribonclock"
	}
	return g
}

// QueueKey returns the canonical unique key "<group>:<status_id>".
func QueueKey(group, statusID string) string {
	return fmt.Sprintf("%s:%s", NormalizeQueueGroup(group), strings.TrimSpace(statusID))
}

// UpdateQueue performs a Load-modify-Save cycle retrying on GCS generation conflicts.
func UpdateQueue(ctx context.Context, store QueueStore, fn func(doc *QueueDoc) (bool, error)) error {
	for attempt := 0; attempt < 5; attempt++ {
		doc, err := store.Load(ctx)
		if err != nil {
			return err
		}
		changed, err := fn(doc)
		if err != nil {
			return err
		}
		if !changed {
			return nil
		}
		err = store.Save(ctx, doc)
		if errors.Is(err, gcs.ErrGenerationMismatch) {
			continue
		}
		return err
	}
	return fmt.Errorf("updating scrape queue: %w", gcs.ErrGenerationMismatch)
}

// FileQueueStore persists QueueDoc as JSON on local disk using atomic rename.
type FileQueueStore struct {
	Path string
}

// Load reads QueueDoc from disk, returning an empty QueueDoc when missing.
func (s *FileQueueStore) Load(_ context.Context) (*QueueDoc, error) {
	if strings.TrimSpace(s.Path) == "" {
		return NewEmptyQueueDoc(), nil
	}
	data, err := os.ReadFile(s.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return NewEmptyQueueDoc(), nil
		}
		return nil, fmt.Errorf("reading scrape queue %s: %w", s.Path, err)
	}
	var doc QueueDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parsing scrape queue %s: %w", s.Path, err)
	}
	return normalizeQueueDoc(&doc), nil
}

// Save writes QueueDoc atomically to local disk.
func (s *FileQueueStore) Save(_ context.Context, doc *QueueDoc) error {
	if strings.TrimSpace(s.Path) == "" {
		return nil
	}
	doc = normalizeQueueDoc(doc)
	doc.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := os.MkdirAll(filepath.Dir(s.Path), 0755); err != nil {
		return fmt.Errorf("creating scrape queue dir: %w", err)
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling scrape queue: %w", err)
	}
	tmp := fmt.Sprintf("%s.tmp.%d", s.Path, time.Now().UnixNano())
	if err := os.WriteFile(tmp, append(data, '\n'), 0644); err != nil {
		return fmt.Errorf("writing temp scrape queue: %w", err)
	}
	return os.Rename(tmp, s.Path)
}

// GCSQueueStore persists QueueDoc in GCS with optimistic CAS preconditions.
type GCSQueueStore struct {
	Store  gcs.ObjectStore
	Bucket string
	Object string
}

// Load fetches QueueDoc from GCS, returning an empty QueueDoc on ErrObjectNotFound.
func (s *GCSQueueStore) Load(ctx context.Context) (*QueueDoc, error) {
	obj := s.Object
	if obj == "" {
		obj = DefaultGCSQueueObject
	}
	var (
		data []byte
		gen  string
		err  error
	)
	if vs, ok := s.Store.(gcs.VersionedStore); ok {
		data, gen, err = vs.GetObjectVersion(ctx, s.Bucket, obj)
	} else {
		data, err = s.Store.GetObject(ctx, s.Bucket, obj)
	}
	if err != nil {
		if errors.Is(err, gcs.ErrObjectNotFound) {
			doc := NewEmptyQueueDoc()
			if _, ok := s.Store.(gcs.VersionedStore); ok {
				doc.generation = "0"
			}
			return doc, nil
		}
		return nil, fmt.Errorf("reading gs://%s/%s: %w", s.Bucket, obj, err)
	}
	var doc QueueDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parsing gs://%s/%s: %w", s.Bucket, obj, err)
	}
	doc.generation = gen
	return normalizeQueueDoc(&doc), nil
}

// Save uploads QueueDoc to GCS with generation precondition when available.
func (s *GCSQueueStore) Save(ctx context.Context, doc *QueueDoc) error {
	obj := s.Object
	if obj == "" {
		obj = DefaultGCSQueueObject
	}
	doc = normalizeQueueDoc(doc)
	doc.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling scrape queue: %w", err)
	}
	payload := append(data, '\n')
	if vs, ok := s.Store.(gcs.VersionedStore); ok && doc.generation != "" {
		return vs.PutObjectIfGeneration(ctx, s.Bucket, obj, "application/json; charset=utf-8", "no-cache, no-store, must-revalidate", payload, doc.generation)
	}
	return s.Store.PutObject(ctx, s.Bucket, obj, "application/json; charset=utf-8", "no-cache, no-store, must-revalidate", payload)
}

// EnqueueOptions configures URL deduplication and enqueueing.
type EnqueueOptions struct {
	Group      string
	URLs       []string
	AutoUpsert bool
	Force      bool
	KnownIDs   map[string]bool
	NowFunc    func() time.Time
}

// EnqueueResult reports deduplication counts and resulting queue depth.
type EnqueueResult struct {
	Group                 string `json:"group"`
	SubmittedCount        int    `json:"submitted_count"`
	EnqueuedCount         int    `json:"enqueued_count"`
	SkippedDuplicateCount int    `json:"skipped_duplicate_count"`
	SkippedKnownCount     int    `json:"skipped_known_count"`
	InvalidCount          int    `json:"invalid_count"`
	QueueDepth            int    `json:"queue_depth"`
}

// EnqueueURLs deduplicates submitted X URLs by canonical "<group>:<status_id>" key
// against both the persistent queue and known processed/scheduled status IDs before appending.
func EnqueueURLs(ctx context.Context, store QueueStore, opts EnqueueOptions) (*EnqueueResult, error) {
	if store == nil {
		return nil, fmt.Errorf("queue store is required")
	}
	group := NormalizeQueueGroup(opts.Group)
	nowFn := opts.NowFunc
	if nowFn == nil {
		nowFn = time.Now
	}
	nowISO := nowFn().UTC().Format(time.RFC3339)

	res := &EnqueueResult{
		Group:          group,
		SubmittedCount: len(opts.URLs),
	}

	err := UpdateQueue(ctx, store, func(doc *QueueDoc) (bool, error) {
		// Reset counters on CAS retry so returned metrics match the committed write.
		res.EnqueuedCount = 0
		res.SkippedDuplicateCount = 0
		res.SkippedKnownCount = 0
		res.InvalidCount = 0
		res.QueueDepth = 0

		indexByKey := make(map[string]int, len(doc.Items))
		for i := range doc.Items {
			indexByKey[doc.Items[i].Key] = i
		}

		seenInBatch := make(map[string]bool, len(opts.URLs))
		changed := false

		for _, rawURL := range opts.URLs {
			u := strings.TrimSpace(rawURL)
			if u == "" {
				res.InvalidCount++
				continue
			}
			statusID := x.ExtractStatusID(u)
			if statusID == "" {
				res.InvalidCount++
				continue
			}
			key := QueueKey(group, statusID)
			if seenInBatch[key] {
				res.SkippedDuplicateCount++
				continue
			}
			seenInBatch[key] = true

			if idx, exists := indexByKey[key]; exists {
				existing := &doc.Items[idx]
				if existing.Status == QueueStatusProcessing {
					res.SkippedDuplicateCount++
					continue
				}
				if !opts.Force && (existing.Status == QueueStatusQueued || existing.Status == QueueStatusDone) {
					res.SkippedDuplicateCount++
					continue
				}
				// Re-queue failed items automatically, or done/queued items when force=true.
				wasFailed := existing.Status == QueueStatusFailed
				existing.URL = u
				existing.AutoUpsert = opts.AutoUpsert
				existing.Status = QueueStatusQueued
				existing.UpdatedAt = nowISO
				existing.StartedAt = ""
				existing.FinishedAt = ""
				existing.Outcome = ""
				existing.SessionID = ""
				existing.Error = ""
				if opts.Force || wasFailed {
					existing.Attempts = 0
				}
				res.EnqueuedCount++
				changed = true
				continue
			}

			if !opts.Force && opts.KnownIDs[statusID] {
				res.SkippedKnownCount++
				continue
			}

			doc.Items = append(doc.Items, QueueItem{
				Key:        key,
				Group:      group,
				StatusID:   statusID,
				URL:        u,
				AutoUpsert: opts.AutoUpsert,
				Status:     QueueStatusQueued,
				Attempts:   0,
				EnqueuedAt: nowISO,
				UpdatedAt:  nowISO,
			})
			indexByKey[key] = len(doc.Items) - 1
			res.EnqueuedCount++
			changed = true
		}

		if changed {
			pruneQueueItems(doc, maxQueueItems)
		}
		for _, item := range doc.Items {
			if item.Status == QueueStatusQueued || item.Status == QueueStatusProcessing {
				res.QueueDepth++
			}
		}
		return changed, nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func pruneQueueItems(doc *QueueDoc, limit int) {
	if limit <= 0 || len(doc.Items) <= limit {
		return
	}
	excess := len(doc.Items) - limit
	out := make([]QueueItem, 0, len(doc.Items))
	for _, item := range doc.Items {
		isTerminal := item.Status == QueueStatusDone || item.Status == QueueStatusFailed
		if excess > 0 && isTerminal {
			excess--
			continue
		}
		out = append(out, item)
	}
	doc.Items = out
}

// ClaimNext recovers expired processing leases and claims the oldest queued item.
func ClaimNext(ctx context.Context, store QueueStore, now time.Time, staleTTL time.Duration, maxAttempts int) (*QueueItem, error) {
	if store == nil {
		return nil, fmt.Errorf("queue store is required")
	}
	if staleTTL <= 0 {
		staleTTL = defaultStaleProcessingTTL
	}
	if maxAttempts <= 0 {
		maxAttempts = defaultMaxQueueAttempts
	}
	nowUTC := now.UTC()
	nowISO := nowUTC.Format(time.RFC3339)

	var claimed *QueueItem
	err := UpdateQueue(ctx, store, func(doc *QueueDoc) (bool, error) {
		claimed = nil
		changed := false

		// Recover items left in processing state after a crash or pod restart.
		for i := range doc.Items {
			if doc.Items[i].Status != QueueStatusProcessing {
				continue
			}
			started, err := time.Parse(time.RFC3339, strings.TrimSpace(doc.Items[i].StartedAt))
			if err == nil && nowUTC.Sub(started) < staleTTL {
				continue
			}
			if doc.Items[i].Attempts >= maxAttempts {
				doc.Items[i].Status = QueueStatusFailed
				doc.Items[i].FinishedAt = nowISO
				doc.Items[i].UpdatedAt = nowISO
				doc.Items[i].Error = "processing lease expired after max attempts"
			} else {
				doc.Items[i].Status = QueueStatusQueued
				doc.Items[i].StartedAt = ""
				doc.Items[i].UpdatedAt = nowISO
			}
			changed = true
		}

		for i := range doc.Items {
			if doc.Items[i].Status != QueueStatusQueued {
				continue
			}
			doc.Items[i].Status = QueueStatusProcessing
			doc.Items[i].Attempts++
			doc.Items[i].StartedAt = nowISO
			doc.Items[i].UpdatedAt = nowISO
			doc.Items[i].Error = ""
			cp := doc.Items[i]
			claimed = &cp
			changed = true
			break
		}
		return changed, nil
	})
	if err != nil {
		return nil, err
	}
	return claimed, nil
}

// CompleteQueueItem marks a claimed item as done with its pipeline outcome.
func CompleteQueueItem(ctx context.Context, store QueueStore, key, outcome, sessionID string, now time.Time) error {
	nowISO := now.UTC().Format(time.RFC3339)
	return UpdateQueue(ctx, store, func(doc *QueueDoc) (bool, error) {
		for i := range doc.Items {
			if doc.Items[i].Key != key {
				continue
			}
			doc.Items[i].Status = QueueStatusDone
			doc.Items[i].Outcome = strings.TrimSpace(outcome)
			doc.Items[i].SessionID = strings.TrimSpace(sessionID)
			doc.Items[i].Error = ""
			doc.Items[i].UpdatedAt = nowISO
			doc.Items[i].FinishedAt = nowISO
			return true, nil
		}
		return false, nil
	})
}

// FailQueueItem marks a claimed item as re-queued (when retries remain) or permanently failed.
func FailQueueItem(ctx context.Context, store QueueStore, key, errMsg string, maxAttempts int, now time.Time) error {
	if maxAttempts <= 0 {
		maxAttempts = defaultMaxQueueAttempts
	}
	nowISO := now.UTC().Format(time.RFC3339)
	return UpdateQueue(ctx, store, func(doc *QueueDoc) (bool, error) {
		for i := range doc.Items {
			if doc.Items[i].Key != key {
				continue
			}
			doc.Items[i].Error = strings.TrimSpace(errMsg)
			doc.Items[i].UpdatedAt = nowISO
			if doc.Items[i].Attempts >= maxAttempts {
				doc.Items[i].Status = QueueStatusFailed
				doc.Items[i].FinishedAt = nowISO
			} else {
				doc.Items[i].Status = QueueStatusQueued
				doc.Items[i].StartedAt = ""
			}
			return true, nil
		}
		return false, nil
	})
}

// ReleaseQueueItem returns a processing item to queued without consuming its attempt count (used on graceful shutdown).
func ReleaseQueueItem(ctx context.Context, store QueueStore, key string, now time.Time) error {
	nowISO := now.UTC().Format(time.RFC3339)
	return UpdateQueue(ctx, store, func(doc *QueueDoc) (bool, error) {
		for i := range doc.Items {
			if doc.Items[i].Key != key || doc.Items[i].Status != QueueStatusProcessing {
				continue
			}
			doc.Items[i].Status = QueueStatusQueued
			if doc.Items[i].Attempts > 0 {
				doc.Items[i].Attempts--
			}
			doc.Items[i].StartedAt = ""
			doc.Items[i].UpdatedAt = nowISO
			return true, nil
		}
		return false, nil
	})
}

// QueueSnapshot summarizes the current state of the scrape queue for inspection APIs.
type QueueSnapshot struct {
	UpdatedAt  string      `json:"updated_at,omitempty"`
	Total      int         `json:"total"`
	Queued     int         `json:"queued"`
	Processing int         `json:"processing"`
	Done       int         `json:"done"`
	Failed     int         `json:"failed"`
	Items      []QueueItem `json:"items"`
}

// BuildQueueSnapshot aggregates counts and returns active + most recent items.
func BuildQueueSnapshot(doc *QueueDoc, groupFilter string, limit int) QueueSnapshot {
	doc = normalizeQueueDoc(doc)
	if limit <= 0 {
		limit = 30
	}
	filterGroup := ""
	if strings.TrimSpace(groupFilter) != "" {
		filterGroup = NormalizeQueueGroup(groupFilter)
	}

	snap := QueueSnapshot{
		UpdatedAt: doc.UpdatedAt,
		Items:     []QueueItem{},
	}
	filtered := make([]QueueItem, 0, len(doc.Items))
	for _, item := range doc.Items {
		if filterGroup != "" && item.Group != filterGroup {
			continue
		}
		snap.Total++
		switch item.Status {
		case QueueStatusQueued:
			snap.Queued++
		case QueueStatusProcessing:
			snap.Processing++
		case QueueStatusDone:
			snap.Done++
		case QueueStatusFailed:
			snap.Failed++
		}
		filtered = append(filtered, item)
	}

	statusRank := func(s QueueItemStatus) int {
		switch s {
		case QueueStatusProcessing:
			return 0
		case QueueStatusQueued:
			return 1
		case QueueStatusFailed:
			return 2
		default:
			return 3
		}
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		ri, rj := statusRank(filtered[i].Status), statusRank(filtered[j].Status)
		if ri != rj {
			return ri < rj
		}
		return filtered[i].UpdatedAt > filtered[j].UpdatedAt
	})
	if len(filtered) > limit {
		filtered = filtered[:limit]
	}
	snap.Items = filtered
	return snap
}

// QueueWorkerConfig configures the single-concurrency background scrape queue consumer.
type QueueWorkerConfig struct {
	Store          QueueStore
	ProcessItem    func(ctx context.Context, item QueueItem) (outcome string, sessionID string, err error)
	PollInterval   time.Duration
	StaleTTL       time.Duration
	MaxAttempts    int
	PerItemTimeout time.Duration
	HeavySem       chan struct{}
	NowFunc        func() time.Time
}

// QueueWorker drains queued X URLs one by one in the background.
type QueueWorker struct {
	cfg      QueueWorkerConfig
	notifyCh chan struct{}
}

// NewQueueWorker constructs a QueueWorker with sane defaults.
func NewQueueWorker(cfg QueueWorkerConfig) *QueueWorker {
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = defaultWorkerPollInterval
	}
	if cfg.StaleTTL <= 0 {
		cfg.StaleTTL = defaultStaleProcessingTTL
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = defaultMaxQueueAttempts
	}
	if cfg.PerItemTimeout <= 0 {
		cfg.PerItemTimeout = defaultPerItemTimeout
	}
	if cfg.NowFunc == nil {
		cfg.NowFunc = time.Now
	}
	return &QueueWorker{
		cfg:      cfg,
		notifyCh: make(chan struct{}, 1),
	}
}

// Notify wakes the worker immediately if it is idle.
func (w *QueueWorker) Notify() {
	if w == nil {
		return
	}
	select {
	case w.notifyCh <- struct{}{}:
	default:
	}
}

// Run drains pending items at startup and whenever notified or polled until ctx is cancelled.
func (w *QueueWorker) Run(ctx context.Context) {
	if w == nil || w.cfg.Store == nil || w.cfg.ProcessItem == nil {
		return
	}
	w.Drain(ctx)
	ticker := time.NewTicker(w.cfg.PollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-w.notifyCh:
			w.Drain(ctx)
		case <-ticker.C:
			w.Drain(ctx)
		}
	}
}

// Drain processes queued items sequentially until the queue is empty or ctx is cancelled.
func (w *QueueWorker) Drain(ctx context.Context) {
	if w == nil || w.cfg.Store == nil || w.cfg.ProcessItem == nil {
		return
	}
	for {
		if ctx.Err() != nil {
			return
		}
		item, err := ClaimNext(ctx, w.cfg.Store, w.cfg.NowFunc(), w.cfg.StaleTTL, w.cfg.MaxAttempts)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("Scrape queue claim failed", "err", err)
			}
			return
		}
		if item == nil {
			return
		}

		if w.cfg.HeavySem != nil {
			select {
			case w.cfg.HeavySem <- struct{}{}:
			case <-ctx.Done():
				relCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				_ = ReleaseQueueItem(relCtx, w.cfg.Store, item.Key, w.cfg.NowFunc())
				cancel()
				return
			}
		}

		itemCtx, itemCancel := context.WithTimeout(ctx, w.cfg.PerItemTimeout)
		outcome, sessionID, procErr := w.cfg.ProcessItem(itemCtx, *item)
		itemCancel()

		if w.cfg.HeavySem != nil {
			<-w.cfg.HeavySem
		}

		if ctx.Err() != nil {
			relCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = ReleaseQueueItem(relCtx, w.cfg.Store, item.Key, w.cfg.NowFunc())
			cancel()
			return
		}

		if procErr != nil {
			slog.Warn("Scrape queue item failed", "key", item.Key, "attempt", item.Attempts, "err", procErr)
			if fErr := FailQueueItem(ctx, w.cfg.Store, item.Key, procErr.Error(), w.cfg.MaxAttempts, w.cfg.NowFunc()); fErr != nil {
				slog.Warn("Failed to record scrape queue failure", "key", item.Key, "err", fErr)
			}
			continue
		}

		slog.Info("Scrape queue item completed", "key", item.Key, "outcome", outcome, "sessionId", sessionID)
		if cErr := CompleteQueueItem(ctx, w.cfg.Store, item.Key, outcome, sessionID, w.cfg.NowFunc()); cErr != nil {
			slog.Warn("Failed to record scrape queue completion", "key", item.Key, "err", cErr)
		}
	}
}
