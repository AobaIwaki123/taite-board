package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/AobaIwaki123/taite-board/internal/gcs"
	"github.com/AobaIwaki123/taite-board/internal/groups"
	"github.com/AobaIwaki123/taite-board/internal/schedule"
	"github.com/AobaIwaki123/taite-board/internal/source/timetree"
	"github.com/AobaIwaki123/taite-board/internal/timetreesync"
)

func runAddGroup(args []string) {
	fs := flag.NewFlagSet("add-group", flag.ExitOnError)
	id := fs.String("id", "", "Group ID / DNS subdomain (e.g. mygroup)")
	name := fs.String("name", "", "Display name (e.g. マイグループ)")
	tt := fs.String("timetree", "", "Optional TimeTree calendar ID or URL")
	rootDir := fs.String("root", ".", "Repository root directory")
	bucket := fs.String("bucket", envOrDefault("GCS_DATA_BUCKET", "taite-board-data"), "GCS data bucket")
	months := fs.Int("months", 3, "TimeTree sync months when --sync is set")
	pushGCS := fs.Bool("gcs", false, "Upload groups.json and initial schedule.json to GCS")
	syncNow := fs.Bool("sync", false, "Run immediate TimeTree sync to GCS when timetree ID/URL is given")
	renderD2 := fs.Bool("render-d2", true, "Run scripts/gen-d2.mjs --render after scaffolding")
	_ = fs.Parse(args)

	if strings.TrimSpace(*id) == "" || strings.TrimSpace(*name) == "" {
		fmt.Fprintln(os.Stderr, "Usage: taite add-group --id <id> --name <name> [--timetree <id-or-url>] [--gcs] [--sync]")
		os.Exit(2)
	}

	res, err := groups.ScaffoldTenant(groups.ScaffoldOptions{
		RootDir:  *rootDir,
		ID:       *id,
		Name:     *name,
		TimeTree: *tt,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "add-group failed: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("Scaffolded group %q (%s)\n", res.Entry.ID, res.Entry.Name)
	if res.Entry.TimeTreeID != "" {
		fmt.Printf("  TimeTree Calendar ID: %s\n", res.Entry.TimeTreeID)
	}
	for _, f := range res.Modified {
		fmt.Printf("  updated %s\n", f)
	}

	if *renderD2 {
		cmd := exec.Command("node", "scripts/gen-d2.mjs", "--render")
		cmd.Dir = *rootDir
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "warning: gen-d2.mjs --render failed: %v\n", err)
		}
	}

	if *pushGCS || (*syncNow && res.Entry.TimeTreeID != "") {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		store, err := gcs.NewClientFromEnvOrMetadata(ctx)
		if err != nil {
			fmt.Fprintf(os.Stderr, "GCS init failed: %v\n", err)
			os.Exit(1)
		}
		if _, err := groups.UpsertGCS(ctx, store, *bucket, groups.DefaultRegistryPath, groups.DefaultRegistryPath, res.Entry); err != nil {
			fmt.Fprintf(os.Stderr, "GCS groups.json upsert failed: %v\n", err)
			os.Exit(1)
		}
		if schedBytes, rerr := os.ReadFile(res.SchedulePath); rerr == nil {
			if serr := seedInitialGroupObjects(ctx, store, *bucket, res.Entry.ID, res.Entry.DataPath, schedBytes, time.Now()); serr != nil {
				fmt.Fprintf(os.Stderr, "GCS initial group objects upload failed: %v\n", serr)
				os.Exit(1)
			}
		}
		fmt.Printf("  synced registry to gs://%s/%s\n", *bucket, groups.DefaultRegistryPath)

		if *syncNow && res.Entry.TimeTreeID != "" {
			now := time.Now().In(time.FixedZone("JST", 9*60*60))
			from := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
			until := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, *months, 0)
			summary, runErr := timetreesync.Run(ctx, timetreesync.Options{
				Source:             timetree.NewClient(20 * time.Second),
				Store:              store,
				Bucket:             *bucket,
				Targets:            []timetreesync.Target{{ID: res.Entry.ID, CalendarID: res.Entry.TimeTreeID}},
				From:               from,
				Until:              until,
				ImageFingerprinter: schedule.NewHTTPImageFingerprinter(10 * time.Second),
			})
			if runErr != nil {
				fmt.Fprintf(os.Stderr, "TimeTree sync failed: %v\n", runErr)
				os.Exit(1)
			}
			for _, r := range summary.Results {
				fmt.Printf("  timetree-sync %s: fetched=%d changed=%d written=%v\n", r.Group, r.Fetched, r.Changed, r.Written)
			}
		}
	}
}

