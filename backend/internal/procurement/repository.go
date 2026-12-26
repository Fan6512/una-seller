package procurement

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound = errors.New("procurement record not found")
	ErrConflict = errors.New("procurement record changed or is no longer authorized")
	ErrInvalid  = errors.New("invalid procurement input")
)

type Repository struct {
	db     *pgxpool.Pool
	cipher *CredentialCipher
}

func NewRepository(db *pgxpool.Pool, cipher *CredentialCipher) (*Repository, error) {
	if db == nil || cipher == nil || cipher.aead == nil {
		return nil, errors.New("procurement repository requires PostgreSQL and credential cipher")
	}
	return &Repository{db: db, cipher: cipher}, nil
}

type Account struct {
	ID, OwnerUserID, AccountName, BaseURL, Status string
	CanonicalTenant, ExternalAccountID            *string
	CredentialRevision, AuthRevision, SyncEpoch   int64
}
type Warehouse struct {
	ID   string
	Name *string
}
type MappingInput struct {
	AccountID, StoreID, ParentSellerID, SiteID, LogisticType, ChildSellerID, ItemID, VariantKey, GoodsID, GoodsSKUID, SpecSummary string
	OuterID, UnitCostCNY                                                                                                          *string
	ExpectedRevision                                                                                                              int64

	ExpectedMappingID string
}
type Lease struct {
	Joined              bool // Completion only. No token or permission to publish a snapshot.
	Token               string
	Epoch, AuthRevision int64
	Until               time.Time

	CredentialRevision int64
}
type StockRow struct {
	account                                    string
	WarehouseID                                string
	GoodsSKUID, GoodsID                        string
	OuterID, GoodsSKUWarehouseID               *string
	Stock, Available, Locked, OnWay            *int64
	ObservedAt                                 time.Time
	SyncEpoch, AuthRevision, WarehouseRevision int64
	Status                                     string
	UsableNow                                  bool
}

