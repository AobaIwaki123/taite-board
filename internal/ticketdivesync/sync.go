package ticketdivesync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/AobaIwaki123/taite-board/internal/gcs"
	"github.com/AobaIwaki123/taite-board/internal/groups"
	"github.com/AobaIwaki123/taite-board/internal/resolve"
	"github.com/AobaIwaki123/taite-board/internal/schedule"
	"github.com/AobaIwaki123/taite-board/internal/source/ticketdive"
	"github.com/AobaIwaki123/taite-board/internal/validate"
)

// ArtistSource abstracts lumidive artist and event lookups for testing and sync execution.
type ArtistSource interface {
	GetArtist(ctx context.Context, artistIDOrURL string) (ticketdive.ArtistDetail, error)
	GetEvent(ctx context.Context, eventIDOrSlug string) (ticketdive.Event, error)
}

// VersionedStore provides optimistic-CAS schedule storage operations.
type VersionedStore interface {
	GetObjectVersion(context.Context, string, string) ([]byte, string, error)
	PutObjectIfGeneration(context.Context, string, string, string, string, []byte, string) error
}

// Target identifies a group whose TicketDive artist events should be synchronized.
type Target struct {
	ID    string
	Entry groups.Entry
}

// Options configures a ticketdivesync execution run.
type Options struct {
	Source             ArtistSource
	Store              VersionedStore
	Resolver           *resolve.Resolver
	Bucket             string
	Targets            []Target
	From, Until        time.Time // inclusive start, exclusive end (date comparison in JST)
	DryRun             bool
	ImageFingerprinter schedule.ImageFingerprinter
}

// GroupResult summarizes sync outcomes for a single group tenant.
type GroupResult struct {
	Group     string   `json:"group"`
	Fetched   int      `json:"fetched"`
	Processed int      `json:"processed"`
	Changed   int      `json:"changed"`
	Conflicts []string `json:"conflicts,omitempty"`
	Warnings  []string `json:"warnings,omitempty"`
	Written   bool     `json:"written"`
	Error     string   `json:"error,omitempty"`
}

// Summary aggregates TicketDive synchronization results across targets.
type Summary struct {
	StartedAt   string        `json:"started_at"`
	CompletedAt string        `json:"completed_at"`
	Results     []GroupResult `json:"results"`
}

// Run fetches upcoming TicketDive artist events and writes low-priority
// additions/gap-fills to each target group's GCS schedule using CAS locking.
func Run(ctx context.Context, opts Options) (Summary, error) {
	summary := Summary{StartedAt: time.Now().UTC().Format(time.RFC3339)}
	if opts.Source == nil || opts.Store == nil || opts.Bucket == "" || len(opts.Targets) == 0 || !opts.From.Before(opts.Until) {
		return summary, errors.New("source, store, bucket, targets and a valid date range are required")
	}
	resolver := opts.Resolver
	if resolver == nil {
		r, err := resolve.NewResolver("")
		if err != nil {
			return summary, fmt.Errorf("init resolver: %w", err)
		}
		resolver = r
	}

	failed := false
	for _, target := range opts.Targets {
		r := GroupResult{Group: target.ID}
		artist, err := opts.Source.GetArtist(ctx, target.Entry.TicketDiveID)
		if err == nil {
			r.Fetched = len(artist.Events)
			err = syncGroup(ctx, opts, resolver, target, artist.Events, &r)
		}
		if err != nil {
			r.Error = err.Error()
			failed = true
		}
		summary.Results = append(summary.Results, r)
	}
	summary.CompletedAt = time.Now().UTC().Format(time.RFC3339)
	if failed {
		return summary, errors.New("one or more ticketdive artist syncs failed")
	}
	return summary, nil
}

