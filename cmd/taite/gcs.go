package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/AobaIwaki123/taite-board/internal/gcs"
	"github.com/AobaIwaki123/taite-board/internal/schedule"
)

func runGCS(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "Usage: taite gcs <push|pull|sync-promotions> [--bucket taite-board-data]")
		os.Exit(1)
	}

	sub := args[0]
	fsFlags := flag.NewFlagSet("gcs "+sub, flag.ExitOnError)
	defaultBucket := os.Getenv("GCS_DATA_BUCKET")
	if defaultBucket == "" {
		defaultBucket = "taite-board-data"
	}
	bucket := fsFlags.String("bucket", defaultBucket, "GCS data bucket name")

	var force *bool
	if sub == "push" {
		force = fsFlags.Bool("force", false, "Force push even if session count decreases")
	}

	_ = fsFlags.Parse(args[1:])
	positional := fsFlags.Args()

	client, err := gcs.NewClientFromEnv()
	if err != nil {
		fmt.Fprintf(os.Stderr, "GCS credentials error: %v\n", err)
		os.Exit(1)
	}
	if client == nil {
		fmt.Fprintln(os.Stderr, "Error: set GOOGLE_APPLICATION_CREDENTIALS, GCS_CREDENTIALS_FILE, or GCS_CREDENTIALS_JSON")
		os.Exit(1)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	switch sub {
	case "push":
		if err := gcsPush(ctx, client, *bucket, *force); err != nil {
			fmt.Fprintf(os.Stderr, "GCS push failed: %v\n", err)
			os.Exit(1)
		}
	case "pull":
		if err := gcsPull(ctx, client, *bucket); err != nil {
			fmt.Fprintf(os.Stderr, "GCS pull failed: %v\n", err)
			os.Exit(1)
		}
	case "sync-promotions":
		if len(positional) < 2 {
			fmt.Fprintln(os.Stderr, "Usage: taite gcs sync-promotions <local-path> <gcs-object-name> [--bucket taite-board-data]")
			os.Exit(1)
		}
		localPath := positional[0]
		objectName := positional[1]
		if err := gcsSyncPromotions(ctx, client, *bucket, localPath, objectName); err != nil {
			fmt.Fprintf(os.Stderr, "GCS sync-promotions failed: %v\n", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintf(os.Stderr, "Unknown gcs subcommand: %s (expected push, pull, or sync-promotions)\n", sub)
		os.Exit(1)
	}
}

type scheduleDoc struct {
	TargetGroup    json.RawMessage   `json:"target_group,omitempty"`
	FeaturedMember json.RawMessage   `json:"featured_member,omitempty"`
	Promotions     json.RawMessage   `json:"promotions,omitempty"`
	CurrentNextID  string            `json:"current_next_id,omitempty"`
	Sessions       []json.RawMessage `json:"sessions"`
	SchemaVersion  int               `json:"schema_version"`
	GeneratedAt    string            `json:"generated_at"`
	Timezone       string            `json:"timezone"`
}

func countSessions(data []byte) (int, error) {
	var doc scheduleDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return 0, err
	}
	return len(doc.Sessions), nil
}

func gcsPush(ctx context.Context, store gcs.ObjectStore, bucket string, force bool) error {
	type uploadItem struct {
		localPath  string
		objectName string
	}
	var items []uploadItem

	if _, err := os.Stat("data/groups.json"); err == nil {
		items = append(items, uploadItem{"data/groups.json", "data/groups.json"})
	}

	_ = filepath.WalkDir("data/groups", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if filepath.Base(path) == "schedule.json" {
			items = append(items, uploadItem{path, filepath.ToSlash(path)})
		}
		return nil
	})
	_ = filepath.WalkDir("data/events", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.HasSuffix(path, ".json") {
			items = append(items, uploadItem{path, filepath.ToSlash(path)})
		}
		return nil
	})

	for _, item := range items {
		data, err := os.ReadFile(item.localPath)
		if err != nil {
			return fmt.Errorf("reading %s: %w", item.localPath, err)
		}

		if strings.HasSuffix(item.objectName, "schedule.json") {
			existingData, err := store.GetObject(ctx, bucket, item.objectName)
			if err == nil {
				existingCount, err := countSessions(existingData)
				if err == nil {
					localCount, err := countSessions(data)
					if err == nil {
						if localCount < existingCount && !force {
							return fmt.Errorf("session count would decrease from %d to %d for %s (use --force to override)", existingCount, localCount, item.objectName)
						}
					}
				}
			} else if !errors.Is(err, gcs.ErrObjectNotFound) {
				return fmt.Errorf("checking existing schedule %s: %w", item.objectName, err)
			}
		}

		if err := store.PutObject(ctx, bucket, item.objectName, "application/json; charset=utf-8", "no-cache, max-age=0", data); err != nil {
			return fmt.Errorf("uploading %s -> gs://%s/%s: %w", item.localPath, bucket, item.objectName, err)
		}
		fmt.Printf("  ↑ %s -> gs://%s/%s (%d bytes)\n", item.localPath, bucket, item.objectName, len(data))
	}
	fmt.Printf("✓ Pushed %d object(s) to gs://%s\n", len(items), bucket)
	return nil
}

