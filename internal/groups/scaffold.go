package groups

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ScaffoldOptions defines the minimal 3-input parameters for onboarding a new group.
type ScaffoldOptions struct {
	RootDir  string
	ID       string
	Name     string
	TimeTree string // Optional TimeTree calendar ID or URL
	Now      time.Time
}

// ScaffoldResult reports the resolved entry and files modified by ScaffoldTenant.
type ScaffoldResult struct {
	Entry        Entry
	Modified     []string
	SchedulePath string
}

// ScaffoldTenant updates repository files idempotently so a new group (<id>.iorin.net)
// satisfies architecture.test.ts, ingress routing, privacy domain metrics, and initial storage.
func ScaffoldTenant(opts ScaffoldOptions) (ScaffoldResult, error) {
	id, err := ValidateGroupID(opts.ID)
	if err != nil {
		return ScaffoldResult{}, err
	}
	name := strings.TrimSpace(opts.Name)
	if name == "" {
		return ScaffoldResult{}, fmt.Errorf("group name is required")
	}
	calID, err := ParseOptionalTimeTree(opts.TimeTree)
	if err != nil {
		return ScaffoldResult{}, err
	}
	root := opts.RootDir
	if strings.TrimSpace(root) == "" {
		root = "."
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now().In(time.FixedZone("Asia/Tokyo", 9*60*60))
	}

	entry := DefaultEntry(id, name, calID)
	var modified []string

	// 1. data/groups.json
	groupsPath := filepath.Join(root, DefaultRegistryPath)
	reg, err := LoadFile(groupsPath)
	if err != nil {
		return ScaffoldResult{}, fmt.Errorf("read %s: %w", groupsPath, err)
	}
	if prev, exists := reg.Groups[id]; exists {
		if prev.ShortName != "" {
			entry.ShortName = prev.ShortName
		}
		if prev.XAccount != "" {
			entry.XAccount = prev.XAccount
		}
		if len(prev.Aliases) > 0 {
			entry.Aliases = prev.Aliases
		}
		if prev.HeroImage != "" {
			entry.HeroImage = prev.HeroImage
		}
		if prev.Theme.Primary != "" {
			entry.Theme = prev.Theme
		}
		if calID == "" && prev.TimeTreeID != "" {
			entry.TimeTreeID = prev.TimeTreeID
		}
	}
	reg.Groups[id] = entry
	if err := WriteFile(groupsPath, reg); err != nil {
		return ScaffoldResult{}, fmt.Errorf("write %s: %w", groupsPath, err)
	}
	modified = append(modified, DefaultRegistryPath)

	// 2. apps/web/src/config/group.ts
	groupTSRel := filepath.Join("apps", "web", "src", "config", "group.ts")
	groupTSPath := filepath.Join(root, groupTSRel)
	if changed, err := upsertGroupTS(groupTSPath, entry); err != nil {
		return ScaffoldResult{}, err
	} else if changed {
		modified = append(modified, groupTSRel)
	}

	// 3. docs/architecture.manifest.json
	manifestRel := filepath.Join("docs", "architecture.manifest.json")
	manifestPath := filepath.Join(root, manifestRel)
	if changed, err := upsertArchitectureManifest(manifestPath, entry); err != nil {
		return ScaffoldResult{}, err
	} else if changed {
		modified = append(modified, manifestRel)
	}

	// 4. k8s/manifests/ingress.yaml
	ingressRel := filepath.Join("k8s", "manifests", "ingress.yaml")
	ingressPath := filepath.Join(root, ingressRel)
	if changed, err := upsertIngressHost(ingressPath, id); err != nil {
		return ScaffoldResult{}, err
	} else if changed {
		modified = append(modified, ingressRel)
	}

	// 5. deploy/nginx.conf
	nginxRel := filepath.Join("deploy", "nginx.conf")
	nginxPath := filepath.Join(root, nginxRel)
	if changed, err := upsertNginxPrivacyDomain(nginxPath, id); err != nil {
		return ScaffoldResult{}, err
	} else if changed {
		modified = append(modified, nginxRel)
	}

	// 6. Initial empty schedules (data/groups/<id>/schedule.json & apps/web/public/...)
	schedBody, err := json.MarshalIndent(map[string]any{
		"schema_version": 1,
		"generated_at":   now.Format(time.RFC3339),
		"timezone":       "Asia/Tokyo",
		"target_group": map[string]any{
			"name":         entry.Name,
			"short_name":   entry.ShortName,
			"canonical_id": "group:" + entry.ID,
		},
		"sessions": []any{},
	}, "", "  ")
	if err != nil {
		return ScaffoldResult{}, err
	}
	schedBody = append(schedBody, '\n')
	for _, rel := range []string{entry.DataPath, filepath.Join("apps", "web", "public", entry.DataPath)} {
		abs := filepath.Join(root, rel)
		if _, statErr := os.Stat(abs); os.IsNotExist(statErr) {
			if mkErr := os.MkdirAll(filepath.Dir(abs), 0755); mkErr != nil {
				return ScaffoldResult{}, mkErr
			}
			if wErr := os.WriteFile(abs, schedBody, 0644); wErr != nil {
				return ScaffoldResult{}, wErr
			}
			modified = append(modified, rel)
		}
	}

	return ScaffoldResult{
		Entry:        entry,
		Modified:     modified,
		SchedulePath: filepath.Join(root, entry.DataPath),
	}, nil
}