var sitePattern = regexp.MustCompile(`^[A-Z]{3,8}$`)
var variationPattern = regexp.MustCompile(`^variation:[0-9]+$`)
var moneyPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,13})(\.[0-9]{1,2})?$`)

func validID(s string) bool {
	return s != "" && len(s) <= 128 && utf8.ValidString(s) && strings.IndexFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0
}
func validBaseURL(raw string) bool {
	return raw == "https://jiahong.huoxiaoyi.com/api/open/developer_platform"
}
func scanAccount(row pgx.Row) (Account, error) {
	var a Account
	e := row.Scan(&a.ID, &a.OwnerUserID, &a.AccountName, &a.BaseURL, &a.CanonicalTenant, &a.ExternalAccountID, &a.Status, &a.CredentialRevision, &a.AuthRevision, &a.SyncEpoch)
	if errors.Is(e, pgx.ErrNoRows) {
		return Account{}, ErrNotFound
	}
	return a, e
}
func (r *Repository) CreatePendingAccount(ctx context.Context, owner, name, baseURL string) (Account, error) {
	if strings.TrimSpace(name) == "" || len(name) > 120 || !validBaseURL(baseURL) {
		return Account{}, ErrInvalid
	}
	tx, ctx, release, err := r.beginBounded(ctx)
	if err != nil {
		return Account{}, err
	}
	defer release()
	a, err := scanAccount(tx.QueryRow(ctx, `INSERT INTO app.procurement_accounts(owner_user_id,provider,account_name,base_url,status) SELECT id,'hxy',$2,$3,'pending' FROM app.users WHERE id=$1::uuid RETURNING id::text,owner_user_id::text,account_name,base_url,canonical_tenant,external_account_id,status,credential_revision,auth_revision,sync_epoch`, owner, name, baseURL))
	if err != nil {
		return Account{}, err
	}
	if err = commitBounded(ctx, tx); err != nil {
		return a, err
	}
	return a, nil
}
func (r *Repository) GetAccount(ctx context.Context, owner, id string) (Account, error) {
	tx, ctx, release, err := r.beginBounded(ctx)
	if err != nil {
		return Account{}, err
	}
	defer release()
	a, err := scanAccount(tx.QueryRow(ctx, `SELECT id::text,owner_user_id::text,account_name,base_url,canonical_tenant,external_account_id,status,credential_revision,auth_revision,sync_epoch FROM app.procurement_accounts WHERE owner_user_id=$1::uuid AND id=$2::uuid AND EXISTS (SELECT 1 FROM app.users u WHERE u.id=$1::uuid)`, owner, id))
	return a, err
}
func (r *Repository) ActivateAccount(ctx context.Context, owner, id string, expected int64, tenant, externalID, secret string) (Account, error) {
	if !validID(tenant) || !validID(externalID) || len(secret) == 0 || len(secret) > 8000 || expected < 1 {
		return Account{}, ErrInvalid
	}
	ciphertext, e := r.cipher.Seal(owner, id, secret)
	if e != nil {
		return Account{}, e
	}
	tx, ctx, release, e := r.beginBounded(ctx)
	if e != nil {
		return Account{}, e
	}
	defer release()
	a, e := scanAccount(tx.QueryRow(ctx, `UPDATE app.procurement_accounts SET canonical_tenant=COALESCE(canonical_tenant,$4),external_account_id=COALESCE(external_account_id,$5),encrypted_credentials=$6,key_id=$7,status='active',credential_revision=credential_revision+1,auth_revision=auth_revision+1,lease_token=NULL,lease_until=NULL,sync_epoch=sync_epoch+1,updated_at=clock_timestamp() WHERE id=$2::uuid AND owner_user_id=$1::uuid AND credential_revision=$3 AND (canonical_tenant IS NULL OR canonical_tenant=$4) AND (external_account_id IS NULL OR external_account_id=$5) AND status IN ('pending','active','disconnected') AND EXISTS (SELECT 1 FROM app.users u WHERE u.id=$1::uuid) RETURNING id::text,owner_user_id::text,account_name,base_url,canonical_tenant,external_account_id,status,credential_revision,auth_revision,sync_epoch`, owner, id, expected, tenant, externalID, ciphertext, r.cipher.keyID))
	var pgErr *pgconn.PgError
	if errors.Is(e, ErrNotFound) || (errors.As(e, &pgErr) && pgErr.Code == "23505") {
		return Account{}, ErrConflict
	}
	if e != nil {
		return Account{}, errors.New("procurement account activation failed")
	}
	if e = commitBounded(ctx, tx); e != nil {
		return a, e
	}
	return a, nil
}
func (r *Repository) DisconnectAccount(ctx context.Context, owner, id string, expected int64) error {
	if expected < 1 {
		return ErrInvalid
	}
	tx, ctx, release, e := r.beginBounded(ctx)
	if e != nil {
		return e
	}
	defer release()
	tag, e := tx.Exec(ctx, `UPDATE app.procurement_accounts SET status='disconnected',encrypted_credentials=NULL,key_id=NULL,credential_revision=credential_revision+1,auth_revision=auth_revision+1,lease_token=NULL,lease_until=NULL,sync_epoch=sync_epoch+1,updated_at=clock_timestamp() WHERE id=$2::uuid AND owner_user_id=$1::uuid AND credential_revision=$3`, owner, id, expected)
	if e != nil {
		return e
	}
	if tag.RowsAffected() == 0 {
		return ErrConflict
	}
	return commitBounded(ctx, tx)
}
func (r *Repository) UpsertWarehouses(ctx context.Context, owner, accountID string, lease Lease, items []Warehouse) error {
	if lease.AuthRevision < 1 || lease.CredentialRevision < 1 || lease.Epoch < 1 || lease.Token == "" || len(items) > 300 {
		return ErrInvalid
	}
	ws := append([]Warehouse(nil), items...)
	sort.Slice(ws, func(i, j int) bool { return ws[i].ID < ws[j].ID })
	for i, w := range ws {
		if !validID(w.ID) || (w.Name != nil && len(*w.Name) > 240) || (i > 0 && ws[i-1].ID == w.ID) {
			return ErrInvalid
		}
	}
	tx, ctx, release, e := r.beginBounded(ctx)
	if e != nil {
		return e
	}
	defer release()
	var status string
	var auth int64
	e = tx.QueryRow(ctx, `SELECT status,auth_revision FROM app.procurement_accounts WHERE id=$1::uuid AND owner_user_id=$2::uuid AND lease_token=$3::uuid AND sync_epoch=$4 AND credential_revision=$5 AND lease_until>clock_timestamp() AND EXISTS (SELECT 1 FROM app.users u WHERE u.id=$2::uuid) FOR UPDATE`, accountID, owner, lease.Token, lease.Epoch, lease.CredentialRevision).Scan(&status, &auth)
	if errors.Is(e, pgx.ErrNoRows) {
		return ErrConflict
	}
	if e != nil {
		return e
	}
	if status != "active" || auth != lease.AuthRevision {
		return ErrConflict
	}
	for _, w := range ws {
		_, e = tx.Exec(ctx, `INSERT INTO app.procurement_warehouses(account_id,warehouse_id,name,status,revision,observed_at,auth_revision) VALUES($1::uuid,$2,$3,'active',1,clock_timestamp(),$4) ON CONFLICT(account_id,warehouse_id) DO UPDATE SET name=EXCLUDED.name,status='active',revision=CASE WHEN (procurement_warehouses.status,procurement_warehouses.auth_revision) IS DISTINCT FROM ('active',EXCLUDED.auth_revision) THEN procurement_warehouses.revision+1 ELSE procurement_warehouses.revision END,observed_at=EXCLUDED.observed_at,auth_revision=EXCLUDED.auth_revision`, accountID, w.ID, w.Name, auth)
		if e != nil {
			return e
		}
	}
	return finishLease(ctx, tx, accountID, lease, "", "", "directory")
}
func (r *Repository) ConfirmMapping(ctx context.Context, owner, confirmedBy string, in MappingInput, evidence mappingEvidence) (string, error) {
	if confirmedBy != owner || !evidence.matches(in) || in.ExpectedRevision < 0 || (in.ExpectedRevision == 0) != (in.ExpectedMappingID == "") || !sitePattern.MatchString(in.SiteID) || !validID(in.ParentSellerID) || !validID(in.ChildSellerID) || !validID(in.ItemID) || !validID(in.GoodsID) || !validID(in.GoodsSKUID) || !validID(in.VariantKey) || (in.VariantKey != "single" && !variationPattern.MatchString(in.VariantKey)) || !validID(in.LogisticType) || len(in.LogisticType) > 40 || len(in.SpecSummary) > 1024 || (in.OuterID != nil && !validID(*in.OuterID)) || (in.UnitCostCNY != nil && !moneyPattern.MatchString(*in.UnitCostCNY)) {
		return "", ErrInvalid
	}
	tx, ctx, release, e := r.beginBounded(ctx)
	if e != nil {
		return "", e
	}
	defer release()
	var raw []byte
	e = tx.QueryRow(ctx, `SELECT marketplaces FROM app.meli_store_connections WHERE id=$1::uuid AND refresh_lock IS NULL AND operations_enabled AND procurement_generation::text=$4 AND owner_user_id=$2::uuid AND seller_id=$3 AND status='connected' AND marketplaces_status='verified' AND access_token_expires_at>clock_timestamp() FOR UPDATE`, in.StoreID, owner, in.ParentSellerID, evidence.storeGeneration).Scan(&raw)
	if errors.Is(e, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if e != nil {
		return "", e
	}
	var markets []struct {
		UserID       json.Number `json:"user_id"`
		SiteID       string      `json:"site_id"`
		LogisticType string      `json:"logistic_type"`
	}
	if json.Unmarshal(raw, &markets) != nil {
		return "", ErrConflict
	}
	ok := false
	for _, m := range markets {
		if m.UserID.String() == in.ChildSellerID && m.SiteID != in.SiteID {
			return "", ErrConflict
		}
		if m.SiteID == in.SiteID && m.LogisticType == in.LogisticType {
			if ok || m.UserID.String() != in.ChildSellerID {
				return "", ErrConflict
			}
			ok = true
		}
	}
	if !ok {
		return "", ErrConflict
	}
	var status string
	var auth int64
	e = tx.QueryRow(ctx, `SELECT status,auth_revision FROM app.procurement_accounts WHERE id=$1::uuid AND owner_user_id=$2::uuid AND canonical_tenant=$3 AND external_account_id=$4 AND EXISTS (SELECT 1 FROM app.users u WHERE u.id=$2::uuid) FOR UPDATE`, in.AccountID, owner, evidence.tenant, evidence.customer).Scan(&status, &auth)
	if errors.Is(e, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if e != nil {
		return "", e
	}
	if status != "active" || auth != evidence.authRevision {
		return "", ErrConflict
	}
	var identityConflict bool
	e = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM app.warehouse_stock_cache WHERE account_id=$1::uuid AND goods_sku_id=$2 AND goods_id<>$3 UNION ALL SELECT 1 FROM app.warehouse_sku_mapping WHERE account_id=$1::uuid AND goods_sku_id=$2 AND goods_id<>$3 AND status='confirmed')`, in.AccountID, in.GoodsSKUID, in.GoodsID).Scan(&identityConflict)
	if e != nil {
		return "", e
	}
	if identityConflict {
		return "", ErrConflict
	}
	var oldID string
	var rev int64
	e = tx.QueryRow(ctx, `SELECT id::text,revision FROM app.warehouse_sku_mapping WHERE account_id=$1::uuid AND parent_seller_id=$2 AND site_id=$3 AND logistic_type=$4 AND child_seller_id=$5 AND item_id=$6 AND variant_key=$7 AND status='confirmed' FOR UPDATE`, in.AccountID, in.ParentSellerID, in.SiteID, in.LogisticType, in.ChildSellerID, in.ItemID, in.VariantKey).Scan(&oldID, &rev)
	if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		return "", e
	}
	if errors.Is(e, pgx.ErrNoRows) {
		if in.ExpectedRevision != 0 {
			return "", ErrConflict
		}
	} else {
		if rev != in.ExpectedRevision || oldID != in.ExpectedMappingID {
			return "", ErrConflict
		}
		if _, e = tx.Exec(ctx, `UPDATE app.warehouse_sku_mapping SET status='invalid',revision=revision+1 WHERE id=$1::uuid`, oldID); e != nil {
			return "", e
		}
	}
	var id string
	e = tx.QueryRow(ctx, `INSERT INTO app.warehouse_sku_mapping(account_id,store_id,parent_seller_id,site_id,logistic_type,child_seller_id,item_id,variant_key,goods_id,goods_sku_id,spec_summary,outer_id,unit_ratio,unit_cost_cny,status,confirmed_by,confirmed_at,revision,auth_revision,store_generation) VALUES($1::uuid,$2::uuid,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,1,$13::text::numeric,'confirmed',$14::uuid,clock_timestamp(),$16,$15,$17::uuid) RETURNING id::text`, in.AccountID, in.StoreID, in.ParentSellerID, in.SiteID, in.LogisticType, in.ChildSellerID, in.ItemID, in.VariantKey, in.GoodsID, in.GoodsSKUID, in.SpecSummary, in.OuterID, in.UnitCostCNY, confirmedBy, auth, rev+1, evidence.storeGeneration).Scan(&id)
	if e != nil {
		return "", e
	}
	if e = commitBounded(ctx, tx); e != nil {
		return id, e
	}
	return id, nil
}
func (r *Repository) AcquireSyncLease(ctx context.Context, owner, accountID string, ttl time.Duration) (Lease, error) {
	if ttl < time.Millisecond || ttl > 20*time.Second {
		return Lease{}, ErrInvalid
	}
	tx, ctx, release, e := r.beginBounded(ctx)
	if e != nil {
		return Lease{}, e
	}
	defer release()
	var abandoned bool
	e = tx.QueryRow(ctx, `SELECT lease_token IS NOT NULL FROM app.procurement_accounts WHERE id=$1::uuid AND owner_user_id=$2::uuid AND status='active' AND (lease_until IS NULL OR lease_until<=clock_timestamp()) AND EXISTS (SELECT 1 FROM app.users u WHERE u.id=$2::uuid) FOR UPDATE`, accountID, owner).Scan(&abandoned)
	if errors.Is(e, pgx.ErrNoRows) {
		return Lease{}, ErrConflict
	}
	if e != nil {
		return Lease{}, e
	}
	if abandoned {
		if _, e = tx.Exec(ctx, `UPDATE app.warehouse_stock_cache SET status='stale' WHERE account_id=$1::uuid`, accountID); e != nil {
			return Lease{}, e
		}
	}
	var l Lease
	e = tx.QueryRow(ctx, `UPDATE app.procurement_accounts SET lease_token=gen_random_uuid(),lease_until=clock_timestamp()+($3::bigint*interval '1 millisecond'),sync_epoch=sync_epoch+1,updated_at=clock_timestamp() WHERE id=$1::uuid AND owner_user_id=$2::uuid AND status='active' AND (lease_until IS NULL OR lease_until<=clock_timestamp()) RETURNING lease_token::text,sync_epoch,auth_revision,lease_until,credential_revision`, accountID, owner, ttl.Milliseconds()).Scan(&l.Token, &l.Epoch, &l.AuthRevision, &l.Until, &l.CredentialRevision)
	if errors.Is(e, pgx.ErrNoRows) {
		return Lease{}, ErrConflict
	}
	if e != nil {
		return Lease{}, e
	}
	if e = commitBounded(ctx, tx); e != nil {
		return l, e
	}
	return l, nil
}
func qtyOK(v *int64) bool { return v == nil || *v >= 0 }
func (r *Repository) PublishWarehouseSnapshot(ctx context.Context, owner, accountID, warehouseID string, lease Lease, warehouseRevision int64, items []StockRow, complete bool) error {
	return r.publishSnapshot(ctx, owner, accountID, warehouseID, "", lease, warehouseRevision, items, complete)
}

