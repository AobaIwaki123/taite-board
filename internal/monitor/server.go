package monitor

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/AobaIwaki123/taite-board/internal/candidate"
	"github.com/AobaIwaki123/taite-board/internal/gcs"
	"github.com/AobaIwaki123/taite-board/internal/raw"
	"github.com/AobaIwaki123/taite-board/internal/resolve"
	"github.com/AobaIwaki123/taite-board/internal/schedule"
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
	ScrapeQueuePath     string
	WorkerContext       context.Context
	DocsDir             string
	TriggerReconcileJob func(ctx context.Context, group string, dryRun bool) (string, error)
	ImageFingerprinter  schedule.ImageFingerprinter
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

// NewHandler creates an http.Handler that serves the dashboard, API, metrics, and intake endpoint.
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

	mux.HandleFunc("/api/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(collector.Snapshot())
	})

	mux.HandleFunc("/metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, collector.PrometheusMetrics())
	})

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

	registerIntakeRoutes(mux, collector, fetcher, resolver, cfg, locker)
	registerSessionRoutes(mux, cfg, locker)
	registerPromotionRoutes(mux, cfg, locker)
	registerOpsRoutes(mux, collector, fetcher, cfg, locker, heavySem)

	return mux
}
