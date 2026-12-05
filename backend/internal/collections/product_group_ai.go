package collections

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
)

// ProductGroupAIMember contains only the source facts approved for group copy generation.
type ProductGroupAIMember struct {
	ID              string   `json:"id"`
	SourceProductID string   `json:"source_product_id"`
	SourceTitle     string   `json:"source_title"`
	Description     string   `json:"description"`
	BulletPoints    []string `json:"bullet_points"`
}

type ProductGroupAIInput struct {
	Group   ProductGroup            `json:"group"`
	Members []ProductGroupAIMember `json:"members"`
}

const (
	ProductGroupAIStepMemberTitles      = "member_titles"
	ProductGroupAIStepGroupEnglish      = "group_english"
	ProductGroupAIStepGroupTranslations = "group_translations"
)

// GetProductGroupAIInput reads the current owner-scoped group and active source facts.
// It never includes credentials, prices, inventory, orders, or destination listings.
func (s *Store) GetProductGroupAIInput(ctx context.Context, owner, groupID string) (ProductGroupAIInput, error) {
	var result ProductGroupAIInput
	group, err := s.GetProductGroup(ctx, owner, groupID)
	if err != nil {
		return result, err
	}
	if group.InputDigest == "" || group.FactsVersion < 1 {
		return result, ErrProductGroupConflict
	}
	rows, err := s.DB.Query(ctx, `
		SELECT m.id::text,p.id::text,p.title,COALESCE(p.description,''),
			COALESCE(p.bullet_points,'[]'::jsonb)
		FROM app.product_group_members m
		JOIN app.source_products p ON p.id=m.source_product_id AND p.owner_user_id=m.owner_user_id
		WHERE m.group_id=$1::uuid AND m.owner_user_id=$2::uuid AND m.lifecycle='active'
		ORDER BY m.created_at,m.id
	`, groupID, owner)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var member ProductGroupAIMember
		var bullets []byte
		if err = rows.Scan(&member.ID, &member.SourceProductID, &member.SourceTitle, &member.Description, &bullets); err != nil {
			return result, err
		}
		if len(bullets) == 0 {
			bullets = []byte("[]")
		}
		if err = json.Unmarshal(bullets, &member.BulletPoints); err != nil {
			return result, err
		}
		result.Members = append(result.Members, member)
	}
	if err = rows.Err(); err != nil {
		return result, err
	}
	if len(result.Members) < 3 || len(result.Members) > 5 {
		return ProductGroupAIInput{}, ErrProductGroupInvalid
	}
	result.Group = group
	return result, nil
}

// SaveProductGroupAICandidate persists one successful AI step without changing the
// business-input revision. The digest/facts-version CAS prevents late provider
// responses from being attached to a group whose source facts changed meanwhile.
func (s *Store) SaveProductGroupAICandidate(ctx context.Context, owner, groupID string,
	expectedInputDigest string, expectedFactsVersion int64, step, memberID string, candidate json.RawMessage) (ProductGroup, error) {
	if !ValidUserID(owner) || !ValidUserID(groupID) || expectedFactsVersion < 1 ||
		len(expectedInputDigest) != 64 || len(candidate) == 0 || len(candidate) > 32<<10 {
		return ProductGroup{}, ErrProductGroupInvalid
	}
	if _, err := hex.DecodeString(expectedInputDigest); err != nil {
		return ProductGroup{}, ErrProductGroupInvalid
	}
	var candidateObject map[string]json.RawMessage
	if err := json.Unmarshal(candidate, &candidateObject); err != nil || candidateObject == nil {
		return ProductGroup{}, ErrProductGroupInvalid
	}
	switch step {
	case ProductGroupAIStepMemberTitles:
		if !ValidUserID(memberID) {
			return ProductGroup{}, ErrProductGroupInvalid
		}
	case ProductGroupAIStepGroupEnglish, ProductGroupAIStepGroupTranslations:
		if memberID != "" {
			return ProductGroup{}, ErrProductGroupInvalid
		}
	default:
		return ProductGroup{}, ErrProductGroupInvalid
	}

	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return ProductGroup{}, err
	}
	defer tx.Rollback(ctx)

	var digest string
	var factsVersion int64
	var stored []byte
	err = tx.QueryRow(ctx, `SELECT input_digest,facts_version,candidates
		FROM app.product_groups WHERE id=$1::uuid AND owner_user_id=$2::uuid FOR UPDATE`,
		groupID, owner).Scan(&digest, &factsVersion, &stored)
	if errors.Is(err, pgx.ErrNoRows) {
		return ProductGroup{}, ErrNotFound
	}
	if err != nil {
		return ProductGroup{}, err
	}
	if digest != expectedInputDigest || factsVersion != expectedFactsVersion || digest == "" {
		return ProductGroup{}, ErrProductGroupConflict
	}
	if step == ProductGroupAIStepMemberTitles {
		var active bool
		err = tx.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM app.product_group_members
			WHERE id=$1::uuid AND group_id=$2::uuid AND owner_user_id=$3::uuid
				AND lifecycle='active' AND source_product_id IS NOT NULL
		)`, memberID, groupID, owner).Scan(&active)
		if err != nil {
			return ProductGroup{}, err
		}
		if !active {
			return ProductGroup{}, ErrNotFound
		}
	}

	state := map[string]json.RawMessage{}
	if len(stored) > 0 {
		_ = json.Unmarshal(stored, &state)
	}
	var oldDigest string
	var oldFactsVersion int64
	_ = json.Unmarshal(state["input_digest"], &oldDigest)
	_ = json.Unmarshal(state["facts_version"], &oldFactsVersion)
	if oldDigest != expectedInputDigest || oldFactsVersion != expectedFactsVersion || state == nil {
		state = map[string]json.RawMessage{}
	}
	digestJSON, _ := json.Marshal(expectedInputDigest)
	versionJSON, _ := json.Marshal(expectedFactsVersion)
	state["input_digest"] = digestJSON
	state["facts_version"] = versionJSON

	if step == ProductGroupAIStepMemberTitles {
		memberTitles := map[string]json.RawMessage{}
		if existing := state["member_titles"]; len(existing) > 0 {
			_ = json.Unmarshal(existing, &memberTitles)
		}
		if memberTitles == nil {
			memberTitles = map[string]json.RawMessage{}
		}
		memberTitles[memberID] = append(json.RawMessage(nil), candidate...)
		state["member_titles"], err = json.Marshal(memberTitles)
		if err != nil {
			return ProductGroup{}, err
		}
	} else {
		state[step] = append(json.RawMessage(nil), candidate...)
	}
	payload, err := json.Marshal(state)
	if err != nil {
		return ProductGroup{}, err
	}
	_, err = tx.Exec(ctx, `UPDATE app.product_groups
		SET candidates=$3::jsonb,updated_at=now()
		WHERE id=$1::uuid AND owner_user_id=$2::uuid`, groupID, owner, string(payload))
	if err != nil {
		return ProductGroup{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return ProductGroup{}, err
	}
	return s.GetProductGroup(ctx, owner, groupID)
}