func (r *Repository) PublishSKU(ctx context.Context, owner, accountID, warehouseID, sku string, lease Lease, warehouseRevision int64, items []StockRow, complete bool) error {
	if !validID(sku) || len(items) > 1 {
		return ErrInvalid
	}
	return r.publishSnapshot(ctx, owner, accountID, warehouseID, sku, lease, warehouseRevision, items, complete)
}

func (r *Repository) publishSnapshot(ctx context.Context, owner, accountID, warehouseID, targetSKU string, lease Lease, warehouseRevision int64, items []StockRow, complete bool) error {
	if !validID(warehouseID) || lease.Token == "" || lease.Epoch < 1 || lease.AuthRevision < 1 || lease.CredentialRevision < 1 || warehouseRevision < 1 || len(items) > 300 {
		return ErrInvalid
	}
	seen := map[string]bool{}
	for _, x := range items {
		if (targetSKU != "" && x.GoodsSKUID != targetSKU) || !validID(x.GoodsSKUID) || !validID(x.GoodsID) || seen[x.GoodsSKUID] || (x.OuterID != nil && !validID(*x.OuterID)) || (x.GoodsSKUWarehouseID != nil && !validID(*x.GoodsSKUWarehouseID)) || !qtyOK(x.Stock) || !qtyOK(x.Available) || !qtyOK(x.Locked) || !qtyOK(x.OnWay) || (complete && x.Available == nil) {
			return ErrInvalid
		}
		seen[x.GoodsSKUID] = true
	}
	tx, ctx, release, e := r.beginBounded(ctx)
	if e != nil {
		return e
	}
	defer release()
	var status string
	var epoch, auth, credential int64
	var token *string
	var live bool
	e = tx.QueryRow(ctx, `SELECT status,sync_epoch,auth_revision,lease_token::text,COALESCE(lease_until>clock_timestamp(),false),credential_revision FROM app.procurement_accounts WHERE id=$1::uuid AND owner_user_id=$2::uuid AND EXISTS (SELECT 1 FROM app.users u WHERE u.id=$2::uuid) FOR UPDATE`, accountID, owner).Scan(&status, &epoch, &auth, &token, &live, &credential)
	if errors.Is(e, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if e != nil {
		return e
	}
	if status != "active" || token == nil || *token != lease.Token || epoch != lease.Epoch || auth != lease.AuthRevision || credential != lease.CredentialRevision || !live {
		return ErrConflict
	}
	var whStatus string
	var rev, whAuth int64
	e = tx.QueryRow(ctx, `SELECT status,revision,auth_revision FROM app.procurement_warehouses WHERE account_id=$1::uuid AND warehouse_id=$2 FOR UPDATE`, accountID, warehouseID).Scan(&whStatus, &rev, &whAuth)
	if errors.Is(e, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if e != nil {
		return e
	}
	if whStatus != "active" || rev != warehouseRevision || whAuth != auth {
		return ErrConflict
	}
	if !complete {
		if _, e = tx.Exec(ctx, `UPDATE app.warehouse_stock_cache SET status='stale' WHERE account_id=$1::uuid AND warehouse_id=$2 AND ($3::text='' OR goods_sku_id=$3)`, accountID, warehouseID, targetSKU); e != nil {
			return e
		}
		return finishLease(ctx, tx, accountID, lease, warehouseID, targetSKU, "stale")
	}
	ordered := append([]StockRow(nil), items...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].GoodsSKUID < ordered[j].GoodsSKUID })
	for _, x := range ordered {
		var conflict bool
		e = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM app.warehouse_stock_cache WHERE account_id=$1::uuid AND goods_sku_id=$2 AND goods_id<>$3 UNION ALL SELECT 1 FROM app.warehouse_sku_mapping WHERE account_id=$1::uuid AND goods_sku_id=$2 AND goods_id<>$3 AND status='confirmed')`, accountID, x.GoodsSKUID, x.GoodsID).Scan(&conflict)
		if e != nil {
			return e
		}
		if conflict {
			if _, e = tx.Exec(ctx, `UPDATE app.warehouse_stock_cache SET status='stale' WHERE account_id=$1::uuid AND warehouse_id=$2 AND ($3::text='' OR goods_sku_id=$3)`, accountID, warehouseID, targetSKU); e != nil {
				return e
			}
			if e = finishLease(ctx, tx, accountID, lease, warehouseID, targetSKU, "identity_conflict"); e != nil {
				return e
			}
			return ErrConflict
		}
	}
	for _, x := range ordered {
		_, e = tx.Exec(ctx, `INSERT INTO app.warehouse_stock_cache(account_id,warehouse_id,goods_sku_id,goods_id,outer_id,goods_sku_warehouse_id,stock,available,locked,on_way,observed_at,sync_epoch,auth_revision,warehouse_revision,status) VALUES($1::uuid,$2,$3,$4,$5,$6,$7,$8,$9,$10,clock_timestamp(),$11,$12,$13,'current') ON CONFLICT(account_id,warehouse_id,goods_sku_id) DO UPDATE SET goods_id=EXCLUDED.goods_id,outer_id=EXCLUDED.outer_id,goods_sku_warehouse_id=EXCLUDED.goods_sku_warehouse_id,stock=EXCLUDED.stock,available=EXCLUDED.available,locked=EXCLUDED.locked,on_way=EXCLUDED.on_way,observed_at=EXCLUDED.observed_at,sync_epoch=EXCLUDED.sync_epoch,auth_revision=EXCLUDED.auth_revision,warehouse_revision=EXCLUDED.warehouse_revision,status='current'`, accountID, warehouseID, x.GoodsSKUID, x.GoodsID, x.OuterID, x.GoodsSKUWarehouseID, x.Stock, x.Available, x.Locked, x.OnWay, lease.Epoch, auth, warehouseRevision)
		if e != nil {
			return e
		}
	}
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	_, e = tx.Exec(ctx, `UPDATE app.warehouse_stock_cache SET status='stale' WHERE account_id=$1::uuid AND warehouse_id=$2 AND NOT(goods_sku_id=ANY($3::text[])) AND ($4::text='' OR goods_sku_id=$4)`, accountID, warehouseID, ids, targetSKU)
	if e != nil {
		return e
	}
	return finishLease(ctx, tx, accountID, lease, warehouseID, targetSKU, "published")
}

func finishLease(ctx context.Context, tx pgx.Tx, accountID string, lease Lease, warehouseID, sku, outcome string) error {
	tag, err := tx.Exec(ctx, `UPDATE app.procurement_accounts SET lease_token=NULL,lease_until=NULL,last_sync_receipt=jsonb_build_object('token',$2::uuid,'epoch',$3::bigint,'auth_revision',$4::bigint,'warehouse',$5::text,'sku',$6::text,'outcome',$7::text,'credential_revision',$8::bigint) WHERE id=$1::uuid AND lease_token=$2::uuid AND sync_epoch=$3 AND auth_revision=$4 AND credential_revision=$8 AND lease_until>clock_timestamp()`, accountID, lease.Token, lease.Epoch, lease.AuthRevision, warehouseID, sku, outcome, lease.CredentialRevision)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrConflict
	}
	return commitBounded(ctx, tx)
}

// ListStock is an account-scoped diagnostic read; order candidates must use ListMappedStock.
func (r *Repository) ListStock(ctx context.Context, owner, accountID, sku string, maxAge time.Duration) ([]StockRow, error) {
	if !validID(sku) || maxAge <= 0 || maxAge > 5*time.Minute {
		return nil, ErrInvalid
	}
	tx, ctx, release, e := r.beginBounded(ctx)
	if e != nil {
		return nil, e
	}
	defer release()
	rows, e := tx.Query(ctx, `SELECT c.warehouse_id,c.goods_sku_id,c.goods_id,c.outer_id,c.goods_sku_warehouse_id,c.stock,c.available,c.locked,c.on_way,c.observed_at,c.sync_epoch,c.auth_revision,c.warehouse_revision,c.status,(c.status='current' AND a.status='active' AND a.lease_token IS NULL AND w.status='active' AND c.auth_revision=a.auth_revision AND c.auth_revision=w.auth_revision AND c.warehouse_revision=w.revision AND c.observed_at>=clock_timestamp()-($4::bigint*interval '1 millisecond')) FROM app.warehouse_stock_cache c JOIN app.procurement_accounts a ON a.id=c.account_id JOIN app.procurement_warehouses w ON w.account_id=c.account_id AND w.warehouse_id=c.warehouse_id WHERE a.owner_user_id=$1::uuid AND c.account_id=$2::uuid AND c.goods_sku_id=$3 AND EXISTS (SELECT 1 FROM app.users u WHERE u.id=$1::uuid) ORDER BY c.warehouse_id`, owner, accountID, sku, maxAge.Milliseconds())
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []StockRow{}
	for rows.Next() {
		var x StockRow
		x.account = accountID
		if e = rows.Scan(&x.WarehouseID, &x.GoodsSKUID, &x.GoodsID, &x.OuterID, &x.GoodsSKUWarehouseID, &x.Stock, &x.Available, &x.Locked, &x.OnWay, &x.ObservedAt, &x.SyncEpoch, &x.AuthRevision, &x.WarehouseRevision, &x.Status, &x.UsableNow); e != nil {
			return nil, e
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
