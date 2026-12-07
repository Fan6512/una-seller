package meli

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestWB06ExistingLookupBeyondHistoryBudget(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	t.Cleanup(func() {
		c, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := db.Exec(c, `DELETE FROM app.own_products WHERE owner_user_id=$1::uuid`, owner); err != nil {
			t.Error(err)
		}
	})
	var merchant string
	if err := db.QueryRow(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '30 minutes'
 WHERE id=$1::uuid RETURNING seller_id`, store).Scan(&merchant); err != nil {
		t.Fatal(err)
	}
	create := func(ctx context.Context, tx pgx.Tx, id string) error {
		_, err := tx.Exec(ctx, `INSERT INTO app.own_products
 (id,owner_user_id,source_platform,source_site,source_url,source_title,title,revision)
 VALUES ($2::uuid,$1::uuid,'mercadolibre','MLB','https://example.invalid/'||$2::uuid::text,'source','edited',7)`, owner, id)
		return err
	}
	source := wb06UPSource(owner, merchant, "500")
	source.Variants[0].Aliases[0].Item.ID = "MLB11"
	source.Variants[0].Aliases[0].Item.Site = "MLB"
	source.Variants[0].Aliases[0].Item.UP = "MLBU11"
	for i := range source.Variants {
		source.Variants[i].Aliases[0].Item.Seller = "987654"
		source.Variants[i].Aliases[0].Item.Logistic = "remote"
	}
	existing, err := s.commitImportIdentity(ctx, owner, store, source, nil, create)
	if err != nil || !existing.created {
		t.Fatalf("seed canonical: %+v %v", existing, err)
	}
	for i := 0; i < 101; i++ {
		if _, err := s.commitImportIdentity(ctx, owner, store, wb06LegacySource(owner, merchant, fmt.Sprintf("CBT90%03d", i), fmt.Sprintf("MLB90%03d", i)), nil, create); err != nil {
			t.Fatal(err)
		}
	}
	row, err := s.snapshot(ctx, owner, store)
	if err != nil {
		t.Fatal(err)
	}
	seal := func(source ImportSource) *importPreflight {
		t.Helper()
		digest, err := importEvidenceHash(source, nil)
		if err != nil {
			t.Fatal(err)
		}
		return &importPreflight{owner: owner, store: store, started: time.Now(), expires: *row.expires,
			accessHash: sha256.Sum256(row.accessCipher), marketsHash: sha256.Sum256(row.marketsJSON),
			source: source, evidenceHash: digest}
	}
	// A newly observed non-conflicting alias is not written by lookup.
	source.Variants[0].Aliases = append(source.Variants[0].Aliases, ImportSourceAlias{Item: ImportSourceItem{
		ID: "MLB999", Site: "MLB", UP: "MLBU999", Seller: "987654", Logistic: "remote",
	}})
	p := seal(source)
	if got, err := s.lookupSealedImportProduct(ctx, p); err != nil || got != existing.productID {
		t.Fatalf("read-only duplicate lookup blocked by unrelated history: %q %v", got, err)
	}
	var aliasCount, revision, products int
	if err := db.QueryRow(ctx, `SELECT (SELECT count(*) FROM app.meli_import_identities WHERE owner_user_id=$1::uuid AND identity_value='MLB999'),
 (SELECT revision FROM app.own_products WHERE id=$2::uuid),
 (SELECT count(*) FROM app.own_products WHERE owner_user_id=$1::uuid)`, owner, existing.productID).Scan(&aliasCount, &revision, &products); err != nil ||
		aliasCount != 0 || revision != 7 || products != 102 {
		t.Fatalf("lookup mutated data: aliases=%d revision=%d products=%d err=%v", aliasCount, revision, products, err)
	}
	if _, err := s.commitPreparedImportIdentity(ctx, p, create); !errors.Is(err, ErrImportHistoryBatchRequired) {
		t.Fatalf("lookup bypassed write proof: %v", err)
	}
	unknown := wb06UPSource(owner, merchant, "501")
	unknown.Variants[0].Aliases[0].Item = ImportSourceItem{ID: "MLB21", Site: "MLB", UP: "MLBU21", Seller: "987654", Logistic: "remote"}
	unknown.Variants[1].Aliases[0].Item = ImportSourceItem{ID: "MLB22", Site: "MLB", UP: "MLBU22", Seller: "987654", Logistic: "remote"}
	if got, err := s.lookupSealedImportProduct(ctx, seal(unknown)); got != "" || !errors.Is(err, ErrImportHistoryRequired) {
		t.Fatalf("unknown canonical became duplicate: %q %v", got, err)
	}
	if err := s.seedImportRootChecks(ctx, owner, store); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_import_root_checks SET state='conflict',family_id='500',
 observed_at=clock_timestamp(),evidence='{}' WHERE owner_user_id=$1::uuid AND root_item_id='CBT90000'`, owner); err != nil {
		t.Fatal(err)
	}
	if got, err := s.lookupSealedImportProduct(ctx, p); got != "" || !errors.Is(err, ErrImportIdentityConflict) {
		t.Fatalf("known conflict hidden: %q %v", got, err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET status='reauth_required' WHERE id=$1::uuid`, store); err != nil {
		t.Fatal(err)
	}
	if got, err := s.lookupSealedImportProduct(ctx, p); got != "" || !errors.Is(err, ErrListingAuthorizationChanged) {
		t.Fatalf("revoked auth allowed lookup: %q %v", got, err)
	}
}
