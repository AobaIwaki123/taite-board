package schedule

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	// ErrSessionNotFound is returned when a targeted session does not exist in schedule.json.
	ErrSessionNotFound = errors.New("session not found")
	// ErrImageNotFound is returned when a targeted image URL is absent from the session.
	ErrImageNotFound = errors.New("image not found in session")
)

// ApplyDeleteSession removes the session matching sessionID from schedule JSON bytes.
// If current_next_id pointed to the deleted session, it is cleared cleanly.
func ApplyDeleteSession(raw []byte, sessionID string) ([]byte, error) {
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return nil, fmt.Errorf("session_id is required")
	}

	var doc rootDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("unmarshaling schedule json: %w", err)
	}
	if doc.SchemaVersion < 1 {
		doc.SchemaVersion = 1
	}
	if doc.Timezone == "" {
		doc.Timezone = "Asia/Tokyo"
	}

	kept := make([]json.RawMessage, 0, len(doc.Sessions))
	removed := false
	for _, sRaw := range doc.Sessions {
		var meta struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(sRaw, &meta); err == nil && meta.ID == id {
			removed = true
			continue
		}
		kept = append(kept, sRaw)
	}
	if !removed {
		return nil, fmt.Errorf("%w: %s", ErrSessionNotFound, id)
	}
	if doc.CurrentNextID == id {
		doc.CurrentNextID = ""
	}
	doc.Sessions = kept
	doc.GeneratedAt = time.Now().In(time.FixedZone("Asia/Tokyo", 9*60*60)).Format(time.RFC3339)

	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// ApplyRemoveSessionImage deletes one image entry matching imageURL (exact or normalized media key)
// from the specified session and refreshes primary image_url cleanly.
func ApplyRemoveSessionImage(raw []byte, sessionID, imageURL string) ([]byte, int, error) {
	id := strings.TrimSpace(sessionID)
	target := strings.TrimSpace(imageURL)
	if id == "" || target == "" {
		return nil, 0, fmt.Errorf("session_id and image_url are required")
	}
	targetKey, _ := imageKey(target)

	var doc rootDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, 0, fmt.Errorf("unmarshaling schedule json: %w", err)
	}
	if doc.SchemaVersion < 1 {
		doc.SchemaVersion = 1
	}
	if doc.Timezone == "" {
		doc.Timezone = "Asia/Tokyo"
	}

	foundSession := false
	removedImage := false
	remaining := 0
	for i, sRaw := range doc.Sessions {
		var sMap map[string]interface{}
		if err := json.Unmarshal(sRaw, &sMap); err != nil {
			continue
		}
		if stringField(sMap, "id") != id {
			continue
		}
		foundSession = true

		imgs, _ := sMap["images"].([]interface{})
		filtered := make([]interface{}, 0, len(imgs))
		for _, item := range imgs {
			m, ok := item.(map[string]interface{})
			if !ok {
				continue
			}
			u := strings.TrimSpace(stringField(m, "url"))
			uKey, _ := imageKey(u)
			if u == target || (targetKey != "" && uKey == targetKey) {
				removedImage = true
				continue
			}
			filtered = append(filtered, m)
		}

		curPrimary := strings.TrimSpace(stringField(sMap, "image_url"))
		curPrimaryKey, _ := imageKey(curPrimary)
		if curPrimary != "" && (curPrimary == target || (targetKey != "" && curPrimaryKey == targetKey)) {
			removedImage = true
			curPrimary = ""
		}

		if !removedImage {
			return nil, 0, fmt.Errorf("%w: %s", ErrImageNotFound, target)
		}

		sMap["images"] = filtered
		if len(filtered) > 0 {
			if curPrimary == "" {
				if first, ok := filtered[0].(map[string]interface{}); ok {
					curPrimary = strings.TrimSpace(stringField(first, "url"))
				}
			}
			if curPrimary != "" {
				sMap["image_url"] = curPrimary
			} else {
				delete(sMap, "image_url")
			}
		} else {
			delete(sMap, "image_url")
		}
		remaining = len(filtered)

		encoded, err := json.Marshal(sMap)
		if err != nil {
			return nil, 0, err
		}
		doc.Sessions[i] = encoded
		break
	}

	if !foundSession {
		return nil, 0, fmt.Errorf("%w: %s", ErrSessionNotFound, id)
	}

	doc.GeneratedAt = time.Now().In(time.FixedZone("Asia/Tokyo", 9*60*60)).Format(time.RFC3339)
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, 0, err
	}
	return append(out, '\n'), remaining, nil
}
