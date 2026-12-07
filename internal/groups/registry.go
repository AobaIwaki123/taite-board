// Package groups provides unified group registry loading (GCS-first with local
// fallback), validation, CAS persistence, and minimal tenant scaffolding.
package groups

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/AobaIwaki123/taite-board/internal/gcs"
	"github.com/AobaIwaki123/taite-board/internal/source/ticketdive"
	"github.com/AobaIwaki123/taite-board/internal/source/timetree"
)

const (
	// DefaultRegistryPath is both the GCS object path and default local path for groups.json.
	DefaultRegistryPath = "data/groups.json"
)

var (
	groupIDRegex = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	reservedIDs  = map[string]bool{
		"all":           true,
		"taite":         true,
		"preview-taite": true,
		"rincent":       true,
		"sample":        true,
		"www":           true,
		"api":           true,
		"admin":         true,
	}
)

// Theme defines display color tokens for a group tenant.
type Theme struct {
	Primary string `json:"primary"`
	Accent  string `json:"accent"`
}

// Entry represents a single group entry in data/groups.json.
type Entry struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	ShortName    string   `json:"short_name"`
	XAccount     string   `json:"x_account"`
	XUserID      string   `json:"x_user_id,omitempty"`
	Aliases      []string `json:"aliases"`
	TimeTreeID   string   `json:"timetree_id"`
	TicketDiveID string   `json:"ticketdive_id,omitempty"`
	DataPath     string   `json:"data_path"`
	HeroImage    string   `json:"heroImage,omitempty"`
	Theme        Theme    `json:"theme"`
}

// Registry matches the data/groups.json schema.
type Registry struct {
	DefaultGroup string           `json:"default_group"`
	Groups       map[string]Entry `json:"groups"`
}

// ValidateGroupID verifies that rawID is a safe DNS subdomain label and not reserved.
func ValidateGroupID(rawID string) (string, error) {
	id := strings.ToLower(strings.TrimSpace(rawID))
	if !groupIDRegex.MatchString(id) {
		return "", fmt.Errorf("group id %q must match ^[a-z0-9][a-z0-9-]*[a-z0-9]$", rawID)
	}
	if reservedIDs[id] || strings.HasPrefix(id, "stg-") || strings.HasPrefix(id, "preview-") {
		return "", fmt.Errorf("group id %q is reserved", id)
	}
	return id, nil
}

// DefaultEntry builds a minimal Entry filling defaults for omitted optional fields.
func DefaultEntry(id, name, timeTreeID string) Entry {
	cleanID := strings.ToLower(strings.TrimSpace(id))
	cleanName := strings.TrimSpace(name)
	aliases := []string{cleanName, cleanID}
	if cleanName == cleanID {
		aliases = []string{cleanID}
	}
	return Entry{
		ID:         cleanID,
		Name:       cleanName,
		ShortName:  cleanName,
		XAccount:   "",
		Aliases:    aliases,
		TimeTreeID: strings.TrimSpace(timeTreeID),
		DataPath:   fmt.Sprintf("data/groups/%s/schedule.json", cleanID),
		HeroImage:  "",
		Theme:      Theme{Primary: "rose", Accent: "sky"},
	}
}

// ParseOptionalTimeTree extracts a TimeTree calendar ID if raw is non-empty.
func ParseOptionalTimeTree(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	return timetree.ParseCalendarID(trimmed)
}

// ParseOptionalTicketDive extracts a TicketDive artist ID/slug if raw is non-empty.
func ParseOptionalTicketDive(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	return ticketdive.ParseArtistID(trimmed)
}

// ParseRegistry unmarshals groups.json bytes safely.
func ParseRegistry(data []byte) (Registry, error) {
	var reg Registry
	if err := json.Unmarshal(data, &reg); err != nil {
		return Registry{}, err
	}
	if reg.Groups == nil {
		reg.Groups = make(map[string]Entry)
	}
	return reg, nil
}

// LoadFile reads groups.json from local disk.
func LoadFile(localPath string) (Registry, error) {
	if strings.TrimSpace(localPath) == "" {
		localPath = DefaultRegistryPath
	}
	data, err := os.ReadFile(localPath)
	if err != nil {
		return Registry{}, err
	}
	return ParseRegistry(data)
}

// Load reads groups.json from GCS first when available, falling back cleanly to localPath.
// Missing groups or blank metadata fields (such as a newly configured timetree_id) are
// backfilled from localPath without overwriting non-empty GCS entries.
func Load(ctx context.Context, store gcs.ObjectStore, bucket, objectPath, localPath string) (Registry, error) {
	if strings.TrimSpace(objectPath) == "" {
		objectPath = DefaultRegistryPath
	}
	if strings.TrimSpace(localPath) == "" {
		localPath = DefaultRegistryPath
	}
	if store != nil && strings.TrimSpace(bucket) != "" {
		data, err := store.GetObject(ctx, bucket, objectPath)
		if err == nil {
			if reg, perr := ParseRegistry(data); perr == nil {
				if localReg, lerr := LoadFile(localPath); lerr == nil {
					mergeMissingRegistryDefaults(&reg, localReg)
				}
				return reg, nil
			}
		}
	}
	return LoadFile(localPath)
}

