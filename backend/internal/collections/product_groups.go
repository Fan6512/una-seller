package collections

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var ErrProductGroupConflict = errors.New("product group has been updated")
var ErrProductGroupInvalid = errors.New("invalid product group")

type ProductGroup struct {
	ID                     string               `json:"id"`
	Name                   string               `json:"name"`
	PurchaseInfo           json.RawMessage      `json:"purchase_info"`
	DefaultPurchaseCostCNY *string              `json:"default_purchase_cost_cny,omitempty"`
	DefaultPackage         json.RawMessage      `json:"default_package"`
	Revision               int64                `json:"revision"`
	FactsVersion           int64                `json:"facts_version"`
	InputDigest            string               `json:"input_digest"`
	Members                []ProductGroupMember `json:"members"`
	CreatedAt              time.Time            `json:"created_at"`
	UpdatedAt              time.Time            `json:"updated_at"`
}
type ProductGroupMember struct {
	ID              string    `json:"id"`
	SourceProductID *string   `json:"source_product_id,omitempty"`
	SourceTitle     string    `json:"source_title"`
	MainImageURL    *string   `json:"main_image_url,omitempty"`
	Lifecycle       string    `json:"lifecycle"`
	CreatedAt       time.Time `json:"created_at"`
}
type ProductGroupInput struct {
	Name                   string          `json:"name"`
	PurchaseInfo           json.RawMessage `json:"purchase_info"`
	DefaultPurchaseCostCNY *string         `json:"default_purchase_cost_cny,omitempty"`
	DefaultPackage         json.RawMessage `json:"default_package"`
	SourceProductIDs       []string        `json:"source_product_ids,omitempty"`
	ExpectedRevision       int64           `json:"expected_revision"`
}

