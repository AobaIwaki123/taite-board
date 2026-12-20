package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/AobaIwaki123/taite-board/internal/gcs"
)

// PromotionItem matches the frontend Promotion contract (apps/web/src/types/schedule.ts).
type PromotionItem struct {
	ID       string `json:"id"`
	Type     string `json:"type,omitempty"`
	Badge    string `json:"badge,omitempty"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle,omitempty"`
	CTALabel string `json:"cta_label,omitempty"`
	ImageURL string `json:"image_url,omitempty"`
	CTAURL   string `json:"cta_url"`
	Priority int    `json:"priority,omitempty"`
	Active   *bool  `json:"active,omitempty"`
	Deadline string `json:"deadline,omitempty"`
}

// PromotionsDocument is the standalone GCS JSON document stored at data/groups/<group>/promotions.json.
type PromotionsDocument struct {
	SchemaVersion int             `json:"schema_version"`
	GroupID       string          `json:"group_id"`
	UpdatedAt     string          `json:"updated_at"`
	Promotions    []PromotionItem `json:"promotions"`
}

func promotionsPathForGroup(group string) string {
	return fmt.Sprintf("data/groups/%s/promotions.json", normalizeGroupName(group))
}

func registerPromotionRoutes(mux *http.ServeMux, cfg HandlerConfig, locker *groupLocker) {
	mux.HandleFunc("/api/promotions", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			handleGetPromotions(w, r, cfg)
		case http.MethodPut, http.MethodPost:
			handlePutPromotions(w, r, cfg, locker)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})
}

func parsePromotionsBytes(raw []byte) ([]PromotionItem, string, error) {
	var doc PromotionsDocument
	if err := json.Unmarshal(raw, &doc); err == nil && doc.Promotions != nil {
		return doc.Promotions, doc.UpdatedAt, nil
	}
	var list []PromotionItem
	if err := json.Unmarshal(raw, &list); err == nil {
		return list, "", nil
	}
	return nil, "", fmt.Errorf("invalid promotions json payload")
}

func validatePromotionItems(items []PromotionItem) ([]PromotionItem, error) {
	seen := make(map[string]struct{}, len(items))
	cleaned := make([]PromotionItem, 0, len(items))
	for i, item := range items {
		item.ID = strings.TrimSpace(item.ID)
		item.Type = strings.TrimSpace(item.Type)
		item.Badge = strings.TrimSpace(item.Badge)
		item.Title = strings.TrimSpace(item.Title)
		item.Subtitle = strings.TrimSpace(item.Subtitle)
		item.CTALabel = strings.TrimSpace(item.CTALabel)
		item.ImageURL = strings.TrimSpace(item.ImageURL)
		item.CTAURL = strings.TrimSpace(item.CTAURL)
		item.Deadline = strings.TrimSpace(item.Deadline)

		if item.ID == "" {
			return nil, fmt.Errorf("promotions[%d].id is required", i)
		}
		if _, dup := seen[item.ID]; dup {
			return nil, fmt.Errorf("duplicate promotion id: %s", item.ID)
		}
		seen[item.ID] = struct{}{}

		if item.Title == "" {
			return nil, fmt.Errorf("promotions[%d].title is required", i)
		}
		if !isSafeExternalHTTPURL(item.CTAURL) {
			return nil, fmt.Errorf("promotions[%d].cta_url must start with http:// or https://", i)
		}
		if item.ImageURL != "" && !isSafeExternalHTTPURL(item.ImageURL) && !strings.HasPrefix(item.ImageURL, "/") {
			return nil, fmt.Errorf("promotions[%d].image_url must be http(s):// or root-relative path", i)
		}
		if item.Active == nil {
			v := true
			item.Active = &v
		}
		cleaned = append(cleaned, item)
	}
	return cleaned, nil
}

func isSafeExternalHTTPURL(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://")
}