func syncGroup(ctx context.Context, opts Options, resolver *resolve.Resolver, target Target, events []ticketdive.ArtistEvent, result *GroupResult) error {
	object := fmt.Sprintf("data/groups/%s/schedule.json", target.ID)

	// Fetch event details once before GCS CAS retry loop so network calls aren't repeated on CAS contention.
	sorted := append([]ticketdive.ArtistEvent(nil), events...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].StartAt < sorted[j].StartAt })

	detailsByKey := make(map[string]*ticketdive.Event)
	for _, ev := range sorted {
		dateStr, ok := parseEventJSTDate(ev.StartAt)
		if !ok {
			continue
		}
		d, err := time.Parse("2006-01-02", dateStr)
		if err != nil || d.Before(opts.From) || !d.Before(opts.Until) {
			continue
		}
		lookupKey := nonEmpty(ev.Slug, ev.ID)
		if lookupKey == "" {
			continue
		}
		detail, err := opts.Source.GetEvent(ctx, lookupKey)
		if err != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("%s: detail fetch degraded (%v)", lookupKey, err))
			continue
		}
		dCopy := detail
		detailsByKey[lookupKey] = &dCopy
	}

	for attempt := 0; attempt < 3; attempt++ {
		before, generation, err := opts.Store.GetObjectVersion(ctx, opts.Bucket, object)
		if err != nil {
			return fmt.Errorf("read %s: %w", object, err)
		}
		updated := before
		result.Processed, result.Changed, result.Conflicts = 0, 0, nil

		seen := make(map[string]bool)
		for _, ev := range sorted {
			slugKey := nonEmpty(ev.Slug, ev.ID)
			if slugKey == "" {
				result.Conflicts = append(result.Conflicts, "missing event ID/slug")
				continue
			}
			if seen[slugKey] {
				continue
			}
			seen[slugKey] = true

			detail := detailsByKey[slugKey]
			add, err := Extract(target.Entry, ev, detail, resolver)
			if err != nil {
				result.Conflicts = append(result.Conflicts, fmt.Sprintf("%s: %v", slugKey, err))
				continue
			}
			d, err := time.Parse("2006-01-02", add.Date)
			if err != nil || d.Before(opts.From) || !d.Before(opts.Until) {
				continue
			}

			targetID, err := existingTicketDiveTarget(updated, nonEmpty(ev.Slug, slugKey), ev.ID, add.Date, add.VenueCanonicalID, opts.From.Format("2006-01-02"))
			if err != nil {
				result.Conflicts = append(result.Conflicts, fmt.Sprintf("%s: %v", slugKey, err))
				continue
			}
			add.TargetSessionID = targetID

			candidate, id, err := schedule.ApplyAddSession(updated, add)
			if err == nil {
				candidate, err = preserveRootFields(updated, candidate)
			}
			if err == nil && opts.ImageFingerprinter != nil {
				candidate, _, err = schedule.VisualDedupeSessionByIDBytes(ctx, candidate, id, opts.ImageFingerprinter)
			}
			if err == nil {
				report, validateErr := validate.ValidateBytes(candidate)
				if validateErr != nil {
					err = validateErr
				} else if !report.IsValid {
					err = fmt.Errorf("invalid schedule: %v", report.Errors)
				}
			}
			if err != nil {
				result.Conflicts = append(result.Conflicts, fmt.Sprintf("%s: %v", slugKey, err))
				continue
			}
			changed, err := sessionsChanged(updated, candidate)
			if err != nil {
				return err
			}
			if changed {
				result.Changed++
			}
			updated = candidate
			result.Processed++
		}

		changed, err := sessionsChanged(before, updated)
		if err != nil {
			return err
		}
		if opts.DryRun || !changed {
			return nil
		}
		err = opts.Store.PutObjectIfGeneration(ctx, opts.Bucket, object, "application/json; charset=utf-8", "no-cache, max-age=0", updated, generation)
		if errors.Is(err, gcs.ErrGenerationMismatch) {
			continue
		}
		if err != nil {
			return fmt.Errorf("write %s: %w", object, err)
		}
		result.Written = true
		return nil
	}
	return errors.New("schedule changed during all retry attempts")
}

func parseEventJSTDate(raw string) (string, bool) {
	t, err := parseTimestamp(strings.TrimSpace(raw))
	if err != nil {
		return "", false
	}
	return t.In(jstZone).Format("2006-01-02"), true
}