func normalizeGroupObject(raw json.RawMessage) ([]byte, error) {
	if len(raw) == 0 {
		return []byte(`{}`), nil
	}
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil || v == nil {
		return nil, ErrProductGroupInvalid
	}
	return json.Marshal(v)
}
func validGroupCost(value string) bool {
	if !moneyPattern.MatchString(value) {
		return false
	}
	return len(strings.SplitN(value, ".", 2)[0]) <= 12
}
func (in ProductGroupInput) Validate(create bool) error {
	if strings.TrimSpace(in.Name) == "" || len([]rune(in.Name)) > 120 || in.ExpectedRevision < 0 {
		return ErrProductGroupInvalid
	}
	if _, e := normalizeGroupObject(in.PurchaseInfo); e != nil {
		return e
	}
	if _, e := normalizeGroupObject(in.DefaultPackage); e != nil {
		return e
	}
	if in.DefaultPurchaseCostCNY != nil && !validGroupCost(*in.DefaultPurchaseCostCNY) {
		return ErrProductGroupInvalid
	}
	if create {
		if len(in.SourceProductIDs) < 3 || len(in.SourceProductIDs) > 5 {
			return ErrProductGroupInvalid
		}
		seen := map[string]bool{}
		for _, id := range in.SourceProductIDs {
			if !ValidUserID(id) || seen[id] {
				return ErrProductGroupInvalid
			}
			seen[id] = true
		}
	} else if len(in.SourceProductIDs) > 0 {
		return ErrProductGroupInvalid
	}
	return nil
}
func digestGroup(name string, purchase, pack []byte, cost *string, ids []string) string {
	sort.Strings(ids)
	raw, _ := json.Marshal(struct {
		Name              string
		Purchase, Package json.RawMessage
		Cost              *string
		Members           []string
	}{name, purchase, pack, cost, ids})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func groupMembers(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, owner, id string) ([]ProductGroupMember, []string, error) {
	rows, err := q.Query(ctx, `SELECT id::text,source_product_id::text,source_title_snapshot,main_image_url_snapshot,lifecycle,created_at FROM app.product_group_members WHERE group_id=$1::uuid AND owner_user_id=$2::uuid ORDER BY created_at,id`, id, owner)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	ms := []ProductGroupMember{}
	ids := []string{}
	for rows.Next() {
		var m ProductGroupMember
		if err = rows.Scan(&m.ID, &m.SourceProductID, &m.SourceTitle, &m.MainImageURL, &m.Lifecycle, &m.CreatedAt); err != nil {
			return nil, nil, err
		}
		if m.SourceProductID == nil && m.Lifecycle == "active" {
			m.Lifecycle = "source_unavailable"
		}
		ms = append(ms, m)
		if m.SourceProductID != nil && (m.Lifecycle == "active" || m.Lifecycle == "transferred") {
			ids = append(ids, *m.SourceProductID)
		}
	}
	return ms, ids, rows.Err()
}
func (s *Store) CreateProductGroup(ctx context.Context, owner string, in ProductGroupInput) (ProductGroup, error) {
	if !ValidUserID(owner) || in.Validate(true) != nil {
		return ProductGroup{}, ErrProductGroupInvalid
	}
	purchase, _ := normalizeGroupObject(in.PurchaseInfo)
	pack, _ := normalizeGroupObject(in.DefaultPackage)
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return ProductGroup{}, err
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, `SELECT p.id::text,p.title,(SELECT image_url FROM app.source_product_images i WHERE i.source_product_id=p.id AND i.variant_id IS NULL ORDER BY CASE WHEN i.image_type='main' THEN 0 ELSE 1 END,i.image_order,i.id LIMIT 1) FROM app.source_products p WHERE p.owner_user_id=$1::uuid AND p.source_platform='amazon' AND p.id=ANY($2::uuid[]) ORDER BY p.id FOR UPDATE`, owner, in.SourceProductIDs)
	if err != nil {
		return ProductGroup{}, err
	}
	ms := []ProductGroupMember{}
	for rows.Next() {
		var m ProductGroupMember
		if err = rows.Scan(&m.SourceProductID, &m.SourceTitle, &m.MainImageURL); err != nil {
			rows.Close()
			return ProductGroup{}, err
		}
		m.Lifecycle = "active"
		ms = append(ms, m)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return ProductGroup{}, err
	}
	if len(ms) != len(in.SourceProductIDs) {
		return ProductGroup{}, ErrNotFound
	}
	var id string
	err = tx.QueryRow(ctx, `INSERT INTO app.product_groups(owner_user_id,name,purchase_info,default_purchase_cost_cny,default_package) VALUES($1::uuid,$2,$3::jsonb,$4,$5::jsonb) RETURNING id::text`, owner, strings.TrimSpace(in.Name), string(purchase), in.DefaultPurchaseCostCNY, string(pack)).Scan(&id)
	if err != nil {
		return ProductGroup{}, err
	}
	ids := []string{}
	for i := range ms {
		m := &ms[i]
		err = tx.QueryRow(ctx, `INSERT INTO app.product_group_members(group_id,owner_user_id,source_product_id,source_title_snapshot,main_image_url_snapshot) VALUES($1::uuid,$2::uuid,$3::uuid,$4,$5) RETURNING id::text,created_at`, id, owner, *m.SourceProductID, m.SourceTitle, m.MainImageURL).Scan(&m.ID, &m.CreatedAt)
		if err != nil {
			return ProductGroup{}, err
		}
		ids = append(ids, *m.SourceProductID)
	}
	_, err = tx.Exec(ctx, `UPDATE app.product_groups SET input_digest=$2 WHERE id=$1::uuid`, id, digestGroup(strings.TrimSpace(in.Name), purchase, pack, in.DefaultPurchaseCostCNY, ids))
	if err != nil {
		return ProductGroup{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return ProductGroup{}, err
	}
	return s.GetProductGroup(ctx, owner, id)
}
func (s *Store) GetProductGroup(ctx context.Context, owner, id string) (ProductGroup, error) {
	if !ValidUserID(owner) || !ValidUserID(id) {
		return ProductGroup{}, ErrNotFound
	}
	var g ProductGroup
	var p, b []byte
	err := s.DB.QueryRow(ctx, `SELECT id::text,name,purchase_info,default_purchase_cost_cny::text,default_package,revision,facts_version,input_digest,created_at,updated_at FROM app.product_groups WHERE id=$1::uuid AND owner_user_id=$2::uuid`, id, owner).Scan(&g.ID, &g.Name, &p, &g.DefaultPurchaseCostCNY, &b, &g.Revision, &g.FactsVersion, &g.InputDigest, &g.CreatedAt, &g.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ProductGroup{}, ErrNotFound
	}
	if err != nil {
		return ProductGroup{}, err
	}
	g.PurchaseInfo = json.RawMessage(p)
	g.DefaultPackage = json.RawMessage(b)
	g.Members, _, err = groupMembers(ctx, s.DB, owner, id)
	return g, err
}
func (s *Store) ListProductGroups(ctx context.Context, owner string, limit, offset int) ([]ProductGroup, error) {
	if !ValidUserID(owner) || limit < 1 || limit > 100 || offset < 0 || offset > 100000 {
		return nil, ErrProductGroupInvalid
	}
	rows, err := s.DB.Query(ctx, `SELECT id::text FROM app.product_groups WHERE owner_user_id=$1::uuid ORDER BY updated_at DESC,id LIMIT $2 OFFSET $3`, owner, limit, offset)
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	out := []ProductGroup{}
	for _, id := range ids {
		g, e := s.GetProductGroup(ctx, owner, id)
		if e != nil {
			return nil, e
		}
		out = append(out, g)
	}
	return out, nil
}
func (s *Store) UpdateProductGroup(ctx context.Context, owner, id string, in ProductGroupInput) (ProductGroup, error) {
	if !ValidUserID(owner) || !ValidUserID(id) || in.Validate(false) != nil || in.ExpectedRevision < 1 {
		return ProductGroup{}, ErrProductGroupInvalid
	}
	p, _ := normalizeGroupObject(in.PurchaseInfo)
	b, _ := normalizeGroupObject(in.DefaultPackage)
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return ProductGroup{}, err
	}
	defer tx.Rollback(ctx)
	var rev int64
	err = tx.QueryRow(ctx, `SELECT revision FROM app.product_groups WHERE id=$1::uuid AND owner_user_id=$2::uuid FOR UPDATE`, id, owner).Scan(&rev)
	if errors.Is(err, pgx.ErrNoRows) {
		return ProductGroup{}, ErrNotFound
	}
	if err != nil {
		return ProductGroup{}, err
	}
	if rev != in.ExpectedRevision {
		return ProductGroup{}, ErrProductGroupConflict
	}
	_, ids, err := groupMembers(ctx, tx, owner, id)
	if err != nil {
		return ProductGroup{}, err
	}
	digest := digestGroup(strings.TrimSpace(in.Name), p, b, in.DefaultPurchaseCostCNY, ids)
	_, err = tx.Exec(ctx, `UPDATE app.product_groups SET name=$3,purchase_info=$4::jsonb,default_purchase_cost_cny=$5,default_package=$6::jsonb,revision=revision+1,facts_version=facts_version+CASE WHEN input_digest<>$7 THEN 1 ELSE 0 END,input_digest=$7,updated_at=now() WHERE id=$1::uuid AND owner_user_id=$2::uuid AND revision=$8`, id, owner, strings.TrimSpace(in.Name), string(p), in.DefaultPurchaseCostCNY, string(b), digest, in.ExpectedRevision)
	if err != nil {
		return ProductGroup{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return ProductGroup{}, err
	}
	return s.GetProductGroup(ctx, owner, id)
}
func (s *Store) AddProductGroupMember(ctx context.Context, owner, id, source string, expected int64) (ProductGroup, error) {
	if !ValidUserID(owner) || !ValidUserID(id) || !ValidUserID(source) || expected < 1 {
		return ProductGroup{}, ErrProductGroupInvalid
	}
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return ProductGroup{}, err
	}
	defer tx.Rollback(ctx)
	var rev int64
	err = tx.QueryRow(ctx, `SELECT revision FROM app.product_groups WHERE id=$1::uuid AND owner_user_id=$2::uuid FOR UPDATE`, id, owner).Scan(&rev)
	if errors.Is(err, pgx.ErrNoRows) {
		return ProductGroup{}, ErrNotFound
	}
	if err != nil {
		return ProductGroup{}, err
	}
	if rev != expected {
		return ProductGroup{}, ErrProductGroupConflict
	}
	var n int
	err = tx.QueryRow(ctx, `SELECT count(*) FROM app.product_group_members WHERE group_id=$1::uuid AND lifecycle IN ('active','transferred')`, id).Scan(&n)
	if err != nil {
		return ProductGroup{}, err
	}
	if n >= 5 {
		return ProductGroup{}, ErrProductGroupInvalid
	}
	var title string
	var image *string
	err = tx.QueryRow(ctx, `SELECT p.title,(SELECT image_url FROM app.source_product_images i WHERE i.source_product_id=p.id AND i.variant_id IS NULL ORDER BY CASE WHEN i.image_type='main' THEN 0 ELSE 1 END,i.image_order,i.id LIMIT 1) FROM app.source_products p WHERE p.id=$1::uuid AND p.owner_user_id=$2::uuid AND p.source_platform='amazon' FOR UPDATE`, source, owner).Scan(&title, &image)
	if errors.Is(err, pgx.ErrNoRows) {
		return ProductGroup{}, ErrNotFound
	}
	if err != nil {
		return ProductGroup{}, err
	}
	var existingID, existingLifecycle string
	err = tx.QueryRow(ctx, `SELECT id::text,lifecycle FROM app.product_group_members WHERE group_id=$1::uuid AND owner_user_id=$2::uuid AND source_product_id=$3::uuid FOR UPDATE`, id, owner, source).Scan(&existingID, &existingLifecycle)
	switch {
	case err == nil && existingLifecycle != "removed":
		return ProductGroup{}, ErrProductGroupConflict
	case err == nil:
		_, err = tx.Exec(ctx, `UPDATE app.product_group_members SET lifecycle='active',source_title_snapshot=$2,main_image_url_snapshot=$3,updated_at=now() WHERE id=$1::uuid`, existingID, title, image)
	case errors.Is(err, pgx.ErrNoRows):
		_, err = tx.Exec(ctx, `INSERT INTO app.product_group_members(group_id,owner_user_id,source_product_id,source_title_snapshot,main_image_url_snapshot) VALUES($1::uuid,$2::uuid,$3::uuid,$4,$5)`, id, owner, source, title, image)
	}
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return ProductGroup{}, ErrProductGroupConflict
		}
		return ProductGroup{}, err
	}
	_, ids, err := groupMembers(ctx, tx, owner, id)
	if err != nil {
		return ProductGroup{}, err
	}
	var name string
	var p, b []byte
	var cost *string
	err = tx.QueryRow(ctx, `SELECT name,purchase_info,default_package,default_purchase_cost_cny::text FROM app.product_groups WHERE id=$1::uuid`, id).Scan(&name, &p, &b, &cost)
	if err != nil {
		return ProductGroup{}, err
	}
	_, err = tx.Exec(ctx, `UPDATE app.product_groups SET revision=revision+1,facts_version=facts_version+1,input_digest=$2,updated_at=now() WHERE id=$1::uuid`, id, digestGroup(name, p, b, cost, ids))
	if err != nil {
		return ProductGroup{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return ProductGroup{}, err
	}
	return s.GetProductGroup(ctx, owner, id)
}
func (s *Store) RemoveProductGroupMember(ctx context.Context, owner, id, member string, expected int64) error {
	if !ValidUserID(owner) || !ValidUserID(id) || !ValidUserID(member) || expected < 1 {
		return ErrProductGroupInvalid
	}
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var rev int64
	err = tx.QueryRow(ctx, `SELECT revision FROM app.product_groups WHERE id=$1::uuid AND owner_user_id=$2::uuid FOR UPDATE`, id, owner).Scan(&rev)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if rev != expected {
		return ErrProductGroupConflict
	}
	tag, err := tx.Exec(ctx, `UPDATE app.product_group_members SET lifecycle='removed',updated_at=now() WHERE id=$1::uuid AND group_id=$2::uuid AND owner_user_id=$3::uuid AND lifecycle IN ('active','transferred','source_unavailable')`, member, id, owner)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	ms, ids, err := groupMembers(ctx, tx, owner, id)
	if err != nil {
		return err
	}
	_ = ms
	var name string
	var p, b []byte
	var cost *string
	err = tx.QueryRow(ctx, `SELECT name,purchase_info,default_package,default_purchase_cost_cny::text FROM app.product_groups WHERE id=$1::uuid`, id).Scan(&name, &p, &b, &cost)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE app.product_groups SET revision=revision+1,facts_version=facts_version+1,input_digest=$2,updated_at=now() WHERE id=$1::uuid`, id, digestGroup(name, p, b, cost, ids))
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func (s *Store) DeleteProductGroup(ctx context.Context, owner, id string, expected int64) error {
	if !ValidUserID(owner) || !ValidUserID(id) || expected < 1 {
		return ErrProductGroupInvalid
	}
	tag, err := s.DB.Exec(ctx, `DELETE FROM app.product_groups WHERE id=$1::uuid AND owner_user_id=$2::uuid AND revision=$3`, id, owner, expected)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		var exists bool
		if err = s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM app.product_groups WHERE id=$1::uuid AND owner_user_id=$2::uuid)`, id, owner).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
		return ErrProductGroupConflict
	}
	return nil
}
