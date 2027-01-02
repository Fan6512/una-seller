package media

import (
	"context"
	"io"
	"strings"
	"time"
)

// Only the operator provisions an allowance. The pool (not the caller's
// transaction) must have acknowledged a committed reservation before I/O.
// Unknown outcomes never refund it, including a lost DB commit response.
type budgetedCOS struct {
	raw privateAssetObjects
	db  AssetDB
}

const cosControlBytes = (64 << 10) + 1

const reserveCOS = `UPDATE app.media_cos_daily_usage u
SET usage_day = d.today,
    reserved_requests = CASE WHEN u.usage_day < d.today THEN 0 ELSE u.reserved_requests END + $2,
    reserved_bytes = CASE WHEN u.usage_day < d.today THEN 0 ELSE u.reserved_bytes END + $3
FROM (SELECT (statement_timestamp() AT TIME ZONE 'UTC')::date AS today) d
WHERE u.owner_user_id=$1::uuid AND u.usage_day<=d.today
  AND (CASE WHEN u.usage_day<d.today THEN 0 ELSE u.reserved_requests END)<=u.request_limit-$2::bigint
  AND (CASE WHEN u.usage_day<d.today THEN 0 ELSE u.reserved_bytes END)<=u.byte_limit-$3::bigint
RETURNING 1`

func (o *budgetedCOS) reserve(ctx context.Context, key string, requests, size int64) error {
	if !validOriginalStorageKey(key) {
		return ErrInvalidOriginal
	}
	_, suffix, _ := strings.Cut(key, "/")
	owner, _, _ := strings.Cut(suffix, "/")
	var accepted int
	if err := o.db.QueryRow(ctx, reserveCOS, owner, requests, size).Scan(&accepted); err != nil || accepted != 1 {
		return ErrOriginalStorage
	}
	return ctx.Err()
}

const cosReadBytes = cosControlBytes + MaxOriginalBytes + 1

func (o *budgetedCOS) reserveVerifiedWrite(ctx context.Context, key string, n int) error {
	if n <= 0 || n > MaxOriginalBytes {
		return ErrInvalidOriginal
	}
	// Versioning + ACL + PUT + anonymous privacy probe + independent GET.
	// Dedup and failure still consume this whole reservation; no refunds.
	return o.reserve(ctx, key, 5, int64(n)+3*cosControlBytes+cosReadBytes)
}

func (*budgetedCOS) Create(context.Context, string, string, []byte) error {
	// The only production COS writer is the complete verified write above.
	// Never allow a direct, unverified PUT even if its account has capacity.
	return ErrOriginalStorage
}

func (o *budgetedCOS) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	// The private-access probe and authenticated original are distinct GETs.
	if err := o.reserve(ctx, key, 2, cosReadBytes); err != nil {
		return nil, err
	}
	return o.raw.Get(ctx, key)
}

func (o *budgetedCOS) SignRead(context.Context, string, time.Duration) (string, error) {
	// A bearer URL is replayable outside the budget. Only authenticated,
	// server-mediated thumbnails and publication reads can be budgeted.
	return "", ErrOriginalStorage
}
