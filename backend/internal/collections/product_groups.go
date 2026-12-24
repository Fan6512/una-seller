package collections

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrProductGroupConflict  = errors.New("product group has been updated")
	ErrSourceAlreadyGrouped  = errors.New("source product already belongs to an active product group")
	ErrSourceAlreadyPromoted = errors.New("source product has already been promoted to the product box")
	ErrProductGroupInvalid   = errors.New("invalid product group")
	groupDimensionPattern    = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})(\.[0-9]{1,3})?$`)
)

type SourceAlreadyGroupedError struct {
	SourceProductID string
}

func (e *SourceAlreadyGroupedError) Error() string {
	return ErrSourceAlreadyGrouped.Error()
}

func (e *SourceAlreadyGroupedError) Unwrap() error {
	return ErrSourceAlreadyGrouped
}

type SourceAlreadyPromotedError struct {
	SourceProductID string
}

func (e *SourceAlreadyPromotedError) Error() string {
	return ErrSourceAlreadyPromoted.Error()
}

func (e *SourceAlreadyPromotedError) Unwrap() error {
	return ErrSourceAlreadyPromoted
}

type ProductGroup struct {
	ID                        string               `json:"id"`
	Name                      string               `json:"name"`
	ProcurementRawText        string               `json:"procurement_raw_text"`
	ProcurementConfirmedFacts json.RawMessage      `json:"procurement_confirmed_facts"`
	PackageWeightG            *string              `json:"package_weight_g,omitempty"`
	PackageLengthCM           *string              `json:"package_length_cm,omitempty"`
	PackageWidthCM            *string              `json:"package_width_cm,omitempty"`
	PackageHeightCM           *string              `json:"package_height_cm,omitempty"`
	PurchaseCostCNY           *string              `json:"purchase_cost_cny,omitempty"`
	Candidates                json.RawMessage      `json:"candidates"`
	InputDigest               string               `json:"input_digest"`
	Revision                  int64                `json:"revision"`
	FactsVersion              int64                `json:"facts_version"`
	Members                   []ProductGroupMember `json:"members"`
	CreatedAt                 time.Time            `json:"created_at"`
	UpdatedAt                 time.Time            `json:"updated_at"`
}

type ProductGroupMember struct {
	ID              string    `json:"id"`
	SourceProductID *string   `json:"source_product_id,omitempty"`
	WorkingDraftID  *string   `json:"working_draft_id,omitempty"`
	SourceTitle     string    `json:"source_title"`
	MainImageURL    *string   `json:"main_image_url,omitempty"`
	Lifecycle       string    `json:"lifecycle"`
	CreatedAt       time.Time `json:"created_at"`
}

type ProductGroupInput struct {
	Name                      string          `json:"name"`
	ProcurementRawText        string          `json:"procurement_raw_text"`
	ProcurementConfirmedFacts json.RawMessage `json:"procurement_confirmed_facts"`
	PackageWeightG            *string         `json:"package_weight_g,omitempty"`
	PackageLengthCM           *string         `json:"package_length_cm,omitempty"`
	PackageWidthCM            *string         `json:"package_width_cm,omitempty"`
	PackageHeightCM           *string         `json:"package_height_cm,omitempty"`
	PurchaseCostCNY           *string         `json:"purchase_cost_cny,omitempty"`
	SourceProductIDs          []string        `json:"source_product_ids,omitempty"`
	ExpectedRevision          int64           `json:"expected_revision"`
}

func normalizeGroupObject(raw json.RawMessage) ([]byte, error) {
	if len(raw) == 0 {
		return []byte(`{}`), nil
	}
	var value map[string]json.RawMessage
	if err := json.Unmarshal(raw, &value); err != nil || value == nil {
		return nil, ErrProductGroupInvalid
	}
	// Preserve exact numeric tokens in confirmed facts; decoding through
	// map[string]any would round large integers through float64.
	return json.Marshal(value)
}

func validGroupDimension(value *string) bool {
	return value == nil || groupDimensionPattern.MatchString(*value)
}

func validGroupCost(value *string) bool {
	if value == nil {
		return true
	}
	if !moneyPattern.MatchString(*value) {
		return false
	}
	return len(strings.SplitN(*value, ".", 2)[0]) <= 12
}

func (in ProductGroupInput) Validate(create bool) error {
	if strings.TrimSpace(in.Name) == "" || len([]rune(in.Name)) > 120 ||
		len([]rune(in.ProcurementRawText)) > 20000 || in.ExpectedRevision < 0 {
		return ErrProductGroupInvalid
	}
	if _, err := normalizeGroupObject(in.ProcurementConfirmedFacts); err != nil {
		return err
	}
	if !validGroupDimension(in.PackageWeightG) ||
		!validGroupDimension(in.PackageLengthCM) ||
		!validGroupDimension(in.PackageWidthCM) ||
		!validGroupDimension(in.PackageHeightCM) ||
		!validGroupCost(in.PurchaseCostCNY) {
		return ErrProductGroupInvalid
	}
	if create {
		if len(in.SourceProductIDs) < 3 || len(in.SourceProductIDs) > 5 {
			return ErrProductGroupInvalid
		}
		seen := make(map[string]bool, len(in.SourceProductIDs))
		for _, id := range in.SourceProductIDs {
			if !ValidUserID(id) || seen[id] {
				return ErrProductGroupInvalid
			}
			seen[id] = true
		}
	} else if len(in.SourceProductIDs) > 0 || in.ExpectedRevision < 1 {
		return ErrProductGroupInvalid
	}
	return nil
}

type productGroupQuerier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

type ProductGroupSourceInput struct {
	ID           string          `json:"id"`
	Title        string          `json:"title"`
	Description  string          `json:"description"`
	BulletPoints json.RawMessage `json:"bullet_points"`
}

type ProductGroupFacts struct {
	Name    string
	RawText string
	Facts   json.RawMessage
	Weight  *string
	Length  *string
	Width   *string
	Height  *string
	Cost    *string
	Members []ProductGroupSourceInput
}

func readProductGroupFacts(ctx context.Context, queryer productGroupQuerier, owner, groupID string) (ProductGroupFacts, error) {
	var name, rawText string
	var facts []byte
	var weight, length, width, height, cost *string
	err := queryer.QueryRow(ctx, `
		SELECT name,procurement_raw_text,procurement_confirmed_facts,
			package_weight_g::text,package_length_cm::text,package_width_cm::text,
			package_height_cm::text,purchase_cost_cny::text
		FROM app.product_groups WHERE id=$1::uuid AND owner_user_id=$2::uuid
	`, groupID, owner).Scan(&name, &rawText, &facts, &weight, &length, &width, &height, &cost)
	if errors.Is(err, pgx.ErrNoRows) {
		return ProductGroupFacts{}, ErrNotFound
	}
	if err != nil {
		return ProductGroupFacts{}, err
	}

	rows, err := queryer.Query(ctx, `
		SELECT p.id::text,p.title,COALESCE(p.description,''),
			COALESCE(p.bullet_points,'[]'::jsonb)
		FROM app.product_group_members m
		JOIN app.source_products p ON p.id=m.source_product_id AND p.owner_user_id=m.owner_user_id
		WHERE m.group_id=$1::uuid AND m.owner_user_id=$2::uuid
			AND m.lifecycle='active'
		ORDER BY p.id
	`, groupID, owner)
	if err != nil {
		return ProductGroupFacts{}, err
	}
	defer rows.Close()
	members := make([]ProductGroupSourceInput, 0)
	for rows.Next() {
		var member ProductGroupSourceInput
		if err = rows.Scan(&member.ID, &member.Title, &member.Description, &member.BulletPoints); err != nil {
			return ProductGroupFacts{}, err
		}
		if len(member.BulletPoints) == 0 {
			member.BulletPoints = json.RawMessage("[]")
		}
		members = append(members, member)
	}
	if err = rows.Err(); err != nil {
		return ProductGroupFacts{}, err
	}

	return ProductGroupFacts{name, rawText, facts, weight, length, width, height, cost, members}, nil
}

func productGroupInputDigest(ctx context.Context, queryer productGroupQuerier, owner, groupID string) (string, error) {
	facts, err := readProductGroupFacts(ctx, queryer, owner, groupID)
	if err != nil {
		return "", err
	}
	return facts.digest()
}

func (facts ProductGroupFacts) digest() (string, error) {
	payload, err := json.Marshal(facts)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:]), nil
}

func groupMembers(ctx context.Context, queryer productGroupQuerier, owner, groupID string) ([]ProductGroupMember, []string, error) {
	rows, err := queryer.Query(ctx, `SELECT m.id::text,m.source_product_id::text,
		m.working_draft_source_product_id::text,COALESCE(p.title,m.source_title_snapshot),
		COALESCE((SELECT i.image_url FROM app.source_product_images i
			WHERE i.source_product_id=p.id AND i.variant_id IS NULL
			ORDER BY CASE WHEN i.image_type='main' THEN 0 ELSE 1 END,i.image_order,i.id LIMIT 1),
			m.main_image_url_snapshot),
		m.lifecycle,m.created_at
		FROM app.product_group_members m
		LEFT JOIN app.source_products p
			ON p.id=m.source_product_id AND p.owner_user_id=m.owner_user_id
		WHERE m.group_id=$1::uuid AND m.owner_user_id=$2::uuid
		ORDER BY m.created_at,m.id`, groupID, owner)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	members := make([]ProductGroupMember, 0)
	inputIDs := make([]string, 0)
	for rows.Next() {
		var member ProductGroupMember
		if err = rows.Scan(&member.ID, &member.SourceProductID, &member.WorkingDraftID,
			&member.SourceTitle, &member.MainImageURL, &member.Lifecycle, &member.CreatedAt); err != nil {
			return nil, nil, err
		}
		if member.SourceProductID == nil && member.Lifecycle == "active" {
			member.Lifecycle = "source_unavailable"
		}
		members = append(members, member)
		if member.SourceProductID != nil && member.Lifecycle == "active" {
			inputIDs = append(inputIDs, *member.SourceProductID)
		}
	}
	return members, inputIDs, rows.Err()
}

func isSourceAlreadyGrouped(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" &&
		pgErr.ConstraintName == "product_group_members_source_active_unique"
}

func (s *Store) CreateProductGroup(ctx context.Context, owner string, in ProductGroupInput) (ProductGroup, error) {
	if !ValidUserID(owner) || in.Validate(true) != nil {
		return ProductGroup{}, ErrProductGroupInvalid
	}
	facts, _ := normalizeGroupObject(in.ProcurementConfirmedFacts)
	name := strings.TrimSpace(in.Name)

	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return ProductGroup{}, err
	}
	defer tx.Rollback(ctx)

	rows, err := tx.Query(ctx, `SELECT p.id::text,d.source_product_id::text,p.title,
		(SELECT image_url FROM app.source_product_images i
		 WHERE i.source_product_id=p.id AND i.variant_id IS NULL
		 ORDER BY CASE WHEN i.image_type='main' THEN 0 ELSE 1 END,i.image_order,i.id LIMIT 1)
		FROM app.source_products p
		LEFT JOIN app.collection_working_drafts d
		  ON d.source_product_id=p.id AND d.owner_user_id=p.owner_user_id
		WHERE p.owner_user_id=$1::uuid AND p.source_platform='amazon'
		  AND p.id=ANY($2::uuid[])
		ORDER BY p.id FOR UPDATE OF p`, owner, in.SourceProductIDs)
	if err != nil {
		return ProductGroup{}, err
	}
	members := make([]ProductGroupMember, 0, len(in.SourceProductIDs))
	for rows.Next() {
		var member ProductGroupMember
		if err = rows.Scan(&member.SourceProductID, &member.WorkingDraftID,
			&member.SourceTitle, &member.MainImageURL); err != nil {
			rows.Close()
			return ProductGroup{}, err
		}
		member.Lifecycle = "active"
		members = append(members, member)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return ProductGroup{}, err
	}
	if len(members) != len(in.SourceProductIDs) {
		return ProductGroup{}, ErrNotFound
	}

	// Promote locks the source row before inserting OwnProduct. The source rows
	// above are already locked in this transaction, so this check serializes
	// CreateProductGroup against Promote and rejects the whole batch atomically.
	var promotedSourceID string
	err = tx.QueryRow(ctx, `SELECT source_product_id::text FROM app.own_products
		WHERE owner_user_id=$1::uuid AND source_product_id=ANY($2::uuid[])
		ORDER BY source_product_id LIMIT 1`, owner, in.SourceProductIDs).Scan(&promotedSourceID)
	if err == nil {
		return ProductGroup{}, &SourceAlreadyPromotedError{SourceProductID: promotedSourceID}
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return ProductGroup{}, err
	}

	var groupID string
	err = tx.QueryRow(ctx, `INSERT INTO app.product_groups
		(owner_user_id,name,procurement_raw_text,procurement_confirmed_facts,
		 package_weight_g,package_length_cm,package_width_cm,package_height_cm,purchase_cost_cny)
		VALUES($1::uuid,$2,$3,$4::jsonb,$5,$6,$7,$8,$9)
		RETURNING id::text`, owner, name, in.ProcurementRawText, string(facts),
		in.PackageWeightG, in.PackageLengthCM, in.PackageWidthCM, in.PackageHeightCM,
		in.PurchaseCostCNY).Scan(&groupID)
	if err != nil {
		return ProductGroup{}, err
	}

	for i := range members {
		member := &members[i]
		_, err = tx.Exec(ctx, `INSERT INTO app.product_group_members
			(group_id,owner_user_id,source_product_id,working_draft_source_product_id,
			 source_title_snapshot,main_image_url_snapshot)
			VALUES($1::uuid,$2::uuid,$3::uuid,$4::uuid,$5,$6)`,
			groupID, owner, member.SourceProductID, member.WorkingDraftID,
			member.SourceTitle, member.MainImageURL)
		if err != nil {
			if isSourceAlreadyGrouped(err) {
				return ProductGroup{}, &SourceAlreadyGroupedError{SourceProductID: *member.SourceProductID}
			}
			return ProductGroup{}, err
		}
	}
	digest, err := productGroupInputDigest(ctx, tx, owner, groupID)
	if err != nil {
		return ProductGroup{}, err
	}
	if _, err = tx.Exec(ctx, `UPDATE app.product_groups SET input_digest=$2 WHERE id=$1::uuid AND owner_user_id=$3::uuid`, groupID, digest, owner); err != nil {
		return ProductGroup{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return ProductGroup{}, err
	}
	return s.GetProductGroup(ctx, owner, groupID)
}

func (s *Store) GetProductGroup(ctx context.Context, owner, groupID string) (ProductGroup, error) {
	return getProductGroup(ctx, s.DB, owner, groupID)
}

func getProductGroup(ctx context.Context, q productGroupQuerier, owner, groupID string) (ProductGroup, error) {
	if !ValidUserID(owner) || !ValidUserID(groupID) {
		return ProductGroup{}, ErrNotFound
	}
	var group ProductGroup
	var facts, candidates []byte
	err := q.QueryRow(ctx, `SELECT id::text,name,procurement_raw_text,procurement_confirmed_facts,
		package_weight_g::text,package_length_cm::text,package_width_cm::text,package_height_cm::text,
		purchase_cost_cny::text,candidates,input_digest,revision,facts_version,created_at,updated_at
		FROM app.product_groups WHERE id=$1::uuid AND owner_user_id=$2::uuid`,
		groupID, owner).Scan(&group.ID, &group.Name, &group.ProcurementRawText, &facts,
		&group.PackageWeightG, &group.PackageLengthCM, &group.PackageWidthCM, &group.PackageHeightCM,
		&group.PurchaseCostCNY, &candidates, &group.InputDigest, &group.Revision, &group.FactsVersion,
		&group.CreatedAt, &group.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ProductGroup{}, ErrNotFound
	}
	if err != nil {
		return ProductGroup{}, err
	}
	group.ProcurementConfirmedFacts = json.RawMessage(facts)
	group.Candidates = json.RawMessage(candidates)
	group.Members, _, err = groupMembers(ctx, q, owner, groupID)
	return group, err
}

func (s *Store) ListProductGroups(ctx context.Context, owner string, limit, offset int) ([]ProductGroup, error) {
	return listProductGroups(ctx, s.DB, owner, limit, offset)
}

const productGroupListPredicate = `FROM app.product_groups g
		WHERE g.owner_user_id=$1::uuid
		  AND EXISTS (SELECT 1 FROM app.product_group_members m
			WHERE m.group_id=g.id AND m.owner_user_id=g.owner_user_id AND m.lifecycle='active')`

func listProductGroups(ctx context.Context, db productGroupQuerier, owner string, limit, offset int) ([]ProductGroup, error) {
	if !ValidUserID(owner) || limit < 1 || limit > 100 || offset < 0 || offset > 100000 {
		return nil, ErrProductGroupInvalid
	}
	rows, err := db.Query(ctx, `SELECT g.id::text `+productGroupListPredicate+`
		ORDER BY g.updated_at DESC,g.id LIMIT $2 OFFSET $3`,
		owner, limit, offset)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0)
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
	groups := make([]ProductGroup, 0, len(ids))
	for _, id := range ids {
		group, getErr := getProductGroup(ctx, db, owner, id)
		if getErr != nil {
			return nil, getErr
		}
		groups = append(groups, group)
	}
	return groups, nil
}

func (s *Store) ListProductGroupPage(ctx context.Context, owner string, limit, offset int, includeTotal bool) ([]ProductGroup, *int64, error) {
	if !includeTotal {
		items, err := s.ListProductGroups(ctx, owner, limit, offset)
		return items, nil, err
	}
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback(ctx)
	items, err := listProductGroups(ctx, tx, owner, limit, offset)
	if err != nil {
		return nil, nil, err
	}
	var total int64
	err = tx.QueryRow(ctx, `SELECT count(*) `+productGroupListPredicate, owner).Scan(&total)
	if err != nil {
		return nil, nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return items, &total, nil
}
func (s *Store) UpdateProductGroup(ctx context.Context, owner, groupID string, in ProductGroupInput) (ProductGroup, error) {
	if !ValidUserID(owner) || !ValidUserID(groupID) || in.Validate(false) != nil {
		return ProductGroup{}, ErrProductGroupInvalid
	}
	facts, _ := normalizeGroupObject(in.ProcurementConfirmedFacts)
	name := strings.TrimSpace(in.Name)

	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return ProductGroup{}, err
	}
	defer tx.Rollback(ctx)

	var revision int64
	err = tx.QueryRow(ctx, `
		SELECT revision FROM app.product_groups
		WHERE id=$1::uuid AND owner_user_id=$2::uuid FOR UPDATE
	`, groupID, owner).Scan(&revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return ProductGroup{}, ErrNotFound
	}
	if err != nil {
		return ProductGroup{}, err
	}
	if revision != in.ExpectedRevision {
		return ProductGroup{}, ErrProductGroupConflict
	}

	_, err = tx.Exec(ctx, `
		UPDATE app.product_groups SET
			name=$3,procurement_raw_text=$4,procurement_confirmed_facts=$5::jsonb,
			package_weight_g=$6,package_length_cm=$7,package_width_cm=$8,package_height_cm=$9,
			purchase_cost_cny=$10,revision=revision+1,updated_at=now()
		WHERE id=$1::uuid AND owner_user_id=$2::uuid AND revision=$11
	`, groupID, owner, name, in.ProcurementRawText, string(facts),
		in.PackageWeightG, in.PackageLengthCM, in.PackageWidthCM, in.PackageHeightCM,
		in.PurchaseCostCNY, in.ExpectedRevision)
	if err != nil {
		return ProductGroup{}, err
	}
	digest, err := productGroupInputDigest(ctx, tx, owner, groupID)
	if err != nil {
		return ProductGroup{}, err
	}
	_, err = tx.Exec(ctx, `
		UPDATE app.product_groups
		SET facts_version=facts_version+CASE WHEN input_digest IS DISTINCT FROM $2 THEN 1 ELSE 0 END,
			input_digest=$2
		WHERE id=$1::uuid AND owner_user_id=$3::uuid
	`, groupID, digest, owner)
	if err != nil {
		return ProductGroup{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return ProductGroup{}, err
	}
	return s.GetProductGroup(ctx, owner, groupID)
}

func (s *Store) AddProductGroupMember(ctx context.Context, owner, groupID, sourceID string, expectedRevision int64) (ProductGroup, error) {
	if !ValidUserID(owner) || !ValidUserID(groupID) || !ValidUserID(sourceID) || expectedRevision < 1 {
		return ProductGroup{}, ErrProductGroupInvalid
	}
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return ProductGroup{}, err
	}
	defer tx.Rollback(ctx)

	// Lock the source first. Source deletion and Promote use the same source-first order.
	// This also serializes the OwnProduct check against the Promote transaction.
	var title string
	var workingDraftID, image *string
	err = tx.QueryRow(ctx, `SELECT d.source_product_id::text,p.title,
		(SELECT image_url FROM app.source_product_images i
		 WHERE i.source_product_id=p.id AND i.variant_id IS NULL
		 ORDER BY CASE WHEN i.image_type='main' THEN 0 ELSE 1 END,i.image_order,i.id LIMIT 1)
		FROM app.source_products p
		LEFT JOIN app.collection_working_drafts d
		  ON d.source_product_id=p.id AND d.owner_user_id=p.owner_user_id
		WHERE p.id=$1::uuid AND p.owner_user_id=$2::uuid AND p.source_platform='amazon'
		FOR UPDATE OF p`, sourceID, owner).Scan(&workingDraftID, &title, &image)
	if errors.Is(err, pgx.ErrNoRows) {
		return ProductGroup{}, ErrNotFound
	}
	if err != nil {
		return ProductGroup{}, err
	}

	var alreadyPromoted bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(
		SELECT 1 FROM app.own_products WHERE owner_user_id=$1::uuid AND source_product_id=$2::uuid
	)`, owner, sourceID).Scan(&alreadyPromoted); err != nil {
		return ProductGroup{}, err
	}
	if alreadyPromoted {
		return ProductGroup{}, &SourceAlreadyPromotedError{SourceProductID: sourceID}
	}

	var revision int64
	err = tx.QueryRow(ctx, `SELECT revision FROM app.product_groups
		WHERE id=$1::uuid AND owner_user_id=$2::uuid FOR UPDATE`, groupID, owner).Scan(&revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return ProductGroup{}, ErrNotFound
	}
	if err != nil {
		return ProductGroup{}, err
	}
	if revision != expectedRevision {
		return ProductGroup{}, ErrProductGroupConflict
	}

	var activeMembers int
	err = tx.QueryRow(ctx, `SELECT count(*) FROM app.product_group_members
		WHERE group_id=$1::uuid AND lifecycle='active'`, groupID).Scan(&activeMembers)
	if err != nil {
		return ProductGroup{}, err
	}
	if activeMembers >= 5 {
		return ProductGroup{}, ErrProductGroupInvalid
	}

	var existingID, existingLifecycle string
	err = tx.QueryRow(ctx, `SELECT id::text,lifecycle FROM app.product_group_members
		WHERE group_id=$1::uuid AND owner_user_id=$2::uuid AND source_product_id=$3::uuid FOR UPDATE`,
		groupID, owner, sourceID).Scan(&existingID, &existingLifecycle)
	switch {
	case err == nil && existingLifecycle == "active":
		return ProductGroup{}, &SourceAlreadyGroupedError{SourceProductID: sourceID}
	case err == nil:
		_, err = tx.Exec(ctx, `UPDATE app.product_group_members SET lifecycle='active',
			working_draft_source_product_id=$2::uuid,source_title_snapshot=$3,
			main_image_url_snapshot=$4,updated_at=now() WHERE id=$1::uuid`,
			existingID, workingDraftID, title, image)
	case errors.Is(err, pgx.ErrNoRows):
		_, err = tx.Exec(ctx, `INSERT INTO app.product_group_members
			(group_id,owner_user_id,source_product_id,working_draft_source_product_id,
			 source_title_snapshot,main_image_url_snapshot)
			VALUES($1::uuid,$2::uuid,$3::uuid,$4::uuid,$5,$6)`,
			groupID, owner, sourceID, workingDraftID, title, image)
	}
	if err != nil {
		if isSourceAlreadyGrouped(err) {
			return ProductGroup{}, &SourceAlreadyGroupedError{SourceProductID: sourceID}
		}
		return ProductGroup{}, err
	}
	digest, err := productGroupInputDigest(ctx, tx, owner, groupID)
	if err != nil {
		return ProductGroup{}, err
	}
	_, err = tx.Exec(ctx, `UPDATE app.product_groups SET revision=revision+1,
		facts_version=facts_version+CASE WHEN input_digest IS DISTINCT FROM $3 THEN 1 ELSE 0 END,
		input_digest=$3,updated_at=now()
		WHERE id=$1::uuid AND owner_user_id=$2::uuid`, groupID, owner, digest)
	if err != nil {
		return ProductGroup{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return ProductGroup{}, err
	}
	return s.GetProductGroup(ctx, owner, groupID)
}

