package main

import "testing"

func TestBuildMonitorHandlerConfig_IncludesImageFingerprinter(t *testing.T) {
	cfg := buildMonitorHandlerConfig(nil, "data-bkt", "state-bkt", "")
	if cfg.ImageFingerprinter == nil {
		t.Fatal("expected buildMonitorHandlerConfig to wire ImageFingerprinter so promote/patch/scrape deduplicate images in production")
	}
}
