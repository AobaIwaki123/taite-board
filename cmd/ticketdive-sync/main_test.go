package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/AobaIwaki123/taite-board/internal/groups"
	"github.com/AobaIwaki123/taite-board/internal/ticketdivesync"
)

func TestTargetsFromRegistryAndShouldNotify(t *testing.T) {
	alpha := groups.DefaultEntry("alpha", "アルファ星", "alpha_tt")
	alpha.TicketDiveID = "J3RPVcLyTmMvWcXgs7dd"
	beta := groups.DefaultEntry("beta", "ベータ", "beta_tt")
	reg := groups.Registry{
		Groups: map[string]groups.Entry{
			"alpha": alpha,
			"beta":  beta,
		},
	}
	targets, err := targetsFromRegistry(reg, "all")
	if err != nil || len(targets) != 1 || targets[0].ID != "alpha" || targets[0].Entry.TicketDiveID != "J3RPVcLyTmMvWcXgs7dd" {
		t.Fatalf("unexpected targets: %+v, err=%v", targets, err)
	}

	if shouldNotify(ticketdivesync.Summary{Results: []ticketdivesync.GroupResult{{Group: "alpha", Fetched: 4}}}, nil) {
		t.Fatalf("no-op sync without conflicts or errors should not notify Discord")
	}
	if !shouldNotify(ticketdivesync.Summary{Results: []ticketdivesync.GroupResult{{Group: "alpha", Fetched: 4, Changed: 1, Written: true}}}, nil) {
		t.Fatalf("written sync should notify Discord")
	}

	msg := formatSummaryWithRegistry(ticketdivesync.Summary{Results: []ticketdivesync.GroupResult{
		{Group: "alpha", Fetched: 4, Changed: 1, Written: true, Conflicts: []string{"ev1: conflict"}},
	}}, errors.New("partial failure"), reg)
	for _, want := range []string{"TicketDive (lumidive) 同期 一部失敗", "アルファ星: 取得4件・更新1件・保留1件", "保留: ev1: conflict"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("missing %q in %q", want, msg)
		}
	}
}
