package scrape

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/AobaIwaki123/taite-board/internal/schedule"
)

func TestEnqueueURLs_DeduplicatesByCanonicalKeyAndKnownIDs(t *testing.T) {
	store := &FileQueueStore{Path: filepath.Join(t.TempDir(), "queue.json")}
	fixedNow := time.Date(2026, 12, 22, 0, 30, 0, 0, time.UTC)

	res1, err := EnqueueURLs(context.Background(), store, EnqueueOptions{
		Group: "ribonclock",
		URLs: []string{
			"https://x.com/Ribbon_Clock/status/2133927292682502272?s=20",
			"https://twitter.com/ribbon_clock/status/2133927292682502272/photo/1", // same status ID in batch
			"https://x.com/Ribbon_Clock/status/2133910155142332901",              // already in knownIDs
			"https://x.com/Ribbon_Clock/status/2133999999999999999",              // brand new
			"https://example.com/not-a-status",                                   // invalid
		},
		AutoUpsert: true,
		KnownIDs: map[string]bool{
			"2133910155142332901": true,
		},
		NowFunc: func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("EnqueueURLs failed: %v", err)
	}
	if res1.EnqueuedCount != 2 {
		t.Fatalf("expected EnqueuedCount=2, got %+v", res1)
	}
	if res1.SkippedDuplicateCount != 1 {
		t.Fatalf("expected SkippedDuplicateCount=1, got %+v", res1)
	}
	if res1.SkippedKnownCount != 1 {
		t.Fatalf("expected SkippedKnownCount=1, got %+v", res1)
	}
	if res1.InvalidCount != 1 {
		t.Fatalf("expected InvalidCount=1, got %+v", res1)
	}
	if res1.QueueDepth != 2 {
		t.Fatalf("expected QueueDepth=2, got %+v", res1)
	}

	// Submitting the exact same URLs again must skip everything already queued.
	res2, err := EnqueueURLs(context.Background(), store, EnqueueOptions{
		Group: "ribonclock",
		URLs: []string{
			"https://x.com/Ribbon_Clock/status/2133927292682502272",
			"https://x.com/Ribbon_Clock/status/2133999999999999999",
		},
		AutoUpsert: true,
		NowFunc:    func() time.Time { return fixedNow.Add(time.Minute) },
	})
	if err != nil {
		t.Fatalf("second EnqueueURLs failed: %v", err)
	}
	if res2.EnqueuedCount != 0 || res2.SkippedDuplicateCount != 2 || res2.QueueDepth != 2 {
		t.Fatalf("expected all queued duplicates skipped, got %+v", res2)
	}
}

func TestQueueWorker_ProcessesRetryAndReenqueueFailed(t *testing.T) {
	store := &FileQueueStore{Path: filepath.Join(t.TempDir(), "queue.json")}
	baseTime := time.Date(2026, 12, 22, 1, 0, 0, 0, time.UTC)

	_, err := EnqueueURLs(context.Background(), store, EnqueueOptions{
		Group: "ribonclock",
		URLs: []string{
			"https://x.com/Ribbon_Clock/status/1001",
			"https://x.com/Ribbon_Clock/status/1002",
		},
		AutoUpsert: true,
		NowFunc:    func() time.Time { return baseTime },
	})
	if err != nil {
		t.Fatalf("enqueue failed: %v", err)
	}

	var mu sync.Mutex
	calls := map[string]int{}
	worker := NewQueueWorker(QueueWorkerConfig{
		Store:       store,
		MaxAttempts: 2,
		NowFunc:     func() time.Time { return baseTime.Add(time.Second) },
		ProcessItem: func(_ context.Context, item QueueItem) (string, string, error) {
			mu.Lock()
			calls[item.StatusID]++
			attempt := calls[item.StatusID]
			mu.Unlock()
			if item.StatusID == "1001" {
				return "auto_upserted", "20270110-1", nil
			}
			if attempt <= 2 {
				return "", "", errors.New("transient parser error")
			}
			return "staged", "", nil
		},
	})

	worker.Drain(context.Background())

	doc, err := store.Load(context.Background())
	if err != nil {
		t.Fatalf("load queue failed: %v", err)
	}
	snap := BuildQueueSnapshot(doc, "ribonclock", 10)
	if snap.Done != 1 || snap.Failed != 1 || snap.Queued != 0 || snap.Processing != 0 {
		t.Fatalf("unexpected snapshot after drain: %+v", snap)
	}

	// Re-submitting failed item 1002 (without force) should re-queue it, while done item 1001 is skipped.
	reRes, err := EnqueueURLs(context.Background(), store, EnqueueOptions{
		Group: "ribonclock",
		URLs: []string{
			"https://x.com/Ribbon_Clock/status/1001",
			"https://x.com/Ribbon_Clock/status/1002",
		},
		AutoUpsert: true,
		NowFunc:    func() time.Time { return baseTime.Add(2 * time.Minute) },
	})
	if err != nil {
		t.Fatalf("re-enqueue failed: %v", err)
	}
	if reRes.EnqueuedCount != 1 || reRes.SkippedDuplicateCount != 1 {
		t.Fatalf("expected failed item re-enqueued and done item skipped, got %+v", reRes)
	}

	worker.Drain(context.Background())
	doc2, err := store.Load(context.Background())
	if err != nil {
		t.Fatalf("load queue2 failed: %v", err)
	}
	snap2 := BuildQueueSnapshot(doc2, "ribonclock", 10)
	if snap2.Done != 2 || snap2.Failed != 0 {
		t.Fatalf("expected both items done after retry drain, got %+v", snap2)
	}
}

func TestClaimNext_RecoversStaleProcessingLease(t *testing.T) {
	store := &FileQueueStore{Path: filepath.Join(t.TempDir(), "queue.json")}
	t0 := time.Date(2026, 12, 22, 1, 0, 0, 0, time.UTC)

	_, err := EnqueueURLs(context.Background(), store, EnqueueOptions{
		Group:   "ribonclock",
		URLs:    []string{"https://x.com/Ribbon_Clock/status/2001"},
		NowFunc: func() time.Time { return t0 },
	})
	if err != nil {
		t.Fatalf("enqueue failed: %v", err)
	}

	claimed1, err := ClaimNext(context.Background(), store, t0, 5*time.Minute, 3)
	if err != nil || claimed1 == nil || claimed1.Attempts != 1 {
		t.Fatalf("expected first claim attempt=1, got %+v, err=%v", claimed1, err)
	}

	// Before lease TTL expires, nothing else should be claimed.
	claimedTooSoon, err := ClaimNext(context.Background(), store, t0.Add(2*time.Minute), 5*time.Minute, 3)
	if err != nil || claimedTooSoon != nil {
		t.Fatalf("expected nil claim before stale TTL, got %+v, err=%v", claimedTooSoon, err)
	}

	// After lease TTL expires, item is reclaimed cleanly.
	claimed2, err := ClaimNext(context.Background(), store, t0.Add(6*time.Minute), 5*time.Minute, 3)
	if err != nil || claimed2 == nil || claimed2.Attempts != 2 {
		t.Fatalf("expected reclaimed item attempt=2, got %+v, err=%v", claimed2, err)
	}
}

type countingFingerprinter struct {
	mu    sync.Mutex
	calls map[string]int
}

func (c *countingFingerprinter) Fingerprint(_ context.Context, rawURL string) (schedule.ImageSignature, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.calls == nil {
		c.calls = map[string]int{}
	}
	c.calls[rawURL]++
	return schedule.ImageSignature{Hash: 0x1234, Valid: true}, nil
}

func TestRunMemoizedFingerprinter_DeduplicatesCalls(t *testing.T) {
	base := &countingFingerprinter{}
	memo := newRunMemoizedFingerprinter(base)

	url := "https://pbs.twimg.com/media/abc.jpg?name=large"
	sig1, err := memo.Fingerprint(context.Background(), url)
	if err != nil || sig1.Hash != 0x1234 || !sig1.Valid {
		t.Fatalf("unexpected first sig: %+v, err=%v", sig1, err)
	}
	sig2, err := memo.Fingerprint(context.Background(), url)
	if err != nil || sig2.Hash != 0x1234 || !sig2.Valid {
		t.Fatalf("unexpected second sig: %+v, err=%v", sig2, err)
	}
	if base.calls[url] != 1 {
		t.Fatalf("expected base Fingerprinter to be called once, got %d", base.calls[url])
	}
}
