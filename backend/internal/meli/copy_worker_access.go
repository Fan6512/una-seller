package meli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
	"github.com/jackc/pgx/v5"
)

// Private isolated candidate. Install once before serving or running workers.
// No HTTP request or production config can supply this policy.
type copyAccessPair struct{ owner, store string }

type copyAccessPolicy struct {
	version int64
	digest  string
	keys    []string
}

var errCopyAccessDenied = errors.New("copy access denied")

func newCopyAccessPolicy(version int64, pairs []copyAccessPair) (*copyAccessPolicy, error) {
	if version <= 0 {
		return nil, errCopyAccessDenied
	}
	keys := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		if !validUUID(pair.owner) || !validUUID(pair.store) {
			return nil, errCopyAccessDenied
		}
		keys = append(keys, strings.ToLower(pair.owner)+"/"+strings.ToLower(pair.store))
	}
	slices.Sort(keys)
	if len(slices.Compact(slices.Clone(keys))) != len(keys) {
		return nil, errCopyAccessDenied
	}
	digest := sha256.Sum256([]byte(strings.Join(keys, "\n")))
	return &copyAccessPolicy{version: version, digest: hex.EncodeToString(digest[:]), keys: keys}, nil
}

func (p *copyAccessPolicy) allows(owner, store string) bool {
	if p == nil {
		return true
	}
	_, found := slices.BinarySearch(p.keys, strings.ToLower(owner)+"/"+strings.ToLower(store))
	return found
}

func (p *copyAccessPolicy) matches(policy copycontrol.ExecutionPolicy) bool {
	return p.version == policy.Version && p.digest == policy.Digest && len(p.keys) > 0
}

// Lock the current policy row before any Store or Batch/Task lock. Reads,
// pause and local cancellation do not require an OAuth token or a live worker.
// admit=true preserves the original batch admission rule (ON only).
func (p *copyAccessPolicy) lock(ctx context.Context, tx pgx.Tx, admit bool, disabled error) error {
	return p.lockMode(ctx, tx, admit, false, disabled)
}

// lockExecution authorizes local execution under a healthy holding worker.
// allowDrain keeps single-copy admission available in DRAIN mode; batch
// admission always requires ON.
func (p *copyAccessPolicy) lockExecution(ctx context.Context, tx pgx.Tx, allowDrain bool, disabled error) error {
	return p.lockMode(ctx, tx, true, allowDrain, disabled)
}

func (p *copyAccessPolicy) lockMode(ctx context.Context, tx pgx.Tx, execution, allowDrain bool, disabled error) error {
	var version, number int64
	var digest, mode string
	var healthy, ready bool
	var pid *int32
	var backendStart *time.Time
	err := tx.QueryRow(ctx, `SELECT policy_version,COALESCE(policy_digest,''),mode,epoch,holder_pid,holder_backend_start,
 COALESCE(healthy_until>clock_timestamp(),false),
 NOT maintenance AND contract_version=$1
 FROM app.meli_copy_worker_epoch WHERE singleton FOR SHARE`, copycontrol.WorkerContractVersion).Scan(
		&version, &digest, &mode, &number, &pid, &backendStart, &healthy, &ready)
	if err != nil {
		return errors.Join(disabled, err)
	}
	if !ready || version != p.version || digest != p.digest {
		return disabled
	}
	if execution {
		if !healthy || pid == nil || backendStart == nil || len(p.keys) == 0 {
			return disabled
		}
		if mode != "on" && !(allowDrain && mode == "drain") {
			return disabled
		}
		if err := copycontrol.LockExecution(ctx, tx, copycontrol.Epoch{Number: number, Identity: copycontrol.SessionIdentity{PID: *pid, BackendStart: *backendStart}},
			copycontrol.ExecutionPolicy{Version: version, Digest: digest, Mode: mode}, false); err != nil {
			return errors.Join(disabled, err)
		}
	}
	return nil
}

func (p *copyAccessPolicy) lockStores(ctx context.Context, tx pgx.Tx, owner string, stores []string, denied error) error {
	return p.lockStoresMode(ctx, tx, owner, stores, denied, false)
}

func (p *copyAccessPolicy) lockStoresMode(ctx context.Context, tx pgx.Tx, owner string, stores []string, denied error, exclusive bool) error {
	if len(stores) == 0 {
		return denied
	}
	clause := " FOR SHARE"
	if exclusive {
		clause = " FOR UPDATE"
	}
	ids := slices.Clone(stores)
	for i := range ids {
		ids[i] = strings.ToLower(ids[i])
	}
	slices.Sort(ids)
	for _, id := range slices.Compact(ids) {
		if !p.allows(owner, id) {
			return denied
		}
		var found string
		err := tx.QueryRow(ctx, `SELECT id::text FROM app.meli_store_connections
 WHERE owner_user_id=$1::uuid AND id=$2::uuid`+clause, owner, id).Scan(&found)
		if errors.Is(err, pgx.ErrNoRows) {
			return denied
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (p *copyAccessPolicy) lockBatch(ctx context.Context, tx pgx.Tx, owner, id string) error {
	var stores []string
	if err := tx.QueryRow(ctx, `SELECT array_agg(DISTINCT store_id::text ORDER BY store_id::text)
 FROM app.meli_copy_batch_selections WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid`,
		owner, id).Scan(&stores); err != nil {
		return err
	}
	return p.lockStores(ctx, tx, owner, stores, ErrCopyBatchNotFound)
}

func (p *copyAccessPolicy) lockSingle(ctx context.Context, tx pgx.Tx, owner, id string) error {
	var store string
	err := tx.QueryRow(ctx, `SELECT store_id::text FROM app.meli_copy_tasks
 WHERE owner_user_id=$1::uuid AND id=$2::uuid AND task_kind='single_copy'`, owner, id).Scan(&store)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrCopyTaskNotFound
	}
	if err != nil {
		return err
	}
	return p.lockStores(ctx, tx, owner, []string{store}, ErrCopyTaskNotFound)
}

func workerAccess(ctx context.Context) *copyAccessPolicy {
	if run := copyWorkerEpochFromContext(ctx); run != nil {
		return run.access
	}
	return nil
}

func checkWorkerAccess(ctx context.Context, owner, store string) error {
	if !workerAccess(ctx).allows(owner, store) {
		return ErrListingAuthorizationChanged
	}
	return nil
}
