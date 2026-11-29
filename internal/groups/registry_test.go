package groups

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/AobaIwaki123/taite-board/internal/gcs"
)

type memObj struct {
	data []byte
	gen  int64
}

type memStore struct {
	mu   sync.Mutex
	objs map[string]memObj
}

func newMemStore() *memStore {
	return &memStore{objs: make(map[string]memObj)}
}

func (m *memStore) GetObject(_ context.Context, bucket, object string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.objs[bucket+"/"+object]
	if !ok {
		return nil, gcs.ErrObjectNotFound
	}
	cp := append([]byte(nil), o.data...)
	return cp, nil
}

func (m *memStore) GetObjectVersion(_ context.Context, bucket, object string) ([]byte, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.objs[bucket+"/"+object]
	if !ok {
		return nil, "0", gcs.ErrObjectNotFound
	}
	cp := append([]byte(nil), o.data...)
	return cp, strconv.FormatInt(o.gen, 10), nil
}

func (m *memStore) PutObject(_ context.Context, bucket, object, _, _ string, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := m.objs[bucket+"/"+object]
	m.objs[bucket+"/"+object] = memObj{data: append([]byte(nil), data...), gen: cur.gen + 1}
	return nil
}

func (m *memStore) PutObjectIfGeneration(_ context.Context, bucket, object, _, _ string, data []byte, generation string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.objs[bucket+"/"+object]
	if generation == "0" {
		if ok {
			return fmt.Errorf("generation conflict: exists")
		}
	} else if !ok || strconv.FormatInt(cur.gen, 10) != generation {
		return fmt.Errorf("generation conflict")
	}
	m.objs[bucket+"/"+object] = memObj{data: append([]byte(nil), data...), gen: cur.gen + 1}
	return nil
}

func (m *memStore) ListObjects(_ context.Context, _, _ string) ([]string, error) {
	return nil, nil
}

func TestValidateGroupIDAndDefaults(t *testing.T) {
	if got, err := ValidateGroupID(" New-Group1 "); err != nil || got != "new-group1" {
		t.Fatalf("unexpected result: %q, %v", got, err)
	}
	for _, bad := range []string{"", "taite", "stg-foo", "bad_underscore", "UPPER!", "-lead"} {
		if _, err := ValidateGroupID(bad); err == nil {
			t.Errorf("expected ValidateGroupID(%q) to fail", bad)
		}
	}
	entry := DefaultEntry("newgroup", "New Group", "new_tt")
	if entry.ShortName != "New Group" || entry.DataPath != "data/groups/newgroup/schedule.json" || entry.Theme.Primary != "rose" {
		t.Fatalf("unexpected defaults: %+v", entry)
	}
}

func TestLoadPrefersGCSAndFallsBackToLocal(t *testing.T) {
	tmp := t.TempDir()
	localPath := filepath.Join(tmp, "groups.json")
	if err := WriteFile(localPath, Registry{
		DefaultGroup: "ribonclock",
		Groups:       map[string]Entry{"ribonclock": DefaultEntry("ribonclock", "リボンクロック", "ribbon_clock")},
	}); err != nil {
		t.Fatal(err)
	}

	store := newMemStore()
	// 1. Missing in GCS -> falls back to local file
	reg, err := Load(context.Background(), store, "taite-board-data", DefaultRegistryPath, localPath)
	if err != nil {
		t.Fatalf("fallback load failed: %v", err)
	}
	if _, ok := reg.Groups["ribonclock"]; !ok {
		t.Fatalf("expected ribonclock from local fallback")
	}

	// 2. Seed/upsert new group in GCS -> GCS wins over local
	_, err = UpsertGCS(context.Background(), store, "taite-board-data", DefaultRegistryPath, localPath, DefaultEntry("alpha", "Alpha Idol", "alpha_tt"))
	if err != nil {
		t.Fatalf("upsert gcs failed: %v", err)
	}
	reg2, err := Load(context.Background(), store, "taite-board-data", DefaultRegistryPath, localPath)
	if err != nil {
		t.Fatalf("gcs load failed: %v", err)
	}
	if DisplayName(reg2, "alpha") != "Alpha Idol" {
		t.Fatalf("expected Alpha Idol from GCS registry, got %q", DisplayName(reg2, "alpha"))
	}
}
