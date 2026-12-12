package main

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/AobaIwaki123/taite-board/internal/gcs"
)

type mockVersionedStore struct {
	objects     map[string][]byte
	generations map[string]string
	putCalls    int
}

func newMockVersionedStore() *mockVersionedStore {
	return &mockVersionedStore{
		objects:     make(map[string][]byte),
		generations: make(map[string]string),
	}
}

func (m *mockVersionedStore) GetObject(ctx context.Context, bucket, object string) ([]byte, error) {
	data, ok := m.objects[object]
	if !ok {
		return nil, gcs.ErrObjectNotFound
	}
	return data, nil
}

func (m *mockVersionedStore) PutObject(ctx context.Context, bucket, object, contentType, cacheControl string, data []byte) error {
	m.objects[object] = data
	m.generations[object] = "1"
	m.putCalls++
	return nil
}

func (m *mockVersionedStore) ListObjects(ctx context.Context, bucket, prefix string) ([]string, error) {
	var keys []string
	for k := range m.objects {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	return keys, nil
}

func (m *mockVersionedStore) GetObjectVersion(ctx context.Context, bucket, object string) ([]byte, string, error) {
	data, ok := m.objects[object]
	if !ok {
		return nil, "0", gcs.ErrObjectNotFound
	}
	gen := m.generations[object]
	if gen == "" {
		gen = "1"
	}
	return data, gen, nil
}

func (m *mockVersionedStore) PutObjectIfGeneration(ctx context.Context, bucket, object, contentType, cacheControl string, data []byte, generation string) error {
	currentGen := m.generations[object]
	if currentGen == "" {
		currentGen = "0"
	}
	if currentGen != generation {
		return gcs.ErrGenerationMismatch
	}
	m.objects[object] = data
	m.generations[object] = "next"
	m.putCalls++
	return nil
}

func TestGcsPush_SafetyGuard(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("failed to get wd: %v", err)
	}
	defer func() {
		_ = os.Chdir(wd)
	}()

	tmpDir := t.TempDir()
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatalf("failed to chdir: %v", err)
	}

	if err := os.MkdirAll("data/groups/ribonclock", 0755); err != nil {
		t.Fatalf("failed to mkdir: %v", err)
	}

	gcsData := []byte(`{
		"sessions": [
			{"id": "1"},
			{"id": "2"}
		]
	}`)
	store := newMockVersionedStore()
	store.objects["data/groups/ribonclock/schedule.json"] = gcsData
	store.generations["data/groups/ribonclock/schedule.json"] = "1"

	localData := []byte(`{
		"sessions": [
			{"id": "1"}
		]
	}`)
	if err := os.WriteFile("data/groups/ribonclock/schedule.json", localData, 0644); err != nil {
		t.Fatalf("failed to write local file: %v", err)
	}

	ctx := context.Background()
	err = gcsPush(ctx, store, "test-bucket", false)
	if err == nil {
		t.Fatal("expected error due to session count decrease, but got nil")
	}
	if !strings.Contains(err.Error(), "session count would decrease") {
		t.Errorf("expected session count decrease error, got: %v", err)
	}

	err = gcsPush(ctx, store, "test-bucket", true)
	if err != nil {
		t.Fatalf("expected success with force=true, got: %v", err)
	}

	localDataMore := []byte(`{
		"sessions": [
			{"id": "1"},
			{"id": "2"},
			{"id": "3"}
		]
	}`)
	if err := os.WriteFile("data/groups/ribonclock/schedule.json", localDataMore, 0644); err != nil {
		t.Fatalf("failed to write local file: %v", err)
	}

	err = gcsPush(ctx, store, "test-bucket", false)
	if err != nil {
		t.Fatalf("expected success when session count increases, got: %v", err)
	}
}

func TestGcsSyncPromotions(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("failed to get wd: %v", err)
	}
	defer func() {
		_ = os.Chdir(wd)
	}()

	tmpDir := t.TempDir()
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatalf("failed to chdir: %v", err)
	}

	if err := os.MkdirAll("data/groups/ribonclock", 0755); err != nil {
		t.Fatalf("failed to mkdir: %v", err)
	}

	gcsData := []byte(`{
		"promotions": [
			{"id": "promo-old"}
		],
		"sessions": [
			{"id": "1"},
			{"id": "2"}
		]
	}`)
	store := newMockVersionedStore()
	store.objects["data/groups/ribonclock/schedule.json"] = gcsData
	store.generations["data/groups/ribonclock/schedule.json"] = "1"

	localData := []byte(`{
		"promotions": [
			{"id": "promo-new-1"},
			{"id": "promo-new-2"}
		],
		"sessions": [
			{"id": "1"}
		]
	}`)
	localPath := "data/groups/ribonclock/schedule.json"
	if err := os.WriteFile(localPath, localData, 0644); err != nil {
		t.Fatalf("failed to write local file: %v", err)
	}

	ctx := context.Background()
	err = gcsSyncPromotions(ctx, store, "test-bucket", localPath, "data/groups/ribonclock/schedule.json")
	if err != nil {
		t.Fatalf("expected success, got: %v", err)
	}

	updatedData, err := store.GetObject(ctx, "test-bucket", "data/groups/ribonclock/schedule.json")
	if err != nil {
		t.Fatalf("failed to get updated object: %v", err)
	}

	var doc scheduleDoc
	if err := json.Unmarshal(updatedData, &doc); err != nil {
		t.Fatalf("failed to unmarshal updated data: %v", err)
	}

	if len(doc.Sessions) != 2 {
		t.Errorf("expected 2 sessions, got %d", len(doc.Sessions))
	}

	var promos []map[string]interface{}
	if err := json.Unmarshal(doc.Promotions, &promos); err != nil {
		t.Fatalf("failed to unmarshal promotions: %v", err)
	}
	if len(promos) != 2 {
		t.Errorf("expected 2 promotions, got %d", len(promos))
	}
	if promos[0]["id"] != "promo-new-1" || promos[1]["id"] != "promo-new-2" {
		t.Errorf("unexpected promotions: %v", promos)
	}
}
