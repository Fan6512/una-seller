package collections

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
)

// ProductGroupAISnapshot is the same input and digest used by WB-04. Only the
// owning account's active source rows can enter the generated copy.
type ProductGroupAISnapshot struct {
	ProductGroup
	Facts  ProductGroupFacts
	Digest string
}

func (s *Store) ReadProductGroupAI(ctx context.Context, owner, id string) (ProductGroupAISnapshot, error) {
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return ProductGroupAISnapshot{}, err
	}
	defer tx.Rollback(ctx)
	group, err := getProductGroup(ctx, tx, owner, id)
	if err != nil {
		return ProductGroupAISnapshot{}, err
	}
	facts, err := readProductGroupFacts(ctx, tx, owner, id)
	if err != nil {
		return ProductGroupAISnapshot{}, err
	}
	digest, err := facts.digest()
	if err != nil {
		return ProductGroupAISnapshot{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ProductGroupAISnapshot{}, err
	}
	return ProductGroupAISnapshot{group, facts, digest}, nil
}

// SaveProductGroupAI holds the group lock only for the final CAS. Source and
// membership mutations use existing invalidation triggers on this same group.
func (s *Store) SaveProductGroupAI(ctx context.Context, owner, id string, snapshot ProductGroupAISnapshot, candidates json.RawMessage) (ProductGroup, error) {
	if !ValidUserID(owner) || !ValidUserID(id) || id != snapshot.ID {
		return ProductGroup{}, ErrNotFound
	}
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return ProductGroup{}, err
	}
	defer tx.Rollback(ctx)
	var revision, factsVersion int64
	var storedDigest string
	err = tx.QueryRow(ctx, `
		SELECT revision,facts_version,input_digest FROM app.product_groups
		WHERE owner_user_id=$1::uuid AND id=$2::uuid FOR UPDATE
	`, owner, id).Scan(&revision, &factsVersion, &storedDigest)
	if errors.Is(err, pgx.ErrNoRows) {
		return ProductGroup{}, ErrNotFound
	}
	if err != nil {
		return ProductGroup{}, err
	}
	if revision != snapshot.Revision || factsVersion != snapshot.FactsVersion || storedDigest != snapshot.InputDigest {
		return ProductGroup{}, ErrProductGroupConflict
	}
	digest, err := productGroupInputDigest(ctx, tx, owner, id)
	if err != nil {
		return ProductGroup{}, err
	}
	if digest != snapshot.Digest {
		return ProductGroup{}, ErrProductGroupConflict
	}
	// Leave evidence from future or other candidate producers intact.
	_, err = tx.Exec(ctx, `
		UPDATE app.product_groups
		SET candidates=jsonb_set(candidates,'{ai03}',$3::jsonb,true),
			input_digest=$4, revision=revision+1,updated_at=now()
		WHERE owner_user_id=$1::uuid AND id=$2::uuid
	`, owner, id, string(candidates), digest)
	if err != nil {
		return ProductGroup{}, err
	}
	group, err := getProductGroup(ctx, tx, owner, id)
	if err != nil {
		return ProductGroup{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ProductGroup{}, err
	}
	return group, nil
}
