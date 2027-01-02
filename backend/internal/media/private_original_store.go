package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
)

var (
	ErrOriginalAlreadyExists = errors.New("original object already exists")
	ErrOriginalConflict      = errors.New("conditional original creation conflicted; retry")
	ErrOriginalStorage       = errors.New("private original storage operation failed")
	ErrOriginalMismatch      = errors.New("stored original does not match verified bytes")
)

// PrivateOriginalObjects is the transport boundary for one configured private
// storage profile. Create must be atomic create-if-absent (never HEAD then PUT).
// It must map a precondition failure to ErrOriginalAlreadyExists and a
// retryable conditional conflict to ErrOriginalConflict. Get must independently
// read the object from that same profile. No public ACL or overwrite operation.
// Implementations must honor context cancellation and close failed responses.
type PrivateOriginalObjects interface {
	Create(ctx context.Context, key, contentType string, body []byte) error
	Get(ctx context.Context, key string) (io.ReadCloser, error)
}

// VerifiedOriginal is returned only after independently reading the stored
// bytes. A caller may persist metadata only after this function succeeds.
// The configured storage profile is supplied by the caller's trusted config,
// not by product input.
type VerifiedOriginal struct {
	Original
	ObjectKey string
}

// StoreVerifiedOriginal validates the input, conditionally creates its private
// content-addressed object, and verifies exact bytes even on deduplication.
// It never overwrites or deletes an object after an uncertain write/read result.
func StoreVerifiedOriginal(ctx context.Context, objects PrivateOriginalObjects, owner string, source io.Reader) (VerifiedOriginal, error) {
	return storeVerifiedOriginal(ctx, objects, owner, source, "")
}

func storeVerifiedOriginal(ctx context.Context, objects PrivateOriginalObjects, owner string, source io.Reader, expected string) (VerifiedOriginal, error) {
	if err := ctx.Err(); err != nil {
		return VerifiedOriginal{}, err
	}
	if objects == nil || source == nil || !ownerIDPattern.MatchString(owner) {
		return VerifiedOriginal{}, ErrInvalidOriginal
	}
	original, data, err := InspectOriginal(source)
	if err != nil {
		return VerifiedOriginal{}, err
	}
	if expected != "" && expected != original.SHA256 {
		return VerifiedOriginal{}, ErrInvalidOriginal
	}
	return storeInspectedOriginal(ctx, objects, owner, original, data)
}

func storeInspectedOriginal(ctx context.Context, objects PrivateOriginalObjects, owner string, original Original, data []byte) (VerifiedOriginal, error) {
	key, err := OriginalObjectKey(owner, original.SHA256)
	if err != nil {
		return VerifiedOriginal{}, err
	}
	// A COS write is not complete without its verification GET. Reserve both
	// together before the first request; a raw write cannot consume future
	// readback capacity. Other stores retain their original behavior.
	if o, ok := objects.(*budgetedCOS); ok {
		if err := o.reserveVerifiedWrite(ctx, key, len(data)); err != nil {
			return VerifiedOriginal{}, err
		}
		// The raw adapter is private to this exact stack frame, owner key and
		// configured profile; it is not a reusable grant or caller context.
		return createAndVerifyOriginal(ctx, o.raw, key, original, data)
	}
	return createAndVerifyOriginal(ctx, objects, key, original, data)
}

func createAndVerifyOriginal(ctx context.Context, objects PrivateOriginalObjects, key string, original Original, data []byte) (VerifiedOriginal, error) {
	if err := ctx.Err(); err != nil {
		return VerifiedOriginal{}, err
	}
	if err := objects.Create(ctx, key, original.ContentType, bytes.Clone(data)); err != nil && !errors.Is(err, ErrOriginalAlreadyExists) {
		if ctx.Err() != nil {
			return VerifiedOriginal{}, ctx.Err()
		}
		if errors.Is(err, ErrOriginalConflict) {
			return VerifiedOriginal{}, ErrOriginalConflict
		}
		return VerifiedOriginal{}, ErrOriginalStorage
	}
	if err := ctx.Err(); err != nil {
		return VerifiedOriginal{}, err
	}
	body, err := objects.Get(ctx, key)
	if err != nil || body == nil {
		if body != nil {
			_ = body.Close()
		}
		if ctx.Err() != nil {
			return VerifiedOriginal{}, ctx.Err()
		}
		return VerifiedOriginal{}, ErrOriginalStorage
	}
	h := sha256.New()
	n, readErr := io.Copy(h, io.LimitReader(body, int64(original.ByteSize)+1))
	closeErr := body.Close()
	if err := ctx.Err(); err != nil {
		return VerifiedOriginal{}, err
	}
	if readErr != nil || closeErr != nil {
		return VerifiedOriginal{}, ErrOriginalStorage
	}
	if n != int64(original.ByteSize) || hex.EncodeToString(h.Sum(nil)) != original.SHA256 {
		return VerifiedOriginal{}, ErrOriginalMismatch
	}
	return VerifiedOriginal{Original: original, ObjectKey: key}, nil
}