func readGroupPromotions(ctx context.Context, cfg HandlerConfig, group string) (items []PromotionItem, updatedAt string, source string, err error) {
	objPath := promotionsPathForGroup(group)
	if cfg.Store != nil && cfg.DataBucket != "" {
		raw, gcsErr := cfg.Store.GetObject(ctx, cfg.DataBucket, objPath)
		if gcsErr == nil {
			parsed, ts, parseErr := parsePromotionsBytes(raw)
			if parseErr != nil {
				return nil, "", "promotions_json", parseErr
			}
			return parsed, ts, "promotions_json", nil
		}
		if !errors.Is(gcsErr, gcs.ErrObjectNotFound) {
			return nil, "", "promotions_json", gcsErr
		}
	} else {
		raw, fsErr := os.ReadFile(objPath)
		if fsErr == nil {
			parsed, ts, parseErr := parsePromotionsBytes(raw)
			if parseErr != nil {
				return nil, "", "promotions_json", parseErr
			}
			return parsed, ts, "promotions_json", nil
		}
		if !errors.Is(fsErr, os.ErrNotExist) {
			return nil, "", "promotions_json", fsErr
		}
	}

	// Backward-compatible read fallback: inspect legacy promotions inside schedule.json when promotions.json does not exist yet.
	schedBytes, _, schedErr := readGroupSchedule(ctx, cfg, group)
	if schedErr != nil {
		if errors.Is(schedErr, gcs.ErrObjectNotFound) || errors.Is(schedErr, os.ErrNotExist) {
			return []PromotionItem{}, "", "empty", nil
		}
		return nil, "", "schedule_fallback", schedErr
	}
	var schedDoc struct {
		GeneratedAt string          `json:"generated_at"`
		Promotions  []PromotionItem `json:"promotions"`
	}
	if unmarshalErr := json.Unmarshal(schedBytes, &schedDoc); unmarshalErr != nil {
		return nil, "", "schedule_fallback", unmarshalErr
	}
	if schedDoc.Promotions == nil {
		schedDoc.Promotions = []PromotionItem{}
	}
	return schedDoc.Promotions, schedDoc.GeneratedAt, "schedule_fallback", nil
}

func handleGetPromotions(w http.ResponseWriter, r *http.Request, cfg HandlerConfig) {
	group := normalizeGroupName(r.URL.Query().Get("group"))
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	items, updatedAt, source, err := readGroupPromotions(ctx, cfg, group)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("reading promotions for %s: %v", group, err))
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"group":      group,
		"storage":    storageModeLabel(cfg),
		"source":     source,
		"updated_at": updatedAt,
		"promotions": items,
	})
}

func handlePutPromotions(w http.ResponseWriter, r *http.Request, cfg HandlerConfig, locker *groupLocker) {
	var req struct {
		Group      string          `json:"group"`
		Promotions []PromotionItem `json:"promotions"`
	}
	if !decodeJSONBody(w, r, &req, false) {
		return
	}
	group := normalizeGroupName(req.Group)
	if strings.TrimSpace(req.Group) == "" {
		group = normalizeGroupName(r.URL.Query().Get("group"))
	}
	if req.Promotions == nil {
		req.Promotions = []PromotionItem{}
	}

	cleaned, err := validatePromotionItems(req.Promotions)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	jst := time.FixedZone("Asia/Tokyo", 9*60*60)
	doc := PromotionsDocument{
		SchemaVersion: 1,
		GroupID:       group,
		UpdatedAt:     time.Now().In(jst).Format(time.RFC3339),
		Promotions:    cleaned,
	}
	payload, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("marshaling promotions json: %v", err))
		return
	}
	payload = append(payload, '\n')

	if locker != nil {
		unlock := locker.Lock("promotions:" + group)
		defer unlock()
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	objPath := promotionsPathForGroup(group)
	if cfg.Store != nil && cfg.DataBucket != "" {
		err = gcs.UpdateObjectWithGeneration(ctx, cfg.Store, cfg.DataBucket, objPath, "application/json; charset=utf-8", "no-cache, max-age=0", 5, func(_ []byte) ([]byte, error) {
			return payload, nil
		})
	} else {
		if mkErr := os.MkdirAll(filepath.Dir(objPath), 0755); mkErr != nil {
			err = mkErr
		} else {
			err = os.WriteFile(objPath, payload, 0644)
		}
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("saving promotions for %s: %v", group, err))
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":     "saved",
		"group":      group,
		"storage":    storageModeLabel(cfg),
		"source":     "promotions_json",
		"updated_at": doc.UpdatedAt,
		"count":      len(cleaned),
		"promotions": cleaned,
	})
}
