package main

import (
	"context"
	"testing"
)

func TestBuildMonitorHandlerConfig_IncludesImageFingerprinter(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := buildMonitorHandlerConfig(ctx, nil, "data-bkt", "state-bkt", "")
	if cfg.ImageFingerprinter == nil {
		t.Fatal("expected buildMonitorHandlerConfig to wire ImageFingerprinter so promote/patch/scrape deduplicate images in production")
	}
	if cfg.WorkerContext == nil {
		t.Fatal("expected buildMonitorHandlerConfig to wire WorkerContext so scrape queue worker runs in production")
	}
}