func gcsSyncPromotions(ctx context.Context, store gcs.ObjectStore, bucket, localPath, objectName string) error {
	localData, err := os.ReadFile(localPath)
	if err != nil {
		return fmt.Errorf("reading local file %s: %w", localPath, err)
	}

	var localDoc scheduleDoc
	if err := json.Unmarshal(localData, &localDoc); err != nil {
		return fmt.Errorf("parsing local file %s: %w", localPath, err)
	}

	err = gcs.UpdateObjectWithGeneration(ctx, store, bucket, objectName, "application/json; charset=utf-8", "no-cache, max-age=0", 5, func(before []byte) ([]byte, error) {
		if len(before) == 0 {
			return nil, fmt.Errorf("GCS object %s not found or empty", objectName)
		}

		var gcsDoc scheduleDoc
		if err := json.Unmarshal(before, &gcsDoc); err != nil {
			return nil, fmt.Errorf("parsing GCS object: %w", err)
		}

		beforeSessionCount := len(gcsDoc.Sessions)

		gcsDoc.Promotions = localDoc.Promotions

		after, err := json.MarshalIndent(gcsDoc, "", "  ")
		if err != nil {
			return nil, fmt.Errorf("marshaling updated GCS object: %w", err)
		}

		afterSessionCount := len(gcsDoc.Sessions)

		if beforeSessionCount != afterSessionCount {
			return nil, fmt.Errorf("safety check failed: session count changed from %d to %d during promotions sync", beforeSessionCount, afterSessionCount)
		}

		return after, nil
	})

	if err != nil {
		return err
	}

	fmt.Printf("✓ Successfully synced promotions from %s to gs://%s/%s\n", localPath, bucket, objectName)
	return nil
}

func gcsPull(ctx context.Context, store gcs.ObjectStore, bucket string) error {
	objects, err := store.ListObjects(ctx, bucket, "")
	if err != nil {
		return err
	}
	count := 0
	for _, obj := range objects {
		if !strings.HasSuffix(obj, ".json") {
			continue
		}
		data, err := store.GetObject(ctx, bucket, obj)
		if err != nil {
			return fmt.Errorf("downloading gs://%s/%s: %w", bucket, obj, err)
		}

		var targets []string
		switch {
		case obj == "data/groups/ribonclock/schedule.json":
			targets = append(targets, obj, "data/generated/schedule.json", filepath.Join("apps/web/public", obj))
		case obj == "data/groups.json":
			targets = append(targets, "data/groups.json")
		case strings.HasPrefix(obj, "data/groups/") || strings.HasPrefix(obj, "data/events/"):
			targets = append(targets, obj, filepath.Join("apps/web/public", obj))
		}

		for _, t := range targets {
			if err := os.MkdirAll(filepath.Dir(t), 0755); err != nil {
				return err
			}
			if err := os.WriteFile(t, data, 0644); err != nil {
				return fmt.Errorf("writing %s: %w", t, err)
			}
			fmt.Printf("  ↓ gs://%s/%s -> %s\n", bucket, obj, t)
		}
		count++
	}

	if _, err := os.Stat("data/generated/schedule.json"); err == nil {
		_, _ = schedule.Sync("data/generated/schedule.json", schedule.DefaultSyncTargets("")...)
	}
	fmt.Printf("✓ Pulled %d object(s) from gs://%s\n", count, bucket)
	return nil
}
