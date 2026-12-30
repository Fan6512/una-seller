package meli

import (
	"context"
	"crypto/sha256"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

var errProcurementGenerationSchema = errors.New("required store procurement authorization generation schema unavailable")

const procurementGenerationSchemaSQL = `SELECT
 EXISTS(SELECT FROM pg_attribute a JOIN pg_attrdef d ON (d.adrelid,d.adnum)=(a.attrelid,a.attnum)
 WHERE a.attrelid=to_regclass('app.meli_store_connections') AND a.attname='procurement_generation'
 AND a.atttypid='uuid'::regtype AND a.attnotnull AND NOT a.attisdropped AND pg_get_expr(d.adbin,d.adrelid)='gen_random_uuid()')
 AND EXISTS(SELECT FROM pg_constraint WHERE conrelid=to_regclass('app.meli_store_connections')
 AND conname='procurement_generation_nonzero' AND contype='c' AND convalidated
 AND pg_get_expr(conbin,conrelid)='(procurement_generation <> ''00000000-0000-0000-0000-000000000000''::uuid)')
 AND EXISTS(SELECT FROM pg_trigger WHERE tgrelid=to_regclass('app.meli_store_connections')
 AND tgname='rotate_procurement_generation' AND tgtype=23 AND tgenabled IN ('O','A')
 AND tgqual IS NULL AND NOT tgisinternal
 AND tgfoid=to_regprocedure('app.rotate_procurement_generation()'))
 AND NOT EXISTS(SELECT FROM pg_trigger WHERE tgrelid=to_regclass('app.meli_store_connections') AND tgname='rotate_test_procurement_generation')
 AND EXISTS(SELECT FROM pg_proc WHERE oid=to_regprocedure('app.rotate_procurement_generation()') AND NOT prosecdef AND has_function_privilege(oid,'EXECUTE'))
 AND EXISTS(SELECT FROM pg_proc WHERE oid=to_regprocedure('app.procurement_marketplaces_valid(jsonb,text)') AND NOT prosecdef AND has_function_privilege(oid,'EXECUTE'))
 AND EXISTS(SELECT FROM pg_class WHERE oid=to_regclass('app.meli_store_connections') AND relrowsecurity
 AND has_table_privilege(oid,'SELECT') AND has_table_privilege(oid,'INSERT') AND has_table_privilege(oid,'UPDATE'))`

func checkProcurementGenerationSchema(ctx context.Context, q copyTaskReader) error {
	var ready bool
	if err := q.QueryRow(ctx, procurementGenerationSchemaSQL).Scan(&ready); err != nil || !ready {
		return errProcurementGenerationSchema
	}
	return nil
}

// Required since the existing OAuth/refresh statements now participate in
// the generation contract. Never start a candidate against partial schema.
func (s *Service) CheckProcurementGenerationSchema(ctx context.Context) error {
	return checkProcurementGenerationSchema(ctx, s.db)
}

// Local, server-only read authorization checkpoint. The stable generation
// protects previously confirmed mappings; an exact token fence invalidates
// an in-flight read after ordinary renewal without invalidating bindings.
// Never serialize these fields or send/log a token stamp.
type procurementStorePermit struct {
	owner, store, parent, child, site, logistic, generation string
	accessStamp, refreshStamp                               [sha256.Size]byte
	expiry                                                  time.Time
}

// No credential decryption, provider refresh, transport, API or production
// callers. A subsequent durable read executor must hold this store lock in its
// own short admission/final CAS transaction, and bind order/account/merchant
// evidence separately. A read-only store remains eligible for safe reads.
func readProcurementStorePermit(ctx context.Context, q copyTaskReader, owner, store string, scope OrderScope) (procurementStorePermit, error) {
	var p procurementStorePermit
	if ctx == nil || !validUUID(owner) || !validUUID(store) || !orderScopeValid(scope) {
		return p, ErrSiteNotAuthorized
	}
	var access, refresh []byte
	err := q.QueryRow(ctx, `SELECT c.seller_id,selected.child,c.procurement_generation::text,
 c.access_token_ciphertext,c.refresh_token_ciphertext,c.access_token_expires_at
 FROM app.meli_store_connections c
 JOIN LATERAL (SELECT min(m->>'user_id') AS child FROM jsonb_array_elements(c.marketplaces) m
 WHERE m->>'site_id'=$3 AND m->>'logistic_type'=$4 HAVING count(*)=1) selected ON true
 WHERE c.owner_user_id=$1::uuid AND c.id=$2::uuid AND c.unbound_at IS NULL AND c.archived_seller_id IS NULL
 AND c.status='connected' AND c.operations_enabled AND c.marketplaces_status='verified'
 AND c.refresh_lock IS NULL AND c.refresh_lease_until IS NULL AND c.access_token_expires_at>clock_timestamp()
 AND octet_length(c.access_token_ciphertext)>0 AND octet_length(c.refresh_token_ciphertext)>0
 AND app.procurement_marketplaces_valid(c.marketplaces,c.seller_id)
 FOR SHARE OF c`, owner, store, scope.Site, scope.Logistic).Scan(&p.parent, &p.child, &p.generation, &access, &refresh, &p.expiry)
	if errors.Is(err, pgx.ErrNoRows) {
		return procurementStorePermit{}, ErrSiteNotAuthorized
	}
	if err != nil {
		return procurementStorePermit{}, err
	}
	if err := ctx.Err(); err != nil {
		return procurementStorePermit{}, err
	}
	if !time.Now().Before(p.expiry) {
		return procurementStorePermit{}, ErrSiteNotAuthorized
	}
	p.owner, p.store, p.site, p.logistic = owner, store, scope.Site, scope.Logistic
	p.accessStamp = sha256.Sum256(access)
	p.refreshStamp = sha256.Sum256(refresh)
	p.expiry = p.expiry.UTC()
	return p, nil
}

// Exact permit for an in-flight read; no new authorization is inferred from a
// changed token, even when the underlying binding generation is preserved.
func verifyProcurementStorePermit(ctx context.Context, q copyTaskReader, p procurementStorePermit) error {
	now, err := readProcurementStorePermit(ctx, q, p.owner, p.store, OrderScope{Site: p.site, Logistic: p.logistic})
	if err != nil {
		return err
	}
	if now != p {
		return ErrBindingChanged
	}
	return nil
}
