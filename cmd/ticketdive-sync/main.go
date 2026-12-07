package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/AobaIwaki123/taite-board/internal/gcs"
	"github.com/AobaIwaki123/taite-board/internal/groups"
	"github.com/AobaIwaki123/taite-board/internal/monitor"
	"github.com/AobaIwaki123/taite-board/internal/resolve"
	"github.com/AobaIwaki123/taite-board/internal/schedule"
	"github.com/AobaIwaki123/taite-board/internal/source/ticketdive"
	"github.com/AobaIwaki123/taite-board/internal/ticketdivesync"
)

func main() {
	groupsFile := flag.String("groups-file", groups.DefaultRegistryPath, "group configuration JSON")
	group := flag.String("group", "all", "group ID or all")
	bucket := flag.String("bucket", envOr("GCS_DATA_BUCKET", "taite-board-data"), "GCS data bucket")
	months := flag.Int("months", 3, "number of months to sync, including current month")
	dryRun := flag.Bool("dry-run", false, "report changes without writing")
	flag.Parse()

	webhook := strings.TrimSpace(os.Getenv("DISCORD_WEBHOOK_URL"))
	fail := func(err error) {
		fmt.Fprintln(os.Stderr, err)
		if !*dryRun {
			notify(webhook, "TicketDive 同期に失敗しました。詳細は実行ログを確認してください。")
		}
	}
	if *months < 1 || *months > 12 {
		fail(fmt.Errorf("months must be between 1 and 12"))
		os.Exit(2)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	store, err := gcs.NewClientFromEnvOrMetadata(ctx)
	if err != nil {
		fail(err)
		os.Exit(1)
	}
	reg, err := groups.Load(ctx, store, *bucket, groups.DefaultRegistryPath, *groupsFile)
	if err != nil {
		fail(err)
		os.Exit(1)
	}
	targets, err := targetsFromRegistry(reg, *group)
	if err != nil {
		fail(err)
		os.Exit(1)
	}
	resolver, err := resolve.NewResolver("")
	if err != nil {
		fail(err)
		os.Exit(1)
	}

	now := time.Now().In(time.FixedZone("JST", 9*60*60))
	from := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	until := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, *months, 0)

	summary, runErr := ticketdivesync.Run(ctx, ticketdivesync.Options{
		Source:             ticketdive.NewClient(20 * time.Second),
		Store:              store,
		Resolver:           resolver,
		Bucket:             *bucket,
		Targets:            targets,
		From:               from,
		Until:              until,
		DryRun:             *dryRun,
		ImageFingerprinter: schedule.NewHTTPImageFingerprinter(10 * time.Second),
	})
	_ = json.NewEncoder(os.Stdout).Encode(summary)

	if !*dryRun && shouldNotify(summary, runErr) {
		notify(webhook, formatSummaryWithRegistry(summary, runErr, reg))
	}
	if runErr != nil {
		fmt.Fprintln(os.Stderr, runErr)
		os.Exit(1)
	}
}

func shouldNotify(summary ticketdivesync.Summary, runErr error) bool {
	if runErr != nil {
		return true
	}
	for _, r := range summary.Results {
		if r.Written || len(r.Conflicts) > 0 || r.Error != "" {
			return true
		}
	}
	return false
}

func notify(webhook, text string) {
	if webhook == "" {
		fmt.Fprintln(os.Stderr, "Discord notification is not configured")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := monitor.SendDiscordWebhook(ctx, nil, webhook, text); err != nil {
		fmt.Fprintln(os.Stderr, "Discord notification failed")
	}
}

func formatSummaryWithRegistry(summary ticketdivesync.Summary, runErr error, reg groups.Registry) string {
	status := "完了"
	if runErr != nil {
		status = "一部失敗"
	}
	lines := []string{"TicketDive (lumidive) 同期 " + status}
	for _, result := range summary.Results {
		name := groups.DisplayName(reg, result.Group)
		updated, pending := 0, result.Changed
		if result.Written {
			updated, pending = result.Changed, 0
		}
		line := fmt.Sprintf("%s: 取得%d件・更新%d件・保留%d件", name, result.Fetched, updated, len(result.Conflicts))
		if pending > 0 {
			line += fmt.Sprintf("・未反映%d件", pending)
		}
		if result.Error != "" {
			line += "・失敗（実行ログを参照）"
		}
		lines = append(lines, line)
		if len(result.Conflicts) > 0 {
			const maxConflictLines = 5
			limit := len(result.Conflicts)
			if limit > maxConflictLines {
				limit = maxConflictLines
			}
			for _, c := range result.Conflicts[:limit] {
				lines = append(lines, "  - 保留: "+c)
			}
			if len(result.Conflicts) > limit {
				lines = append(lines, fmt.Sprintf("  - ...ほか %d 件", len(result.Conflicts)-limit))
			}
		}
	}
	return strings.Join(lines, "\n")
}

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func targetsFromRegistry(reg groups.Registry, requested string) ([]ticketdivesync.Target, error) {
	var targets []ticketdivesync.Target
	for id, group := range reg.Groups {
		if requested != "all" && requested != id {
			continue
		}
		if group.ID != "" && group.ID != id {
			return nil, fmt.Errorf("group ID mismatch for %s", id)
		}
		if tdID := strings.TrimSpace(group.TicketDiveID); tdID != "" {
			group.TicketDiveID = tdID
			targets = append(targets, ticketdivesync.Target{ID: id, Entry: group})
		}
	}
	sort.Slice(targets, func(i, j int) bool { return targets[i].ID < targets[j].ID })
	if len(targets) == 0 {
		return nil, fmt.Errorf("no configured TicketDive artists for %s", requested)
	}
	return targets, nil
}