func existingTicketDiveTarget(data []byte, slug, rawID, date, venueCanonicalID, fromDate string) (string, error) {
	var doc struct {
		Sessions []struct {
			ID     string `json:"id"`
			Date   string `json:"date"`
			Title  string `json:"title"`
			Venue  struct {
				CanonicalID string `json:"canonical_id"`
				Name        string `json:"name"`
			} `json:"venue"`
			Ticket struct {
				URL string `json:"url"`
			} `json:"ticket"`
			Refs []struct {
				Type     string `json:"type"`
				SourceID string `json:"source_id"`
				URL      string `json:"url"`
			} `json:"source_refs"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return "", err
	}

	var matchedID string
	var matchedDate string
	var sameDatePlaceholders []struct {
		id               string
		venueCanonicalID string
		venueName        string
	}
	sameDateTotal := 0

	for _, s := range doc.Sessions {
		if s.Date == date {
			sameDateTotal++
			if isPlaceholderSessionTitle(s.Title) {
				sameDatePlaceholders = append(sameDatePlaceholders, struct {
					id               string
					venueCanonicalID string
					venueName        string
				}{s.ID, s.Venue.CanonicalID, s.Venue.Name})
			}
		}

		// Do not let archived sessions outside the active sync window hijack future events by reused slug.
		inWindow := fromDate == "" || s.Date >= fromDate
		matched := false
		for _, ref := range s.Refs {
			if ref.Type == "ticketdive_event" && ((slug != "" && ref.SourceID == slug) || (rawID != "" && ref.SourceID == rawID)) && inWindow {
				matched = true
				break
			}
			if inWindow {
				if refSlug, ok := ticketdive.ExtractEventID(ref.URL); ok && slug != "" && refSlug == slug {
					matched = true
					break
				}
			}
		}
		if !matched && inWindow && s.Ticket.URL != "" {
			if ticketSlug, ok := ticketdive.ExtractEventID(s.Ticket.URL); ok && slug != "" && ticketSlug == slug {
				matched = true
			}
		}
		if !matched {
			continue
		}
		if matchedID != "" && matchedID != s.ID {
			return "", errors.New("ticketdive event matches multiple sessions")
		}
		matchedID = s.ID
		matchedDate = s.Date
	}

	if matchedID != "" {
		if matchedDate != date {
			return "", fmt.Errorf("ticketdive event date changed from %s to %s", matchedDate, date)
		}
		return matchedID, nil
	}

	// Safely fill a single placeholder session on the exact date when venue is compatible or still 未定.
	if sameDateTotal == 1 && len(sameDatePlaceholders) == 1 {
		p := sameDatePlaceholders[0]
		if p.venueCanonicalID == "" || p.venueCanonicalID == "venue:未定" || p.venueName == "" || p.venueName == "未定" || p.venueCanonicalID == venueCanonicalID {
			return p.id, nil
		}
	}
	return "", nil
}

func isPlaceholderSessionTitle(title string) bool {
	t := strings.TrimSpace(title)
	return t == "" || t == "未定" || strings.HasPrefix(t, "ライブ出演 (") || strings.HasPrefix(t, "ライブ@") || strings.HasPrefix(t, "ライブ @") || strings.HasPrefix(t, "ライブ予定")
}

func preserveRootFields(before, after []byte) ([]byte, error) {
	var original, changed map[string]json.RawMessage
	if err := json.Unmarshal(before, &original); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(after, &changed); err != nil {
		return nil, err
	}
	original["sessions"] = changed["sessions"]
	original["generated_at"] = changed["generated_at"]
	return json.MarshalIndent(original, "", "  ")
}

func sessionsChanged(a, b []byte) (bool, error) {
	var left, right map[string]interface{}
	if err := json.Unmarshal(a, &left); err != nil {
		return false, err
	}
	if err := json.Unmarshal(b, &right); err != nil {
		return false, err
	}
	delete(left, "generated_at")
	delete(right, "generated_at")
	return !reflect.DeepEqual(left, right), nil
}