func upsertGroupTS(path string, entry Entry) (bool, error) {
	rawBytes, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", path, err)
	}
	src := string(rawBytes)
	keyMarker := fmt.Sprintf("  %s: {", entry.ID)
	quotedMarker := fmt.Sprintf("  '%s': {", entry.ID)
	if strings.Contains(src, keyMarker) || strings.Contains(src, quotedMarker) {
		return false, nil
	}

	startMarker := "export const REGISTERED_GROUPS: Record<string, GroupConfig> = {"
	startIdx := strings.Index(src, startMarker)
	if startIdx < 0 {
		return false, fmt.Errorf("REGISTERED_GROUPS block not found in %s", path)
	}
	endMarker := "\n};"
	endRel := strings.Index(src[startIdx:], endMarker)
	if endRel < 0 {
		return false, fmt.Errorf("closing brace of REGISTERED_GROUPS not found in %s", path)
	}
	insertAt := startIdx + endRel

	tsBlock := fmt.Sprintf(`
  %s: {
    id: %s,
    name: %s,
    shortName: %s,
    logoText: '🎀',
    dataUrl: %s,
    fallbackDataUrl: %s,
    storagePrefix: %s,
    theme: {
      primary: %s,
      accent: %s,
    },
  },`,
		entry.ID,
		tsSingleQuoted(entry.ID),
		tsSingleQuoted(entry.Name),
		tsSingleQuoted(entry.ShortName),
		tsSingleQuoted(entry.DataPath),
		tsSingleQuoted(entry.DataPath),
		tsSingleQuoted(entry.ID+"_"),
		tsSingleQuoted(entry.Theme.Primary),
		tsSingleQuoted(entry.Theme.Accent),
	)

	updated := src[:insertAt] + tsBlock + src[insertAt:]
	if err := os.WriteFile(path, []byte(updated), 0644); err != nil {
		return false, fmt.Errorf("write %s: %w", path, err)
	}
	return true, nil
}

func tsSingleQuoted(val string) string {
	escaped := strings.ReplaceAll(val, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `'`, `\'`)
	return "'" + escaped + "'"
}

func upsertArchitectureManifest(path string, entry Entry) (bool, error) {
	rawBytes, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", path, err)
	}
	var doc map[string]any
	if err := json.Unmarshal(rawBytes, &doc); err != nil {
		return false, fmt.Errorf("parse %s: %w", path, err)
	}
	tenantsRaw, ok := doc["tenants"].([]any)
	if !ok {
		return false, fmt.Errorf("tenants array missing in %s", path)
	}
	for _, t := range tenantsRaw {
		if tm, ok := t.(map[string]any); ok && tm["id"] == entry.ID {
			return false, nil
		}
	}
	newTenant := map[string]any{
		"id":              entry.ID,
		"hosts":           []string{entry.ID + ".iorin.net"},
		"dataUrl":         entry.DataPath,
		"fallbackDataUrl": entry.DataPath,
		"storagePrefix":   entry.ID + "_",
	}
	doc["tenants"] = append(tenantsRaw, newTenant)
	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return false, err
	}
	if err := os.WriteFile(path, append(encoded, '\n'), 0644); err != nil {
		return false, fmt.Errorf("write %s: %w", path, err)
	}
	return true, nil
}

func upsertIngressHost(path, id string) (bool, error) {
	rawBytes, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", path, err)
	}
	src := string(rawBytes)
	hostLine := fmt.Sprintf("host: %s.iorin.net", id)
	if strings.Contains(src, hostLine) {
		return false, nil
	}
	rule := fmt.Sprintf(`    - host: %s.iorin.net
      http:
        paths:
          - path: /
            pathType: Prefix
            backend:
              service:
                name: ribonclock
                port:
                  name: http
`, id)
	trimmed := strings.TrimRight(src, "\n") + "\n" + rule
	if err := os.WriteFile(path, []byte(trimmed), 0644); err != nil {
		return false, fmt.Errorf("write %s: %w", path, err)
	}
	return true, nil
}

func upsertNginxPrivacyDomain(path, id string) (bool, error) {
	rawBytes, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("read %s: %w", path, err)
	}
	src := string(rawBytes)
	entryLine := fmt.Sprintf(`~^%s\.iorin\.net(:[0-9]+)?$ %s;`, id, id)
	if strings.Contains(src, entryLine) {
		return false, nil
	}
	mapStart := strings.Index(src, "map $host $privacy_domain {")
	if mapStart < 0 {
		return false, nil
	}
	mapEndRel := strings.Index(src[mapStart:], "\n}")
	if mapEndRel < 0 {
		return false, fmt.Errorf("closing brace of $privacy_domain map not found in %s", path)
	}
	insertAt := mapStart + mapEndRel
	updated := src[:insertAt] + "\n    " + entryLine + src[insertAt:]
	if err := os.WriteFile(path, []byte(updated), 0644); err != nil {
		return false, fmt.Errorf("write %s: %w", path, err)
	}
	return true, nil
}