func mergeMissingRegistryDefaults(dst *Registry, fallback Registry) {
	if dst.DefaultGroup == "" {
		dst.DefaultGroup = fallback.DefaultGroup
	}
	for id, localEntry := range fallback.Groups {
		cur, exists := dst.Groups[id]
		if !exists {
			dst.Groups[id] = localEntry
			continue
		}
		if strings.TrimSpace(cur.Name) == "" {
			cur.Name = localEntry.Name
		}
		if strings.TrimSpace(cur.ShortName) == "" {
			cur.ShortName = localEntry.ShortName
		}
		if strings.TrimSpace(cur.XAccount) == "" {
			cur.XAccount = localEntry.XAccount
		}
		if strings.TrimSpace(cur.XUserID) == "" {
			cur.XUserID = localEntry.XUserID
		}
		if len(cur.Aliases) == 0 && len(localEntry.Aliases) > 0 {
			cur.Aliases = append([]string(nil), localEntry.Aliases...)
		}
		if strings.TrimSpace(cur.TimeTreeID) == "" {
			cur.TimeTreeID = localEntry.TimeTreeID
		}
		if strings.TrimSpace(cur.TicketDiveID) == "" {
			cur.TicketDiveID = localEntry.TicketDiveID
		}
		if strings.TrimSpace(cur.DataPath) == "" {
			cur.DataPath = localEntry.DataPath
		}
		if strings.TrimSpace(cur.HeroImage) == "" {
			cur.HeroImage = localEntry.HeroImage
		}
		if strings.TrimSpace(cur.Theme.Primary) == "" {
			cur.Theme.Primary = localEntry.Theme.Primary
		}
		if strings.TrimSpace(cur.Theme.Accent) == "" {
			cur.Theme.Accent = localEntry.Theme.Accent
		}
		dst.Groups[id] = cur
	}
}

// DisplayName resolves a human-readable Japanese/display label for a group ID.
func DisplayName(reg Registry, groupID string) string {
	id := strings.TrimSpace(groupID)
	if id == "" {
		id = reg.DefaultGroup
	}
	if strings.EqualFold(id, "all") {
		return "全グループ"
	}
	if entry, ok := reg.Groups[id]; ok && strings.TrimSpace(entry.Name) != "" {
		return entry.Name
	}
	switch id {
	case "ribonclock":
		return "リボンクロック"
	case "dollykiss":
		return "Dolly Kiss"
	}
	return id
}

// UpsertGCS updates or inserts a group entry into GCS data/groups.json using optimistic CAS.
// If GCS does not contain the registry yet, it seeds from fallbackLocalPath (or creates a new one).
func UpsertGCS(ctx context.Context, store gcs.ObjectStore, bucket, objectPath, fallbackLocalPath string, entry Entry) (Registry, error) {
	if store == nil || strings.TrimSpace(bucket) == "" {
		return Registry{}, errors.New("gcs store and bucket are required")
	}
	if strings.TrimSpace(objectPath) == "" {
		objectPath = DefaultRegistryPath
	}
	if strings.TrimSpace(fallbackLocalPath) == "" {
		fallbackLocalPath = DefaultRegistryPath
	}
	var updated Registry
	err := gcs.UpdateObjectWithGeneration(ctx, store, bucket, objectPath, "application/json", "no-cache, max-age=0", 5, func(before []byte) ([]byte, error) {
		var reg Registry
		if len(before) > 0 {
			parsed, err := ParseRegistry(before)
			if err != nil {
				return nil, fmt.Errorf("parse gcs %s: %w", objectPath, err)
			}
			reg = parsed
		} else if localReg, lerr := LoadFile(fallbackLocalPath); lerr == nil {
			reg = localReg
		} else {
			reg = Registry{DefaultGroup: "ribonclock", Groups: make(map[string]Entry)}
		}
		if reg.DefaultGroup == "" {
			reg.DefaultGroup = entry.ID
		}
		reg.Groups[entry.ID] = entry
		updated = reg
		encoded, err := json.MarshalIndent(reg, "", "  ")
		if err != nil {
			return nil, err
		}
		return append(encoded, '\n'), nil
	})
	if err != nil {
		return Registry{}, err
	}
	return updated, nil
}

// WriteFile writes reg as formatted JSON to path cleanly.
func WriteFile(path string, reg Registry) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(reg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(encoded, '\n'), 0644)
}
