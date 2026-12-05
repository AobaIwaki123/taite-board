package groups

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AobaIwaki123/taite-board/internal/validate"
)

func TestScaffoldTenantMinimal3InputsAndIdempotency(t *testing.T) {
	tmp := t.TempDir()
	mustWrite := func(rel, content string) {
		t.Helper()
		abs := filepath.Join(tmp, rel)
		if err := os.MkdirAll(filepath.Dir(abs), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite("data/groups.json", `{
  "default_group": "ribonclock",
  "groups": {}
}
`)
	mustWrite("apps/web/src/config/group.ts", `export const REGISTERED_GROUPS: Record<string, GroupConfig> = {
  ribonclock: {
    id: 'ribonclock',
  },
};
`)
	mustWrite("docs/architecture.manifest.json", `{
  "tenants": [
    {"id": "ribonclock", "hosts": ["ribonclock.iorin.net"], "dataUrl": "data/groups/ribonclock/schedule.json", "fallbackDataUrl": "data/groups/ribonclock/schedule.json", "storagePrefix": "ribonclock_"}
  ]
}
`)
	mustWrite("k8s/manifests/ingress.yaml", `apiVersion: networking.k8s.io/v1
kind: Ingress
spec:
  rules:
    - host: ribonclock.iorin.net
      http:
        paths:
          - path: /
            pathType: Prefix
            backend:
              service:
                name: ribonclock
                port:
                  name: http
`)
	mustWrite("deploy/nginx.conf", `map $host $privacy_domain {
    default other;
    ~^ribonclock\.iorin\.net(:[0-9]+)?$ ribonclock;
}
`)

	res, err := ScaffoldTenant(ScaffoldOptions{
		RootDir:  tmp,
		ID:       "starlight",
		Name:     "Starlight Palette",
		TimeTree: "https://timetreeapp.com/public_calendars/starlight_cal/events/999",
		Now:      time.Date(2026, 11, 29, 23, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("ScaffoldTenant failed: %v", err)
	}
	if res.Entry.TimeTreeID != "starlight_cal" {
		t.Fatalf("expected parsed TimeTreeID starlight_cal, got %q", res.Entry.TimeTreeID)
	}
	if len(res.Modified) != 7 {
		t.Fatalf("expected 7 modified paths, got %d (%v)", len(res.Modified), res.Modified)
	}

	// Verify idempotent re-run
	res2, err := ScaffoldTenant(ScaffoldOptions{
		RootDir:  tmp,
		ID:       "starlight",
		Name:     "Starlight Palette",
		TimeTree: "starlight_cal",
	})
	if err != nil {
		t.Fatalf("second ScaffoldTenant failed: %v", err)
	}
	// Only data/groups.json is rewritten cleanly when group already exists in other files
	if len(res2.Modified) != 1 || res2.Modified[0] != "data/groups.json" {
		t.Fatalf("expected idempotent re-run touching only data/groups.json, got %v", res2.Modified)
	}

	groupTS, _ := os.ReadFile(filepath.Join(tmp, "apps/web/src/config/group.ts"))
	if !strings.Contains(string(groupTS), "id: 'starlight'") {
		t.Errorf("group.ts missing starlight block:\n%s", string(groupTS))
	}
	ing, _ := os.ReadFile(filepath.Join(tmp, "k8s/manifests/ingress.yaml"))
	if !strings.Contains(string(ing), "host: starlight.iorin.net") {
		t.Errorf("ingress.yaml missing starlight.iorin.net:\n%s", string(ing))
	}
	ng, _ := os.ReadFile(filepath.Join(tmp, "deploy/nginx.conf"))
	if !strings.Contains(string(ng), `~^starlight\.iorin\.net(:[0-9]+)?$ starlight;`) {
		t.Errorf("nginx.conf missing starlight privacy_domain entry:\n%s", string(ng))
	}
	schedBytes, err := os.ReadFile(filepath.Join(tmp, "data/groups/starlight/schedule.json"))
	if err != nil {
		t.Fatalf("read initial schedule: %v", err)
	}
	report, err := validate.ValidateBytes(schedBytes)
	if err != nil || !report.IsValid {
		t.Fatalf("scaffolded schedule.json must pass ADR-0001 validation: err=%v errors=%v", err, report.Errors)
	}
}
