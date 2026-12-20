package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/AobaIwaki123/taite-board/internal/gcs"
	"github.com/AobaIwaki123/taite-board/internal/promexport"
)

func runMetricsExport(args []string) {
	fs := flag.NewFlagSet("metrics-export", flag.ExitOnError)
	defaultProm := strings.TrimSpace(os.Getenv("PROMETHEUS_URL"))
	if defaultProm == "" {
		defaultProm = "http://kube-prometheus-stack-prometheus.observability.svc.cluster.local:9090"
	}
	defaultBucket := strings.TrimSpace(os.Getenv("GCS_STATE_BUCKET"))
	if defaultBucket == "" {
		defaultBucket = "taite-board-state"
	}

	promURL := fs.String("prom-url", defaultProm, "Prometheus base URL")
	namespace := fs.String("namespace", "ribonclock", "Kubernetes namespace to inspect")
	windowsCSV := fs.String("windows", "1h,24h,7d", "Comma-separated PromQL range windows")
	bucket := fs.String("bucket", defaultBucket, "Target GCS state bucket")
	prefix := fs.String("prefix", "ops/metrics", "Target GCS object prefix")
	dryRun := fs.Bool("dry-run", false, "Print report JSON without uploading to GCS")
	_ = fs.Parse(args)

	var windows []string
	for _, w := range strings.Split(*windowsCSV, ",") {
		if t := strings.TrimSpace(w); t != "" {
			windows = append(windows, t)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	client := &promexport.Client{BaseURL: *promURL}
	report, err := promexport.Collect(ctx, client, *namespace, windows, time.Now())
	if err != nil {
		fmt.Fprintf(os.Stderr, "metrics-export collect failed: %v\n", err)
		os.Exit(1)
	}

	payload, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "metrics-export marshal failed: %v\n", err)
		os.Exit(1)
	}
	payload = append(payload, '\n')

	if *dryRun {
		fmt.Print(string(payload))
		return
	}

	store, err := gcs.NewClientFromEnv()
	if err != nil || store == nil {
		fmt.Fprintf(os.Stderr, "metrics-export GCS init failed: %v\n", err)
		os.Exit(1)
	}

	cleanPrefix := strings.Trim(strings.TrimSpace(*prefix), "/")
	targets := []string{
		fmt.Sprintf("%s/latest.json", cleanPrefix),
		fmt.Sprintf("%s/%s.json", cleanPrefix, report.DateJST),
	}
	for _, obj := range targets {
		if err := store.PutObject(ctx, *bucket, obj, "application/json; charset=utf-8", "no-cache, max-age=0", payload); err != nil {
			fmt.Fprintf(os.Stderr, "metrics-export upload gs://%s/%s failed: %v\n", *bucket, obj, err)
			os.Exit(1)
		}
		fmt.Printf("Uploaded Prometheus daily metrics to gs://%s/%s\n", *bucket, obj)
	}
}
