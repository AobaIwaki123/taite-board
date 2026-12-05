package resolve

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestResolve_GoldenCases(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("testdata", "cases", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Fatal("expected at least one golden fixture under testdata/cases/*.json")
	}

	r, err := NewResolver("")
	if err != nil {
		t.Fatal(err)
	}

	for _, path := range paths {
		path := path
		t.Run(filepath.Base(path), func(t *testing.T) {
			rawBytes, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var tc GoldenCase
			if err := json.Unmarshal(rawBytes, &tc); err != nil {
				t.Fatalf("parse fixture %s: %v", path, err)
			}

			var opts []ResolveOption
			if strings.TrimSpace(tc.FetchedAt) != "" {
				if refTime, perr := time.Parse(time.RFC3339, tc.FetchedAt); perr == nil {
					opts = append(opts, WithReferenceTime(refTime))
				}
			}

			gotList, _, _ := r.ResolveMulti(tc.Text, tc.Images, opts...)
			if len(gotList) != len(tc.Expected) {
				t.Fatalf("candidate count mismatch: got %d, want %d (%+v)", len(gotList), len(tc.Expected), gotList)
			}

			for i, want := range tc.Expected {
				got := gotList[i]
				if want.Title != "" && got.Title != want.Title {
					t.Errorf("[%d] Title = %q, want %q", i, got.Title, want.Title)
				}
				if want.Verify.AssertEmptyTitle && got.Title != "" {
					t.Errorf("[%d] Title = %q, expected empty (assert_empty_title)", i, got.Title)
				}
				if want.Verify.AssertIsPatch && !got.IsPatch {
					t.Errorf("[%d] IsPatch = false, want true (assert_is_patch)", i)
				}
				if want.Date != "" && got.Date != want.Date {
					t.Errorf("[%d] Date = %q, want %q", i, got.Date, want.Date)
				}
				if want.VenueRaw != "" && got.VenueRaw != want.VenueRaw {
					t.Errorf("[%d] VenueRaw = %q, want %q", i, got.VenueRaw, want.VenueRaw)
				}
				if want.LiveStartRaw != "" && got.LiveStartRaw != want.LiveStartRaw {
					t.Errorf("[%d] LiveStartRaw = %q, want %q", i, got.LiveStartRaw, want.LiveStartRaw)
				}
				if want.LiveEndRaw != "" && got.LiveEndRaw != want.LiveEndRaw {
					t.Errorf("[%d] LiveEndRaw = %q, want %q", i, got.LiveEndRaw, want.LiveEndRaw)
				}
				if want.Verify.AssertEmptyLiveEnd && got.LiveEndRaw != "" {
					t.Errorf("[%d] LiveEndRaw = %q, expected empty (assert_empty_live_end)", i, got.LiveEndRaw)
				}
				if want.BenefitStartRaw != "" && got.BenefitStartRaw != want.BenefitStartRaw {
					t.Errorf("[%d] BenefitStartRaw = %q, want %q", i, got.BenefitStartRaw, want.BenefitStartRaw)
				}
				if want.BenefitEndRaw != "" && got.BenefitEndRaw != want.BenefitEndRaw {
					t.Errorf("[%d] BenefitEndRaw = %q, want %q", i, got.BenefitEndRaw, want.BenefitEndRaw)
				}
				if want.Verify.AssertEmptyBenefitEnd && got.BenefitEndRaw != "" {
					t.Errorf("[%d] BenefitEndRaw = %q, expected empty (assert_empty_benefit_end)", i, got.BenefitEndRaw)
				}
				if want.BenefitBoothRaw != "" && got.BenefitBoothRaw != want.BenefitBoothRaw {
					t.Errorf("[%d] BenefitBoothRaw = %q, want %q", i, got.BenefitBoothRaw, want.BenefitBoothRaw)
				}
				if want.AdmissionBonus != "" && got.AdmissionBonus != want.AdmissionBonus {
					t.Errorf("[%d] AdmissionBonus = %q, want %q", i, got.AdmissionBonus, want.AdmissionBonus)
				}
				if want.TicketURL != "" && got.TicketURL != want.TicketURL {
					t.Errorf("[%d] TicketURL = %q, want %q", i, got.TicketURL, want.TicketURL)
				}
				if want.PhotoAllowed != nil {
					if got.PhotoAllowed == nil || *got.PhotoAllowed != *want.PhotoAllowed {
						t.Errorf("[%d] PhotoAllowed = %v, want %v", i, got.PhotoAllowed, *want.PhotoAllowed)
					}
				}
				if want.PhotoSong != "" && got.PhotoSong != want.PhotoSong {
					t.Errorf("[%d] PhotoSong = %q, want %q", i, got.PhotoSong, want.PhotoSong)
				}
				if want.PhotoSongNumber > 0 && got.PhotoSongNumber != want.PhotoSongNumber {
					t.Errorf("[%d] PhotoSongNumber = %d, want %d", i, got.PhotoSongNumber, want.PhotoSongNumber)
				}
				if want.PhotoDevice != "" && got.PhotoDevice != want.PhotoDevice {
					t.Errorf("[%d] PhotoDevice = %q, want %q", i, got.PhotoDevice, want.PhotoDevice)
				}
				if want.EventStatus != "" && got.EventStatus != want.EventStatus {
					t.Errorf("[%d] EventStatus = %q, want %q", i, got.EventStatus, want.EventStatus)
				}
				if len(want.ImageIndices) > 0 && !reflect.DeepEqual(got.ImageIndices, want.ImageIndices) {
					t.Errorf("[%d] ImageIndices = %v, want %v", i, got.ImageIndices, want.ImageIndices)
				}
				for _, substr := range want.SpecialNotesSub {
					if !strings.Contains(got.SpecialNotes, substr) {
						t.Errorf("[%d] SpecialNotes = %q missing expected substring %q", i, got.SpecialNotes, substr)
					}
				}
				for _, substr := range want.SpecialNotesNot {
					if strings.Contains(got.SpecialNotes, substr) {
						t.Errorf("[%d] SpecialNotes = %q must not contain %q", i, got.SpecialNotes, substr)
					}
				}
			}
		})
	}
}