func runSyncGroups(args []string) {
	fs := flag.NewFlagSet("sync-groups", flag.ExitOnError)
	groupsFile := fs.String("groups-file", groups.DefaultRegistryPath, "Path to local groups.json")
	bucket := fs.String("bucket", envOrDefault("GCS_DATA_BUCKET", "taite-board-data"), "GCS data bucket")
	id := fs.String("id", "", "Optional group ID to update in GCS (with --name/--timetree)")
	name := fs.String("name", "", "Optional updated display name")
	tt := fs.String("timetree", "", "Optional TimeTree calendar ID or URL to set")
	_ = fs.Parse(args)

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	store, err := gcs.NewClientFromEnvOrMetadata(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "GCS init failed: %v\n", err)
		os.Exit(1)
	}

	if strings.TrimSpace(*id) != "" {
		cleanID, err := groups.ValidateGroupID(*id)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%v\n", err)
			os.Exit(1)
		}
		reg, err := groups.Load(ctx, store, *bucket, groups.DefaultRegistryPath, *groupsFile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "load groups failed: %v\n", err)
			os.Exit(1)
		}
		entry, ok := reg.Groups[cleanID]
		if !ok {
			if strings.TrimSpace(*name) == "" {
				fmt.Fprintf(os.Stderr, "group %q not found; --name required to create\n", cleanID)
				os.Exit(1)
			}
			entry = groups.DefaultEntry(cleanID, *name, "")
		} else if strings.TrimSpace(*name) != "" {
			entry.Name = strings.TrimSpace(*name)
		}
		if strings.TrimSpace(*tt) != "" {
			calID, err := groups.ParseOptionalTimeTree(*tt)
			if err != nil {
				fmt.Fprintf(os.Stderr, "%v\n", err)
				os.Exit(1)
			}
			entry.TimeTreeID = calID
		}
		if _, err := groups.UpsertGCS(ctx, store, *bucket, groups.DefaultRegistryPath, *groupsFile, entry); err != nil {
			fmt.Fprintf(os.Stderr, "upsert GCS failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Updated group %q in gs://%s/%s (timetree_id=%q)\n", entry.ID, *bucket, groups.DefaultRegistryPath, entry.TimeTreeID)
		return
	}

	reg, err := groups.LoadFile(*groupsFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read %s failed: %v\n", *groupsFile, err)
		os.Exit(1)
	}
	for _, entry := range reg.Groups {
		if _, err := groups.UpsertGCS(ctx, store, *bucket, groups.DefaultRegistryPath, *groupsFile, entry); err != nil {
			fmt.Fprintf(os.Stderr, "upsert GCS failed for %s: %v\n", entry.ID, err)
			os.Exit(1)
		}
	}
	fmt.Printf("Synced %d groups from %s to gs://%s/%s\n", len(reg.Groups), *groupsFile, *bucket, groups.DefaultRegistryPath)
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func seedInitialGroupObjects(
	ctx context.Context,
	store gcs.ObjectStore,
	bucket, groupID, scheduleObjectPath string,
	schedBytes []byte,
	now time.Time,
) error {
	jst := time.FixedZone("Asia/Tokyo", 9*60*60)
	promoDoc := struct {
		SchemaVersion int      `json:"schema_version"`
		GroupID       string   `json:"group_id"`
		UpdatedAt     string   `json:"updated_at"`
		Promotions    []string `json:"promotions"`
	}{
		SchemaVersion: 1,
		GroupID:       groupID,
		UpdatedAt:     now.In(jst).Format(time.RFC3339),
		Promotions:    []string{},
	}
	promoBytes, err := json.MarshalIndent(promoDoc, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling initial promotions.json: %w", err)
	}
	promoBytes = append(promoBytes, '\n')

	targets := []struct {
		objectPath string
		data       []byte
	}{
		{objectPath: scheduleObjectPath, data: schedBytes},
		{objectPath: fmt.Sprintf("data/groups/%s/promotions.json", groupID), data: promoBytes},
	}

	vs, isVersioned := store.(gcs.VersionedStore)
	for _, t := range targets {
		if isVersioned {
			err := vs.PutObjectIfGeneration(ctx, bucket, t.objectPath, "application/json; charset=utf-8", "no-cache, max-age=0", t.data, "0")
			if err != nil && !errors.Is(err, gcs.ErrGenerationMismatch) {
				return fmt.Errorf("creating gs://%s/%s: %w", bucket, t.objectPath, err)
			}
			continue
		}
		if _, gerr := store.GetObject(ctx, bucket, t.objectPath); gerr == nil {
			continue
		}
		if perr := store.PutObject(ctx, bucket, t.objectPath, "application/json; charset=utf-8", "no-cache, max-age=0", t.data); perr != nil {
			return fmt.Errorf("uploading gs://%s/%s: %w", bucket, t.objectPath, perr)
		}
	}
	return nil
}
