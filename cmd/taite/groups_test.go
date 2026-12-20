package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/AobaIwaki123/taite-board/internal/gcs"
)

type fakeVersionedGroupStore struct {
	objects map[string][]byte
	putGen  []string
}

func (f *fakeVersionedGroupStore) GetObject(_ context.Context, _, obj string) ([]byte, error) {
	b, ok := f.objects[obj]
	if !ok {
		return nil, gcs.ErrObjectNotFound
	}
	return b, nil
}

func (f *fakeVersionedGroupStore) PutObject(_ context.Context, _, obj, _, _ string, data []byte) error {
	f.objects[obj] = append([]byte(nil), data...)
	return nil
}

func (f *fakeVersionedGroupStore) ListObjects(_ context.Context, _, _ string) ([]string, error) {
	return nil, nil
}

func (f *fakeVersionedGroupStore) GetObjectVersion(_ context.Context, _, obj string) ([]byte, string, error) {
	b, ok := f.objects[obj]
	if !ok {
		return nil, "", gcs.ErrObjectNotFound
	}
	return b, "1", nil
}

func (f *fakeVersionedGroupStore) PutObjectIfGeneration(_ context.Context, _, obj, _, _ string, data []byte, gen string) error {
	f.putGen = append(f.putGen, gen)
	if gen == "0" {
		if _, exists := f.objects[obj]; exists {
			return gcs.ErrGenerationMismatch
		}
	}
	f.objects[obj] = append([]byte(nil), data...)
	return nil
}

func TestSeedInitialGroupObjects_CreateOnlyCASAndIdempotent(t *testing.T) {
	store := &fakeVersionedGroupStore{objects: map[string][]byte{}}
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	sched := []byte(`{"schema_version":1,"sessions":[]}`)

	if err := seedInitialGroupObjects(context.Background(), store, "taite-board-data", "newgroup", "data/groups/newgroup/schedule.json", sched, now); err != nil {
		t.Fatalf("first seed failed: %v", err)
	}

	if string(store.objects["data/groups/newgroup/schedule.json"]) != string(sched) {
		t.Fatalf("schedule.json not created")
	}
	promoBytes, ok := store.objects["data/groups/newgroup/promotions.json"]
	if !ok {
		t.Fatalf("promotions.json not created")
	}
	var doc struct {
		SchemaVersion int    `json:"schema_version"`
		GroupID       string `json:"group_id"`
		UpdatedAt     string `json:"updated_at"`
		Promotions    []any  `json:"promotions"`
	}
	if err := json.Unmarshal(promoBytes, &doc); err != nil {
		t.Fatalf("unmarshal promotions.json: %v", err)
	}
	if doc.SchemaVersion != 1 || doc.GroupID != "newgroup" || len(doc.Promotions) != 0 {
		t.Fatalf("unexpected promotions doc: %+v", doc)
	}
	for _, g := range store.putGen {
		if g != "0" {
			t.Fatalf("expected create-only generation 0, got %q", g)
		}
	}

	// Second seed must NOT overwrite existing objects and must succeed idempotently
	store.objects["data/groups/newgroup/schedule.json"] = []byte(`{"existing":true}`)
	if err := seedInitialGroupObjects(context.Background(), store, "taite-board-data", "newgroup", "data/groups/newgroup/schedule.json", sched, now); err != nil {
		t.Fatalf("second seed should succeed idempotently, got: %v", err)
	}
	if string(store.objects["data/groups/newgroup/schedule.json"]) != `{"existing":true}` {
		t.Fatalf("existing schedule.json was overwritten!")
	}
}
