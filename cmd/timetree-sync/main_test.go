package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/AobaIwaki123/taite-board/internal/groups"
	"github.com/AobaIwaki123/taite-board/internal/timetreesync"
)

func TestFormatSummaryReportsOnlyActualWrites(t *testing.T) {
	s := timetreesync.Summary{Results: []timetreesync.GroupResult{
		{Group: "ribonclock", Fetched: 12, Changed: 3, Written: true, Conflicts: []string{"ambiguous"}},
		{Group: "dollykiss", Fetched: 8, Changed: 2, Error: "write failed"},
	}}
	got := formatSummary(s, errors.New("failed"))
	for _, want := range []string{"一部失敗", "リボンクロック: 取得12件・更新3件・保留1件", "Dolly Kiss: 取得8件・更新0件・保留0件・未反映2件・失敗"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
}

func TestTargetsFromRegistryAndDynamicDisplayName(t *testing.T) {
	reg := groups.Registry{
		Groups: map[string]groups.Entry{
			"alpha": groups.DefaultEntry("alpha", "アルファ星", "alpha_cal"),
			"beta":  groups.DefaultEntry("beta", "ベータ", ""),
		},
	}
	targets, err := targetsFromRegistry(reg, "all")
	if err != nil || len(targets) != 1 || targets[0].ID != "alpha" || targets[0].CalendarID != "alpha_cal" {
		t.Fatalf("unexpected targets: %+v, err=%v", targets, err)
	}
	summary := timetreesync.Summary{Results: []timetreesync.GroupResult{{Group: "alpha", Fetched: 4, Changed: 1, Written: true}}}
	msg := formatSummaryWithRegistry(summary, nil, reg)
	if !strings.Contains(msg, "アルファ星: 取得4件・更新1件・保留0件") {
		t.Fatalf("expected dynamic display name in summary, got %q", msg)
	}
}

func TestFormatSummaryIncludesAndTruncatesConflictDetails(t *testing.T) {
	s := timetreesync.Summary{Results: []timetreesync.GroupResult{
		{
			Group:   "dollykiss",
			Fetched: 10,
			Conflicts: []string{
				"ev1: conflict 1",
				"ev2: conflict 2",
				"ev3: conflict 3",
				"ev4: conflict 4",
				"ev5: conflict 5",
				"ev6: conflict 6",
			},
		},
	}}
	got := formatSummary(s, nil)
	for _, want := range []string{"保留6件", "保留: ev1: conflict 1", "保留: ev5: conflict 5", "ほか 1 件"} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected %q in %q", want, got)
		}
	}
	if strings.Contains(got, "ev6: conflict 6") {
		t.Fatalf("expected 6th conflict truncated, got %q", got)
	}
}
