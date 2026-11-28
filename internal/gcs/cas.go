package gcs

import (
	"context"
	"errors"
	"fmt"
)

// VersionedStore extends ObjectStore with optimistic concurrency generation preconditions.
type VersionedStore interface {
	ObjectStore
	GetObjectVersion(ctx context.Context, bucket, object string) ([]byte, string, error)
	PutObjectIfGeneration(ctx context.Context, bucket, object, contentType, cacheControl string, data []byte, generation string) error
}

// ErrSkipUpdate signals UpdateJSONWithGeneration to abort the write cleanly without error.
var ErrSkipUpdate = errors.New("skip gcs update")

// UpdateObjectWithGeneration performs a read-modify-write cycle using IfGenerationMatch CAS retries
// when the store supports versioning, falling back to plain GetObject/PutObject for simple mocks.
func UpdateObjectWithGeneration(
	ctx context.Context,
	store ObjectStore,
	bucket, object, contentType, cacheControl string,
	maxRetries int,
	transform func(before []byte) (after []byte, err error),
) error {
	if store == nil {
		return fmt.Errorf("gcs store is nil")
	}
	if maxRetries <= 0 {
		maxRetries = 5
	}

	vs, versioned := store.(VersionedStore)
	if !versioned {
		before, err := store.GetObject(ctx, bucket, object)
		if err != nil && !errors.Is(err, ErrObjectNotFound) {
			return err
		}
		if errors.Is(err, ErrObjectNotFound) {
			before = nil
		}
		after, err := transform(before)
		if err != nil {
			if errors.Is(err, ErrSkipUpdate) {
				return nil
			}
			return err
		}
		return store.PutObject(ctx, bucket, object, contentType, cacheControl, after)
	}

	for attempt := 0; attempt < maxRetries; attempt++ {
		before, gen, err := vs.GetObjectVersion(ctx, bucket, object)
		if err != nil {
			if errors.Is(err, ErrObjectNotFound) {
				before = nil
				gen = "0"
			} else {
				return err
			}
		}
		after, err := transform(before)
		if err != nil {
			if errors.Is(err, ErrSkipUpdate) {
				return nil
			}
			return err
		}
		putErr := vs.PutObjectIfGeneration(ctx, bucket, object, contentType, cacheControl, after, gen)
		if errors.Is(putErr, ErrGenerationMismatch) {
			continue
		}
		return putErr
	}
	return fmt.Errorf("updating gs://%s/%s: %w", bucket, object, ErrGenerationMismatch)
}