func (s *Store) RemoveProductGroupMember(ctx context.Context, owner, groupID, memberID string, expectedRevision int64) error {
	if !ValidUserID(owner) || !ValidUserID(groupID) || !ValidUserID(memberID) || expectedRevision < 1 {
		return ErrProductGroupInvalid
	}
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	var sourceID *string
	err = tx.QueryRow(ctx, `SELECT source_product_id::text FROM app.product_group_members
		WHERE id=$1::uuid AND group_id=$2::uuid AND owner_user_id=$3::uuid`,
		memberID, groupID, owner).Scan(&sourceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if sourceID != nil {
		var lockedSource string
		err = tx.QueryRow(ctx, `SELECT id::text FROM app.source_products
			WHERE id=$1::uuid AND owner_user_id=$2::uuid FOR UPDATE`, *sourceID, owner).Scan(&lockedSource)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}

	var revision int64
	err = tx.QueryRow(ctx, `SELECT revision FROM app.product_groups
		WHERE id=$1::uuid AND owner_user_id=$2::uuid FOR UPDATE`, groupID, owner).Scan(&revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if revision != expectedRevision {
		return ErrProductGroupConflict
	}

	tag, err := tx.Exec(ctx, `UPDATE app.product_group_members SET lifecycle='removed',updated_at=now()
		WHERE id=$1::uuid AND group_id=$2::uuid AND owner_user_id=$3::uuid
		  AND lifecycle IN ('active','transferred','source_unavailable')`, memberID, groupID, owner)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	digest, err := productGroupInputDigest(ctx, tx, owner, groupID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE app.product_groups SET revision=revision+1,
		facts_version=facts_version+CASE WHEN input_digest IS DISTINCT FROM $3 THEN 1 ELSE 0 END,
		input_digest=$3,updated_at=now()
		WHERE id=$1::uuid AND owner_user_id=$2::uuid`, groupID, owner, digest)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) DeleteProductGroup(ctx context.Context, owner, groupID string, expectedRevision int64) error {
	if !ValidUserID(owner) || !ValidUserID(groupID) || expectedRevision < 1 {
		return ErrProductGroupInvalid
	}
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	rows, err := tx.Query(ctx, `SELECT source_product_id::text FROM app.product_group_members
		WHERE group_id=$1::uuid AND owner_user_id=$2::uuid AND source_product_id IS NOT NULL
		ORDER BY source_product_id`, groupID, owner)
	if err != nil {
		return err
	}
	sourceIDs := make([]string, 0)
	for rows.Next() {
		var sourceID string
		if err = rows.Scan(&sourceID); err != nil {
			rows.Close()
			return err
		}
		sourceIDs = append(sourceIDs, sourceID)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if len(sourceIDs) > 0 {
		lockedRows, lockErr := tx.Query(ctx, `SELECT id::text FROM app.source_products
			WHERE owner_user_id=$1::uuid AND id=ANY($2::uuid[]) ORDER BY id FOR UPDATE`, owner, sourceIDs)
		if lockErr != nil {
			return lockErr
		}
		for lockedRows.Next() {
			var ignored string
			if lockErr = lockedRows.Scan(&ignored); lockErr != nil {
				lockedRows.Close()
				return lockErr
			}
		}
		lockErr = lockedRows.Err()
		lockedRows.Close()
		if lockErr != nil {
			return lockErr
		}
	}

	var revision int64
	err = tx.QueryRow(ctx, `SELECT revision FROM app.product_groups
		WHERE id=$1::uuid AND owner_user_id=$2::uuid FOR UPDATE`, groupID, owner).Scan(&revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if revision != expectedRevision {
		return ErrProductGroupConflict
	}
	_, err = tx.Exec(ctx, `DELETE FROM app.product_groups
		WHERE id=$1::uuid AND owner_user_id=$2::uuid AND revision=$3`, groupID, owner, expectedRevision)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
