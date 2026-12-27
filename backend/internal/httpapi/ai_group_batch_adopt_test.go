package httpapi

import (
	"encoding/json"
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/collections"
)

const groupAdoptA = "f1790000-0000-4000-8000-000000000011"
const groupAdoptB = "f1790000-0000-4000-8000-000000000012"
const groupAdoptForeign = "f1790000-0000-4000-8000-000000000013"

func TestAIGroupBatchAdopt(t *testing.T) {
	baseline := func() aiGroupCopyCandidates {
		state := aiGroupCopyCandidates{
			Titles:  map[string]aiGroupTitleCandidate{groupAdoptA: {English: "A title", Spanish: "Título A", Portuguese: "Título A"}, groupAdoptB: {English: "B title", Spanish: "Título B", Portuguese: "Título B"}, groupAdoptForeign: {English: "Foreign", Spanish: "Foreign", Portuguese: "Foreign"}},
			English: &aiGroupEnglishCandidate{aiGroupEnglish: aiGroupEnglish{Description: "English shared copy."}}, Translation: &aiGroupTranslationCandidate{Spanish: "Contenido", Portuguese: "Conteúdo"},
		}
		state.Translation.SourceDigest = state.englishDigest()
		return state
	}
	members := []collections.ProductGroupSourceInput{{ID: groupAdoptA}, {ID: groupAdoptB}}
	a, b, foreign := aiGroupCopyTarget{"titles", groupAdoptA}, aiGroupCopyTarget{"titles", groupAdoptB}, aiGroupCopyTarget{"titles", groupAdoptForeign}
	english, translation := aiGroupCopyTarget{Step: "english"}, aiGroupCopyTarget{Step: "translate"}
	for _, tc := range []struct {
		name    string
		targets []aiGroupCopyTarget
		change  func(*aiGroupCopyCandidates)
		want    bool
	}{
		{"select two titles", []aiGroupCopyTarget{a, b}, nil, true},
		{"choose one member and both descriptions", []aiGroupCopyTarget{a, english, translation}, nil, true},
		{"missing target", []aiGroupCopyTarget{a, b}, func(c *aiGroupCopyCandidates) { delete(c.Titles, groupAdoptB) }, false},
		{"foreign candidate retained", []aiGroupCopyTarget{a, foreign}, nil, false},
		{"duplicate targets", []aiGroupCopyTarget{a, a}, nil, false},
		{"source missing", []aiGroupCopyTarget{a, {Step: "titles"}}, nil, false},
		{"source on shared step", []aiGroupCopyTarget{a, {Step: "english", SourceProductID: groupAdoptB}}, nil, false},
		{"already adopted", []aiGroupCopyTarget{a, b}, func(c *aiGroupCopyCandidates) {
			v := c.Titles[groupAdoptB]
			v.Adopted = true
			c.Titles[groupAdoptB] = v
		}, false},
		{"stale translation", []aiGroupCopyTarget{a, translation}, func(c *aiGroupCopyCandidates) { c.Translation.SourceDigest = "old" }, false},
		{"single target", []aiGroupCopyTarget{a}, nil, false},
		{"unknown target", []aiGroupCopyTarget{a, {Step: "attributes"}}, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := baseline()
			if tc.change != nil {
				tc.change(&c)
			}
			prior, _ := json.Marshal(c)
			if got := c.adoptBatch(tc.targets, members); got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
			if !tc.want {
				after, _ := json.Marshal(c)
				if string(after) != string(prior) {
					t.Fatal("failed atomic batch partially changed candidate")
				}
				return
			}
			for _, target := range tc.targets {
				switch target.Step {
				case "titles":
					if !c.Titles[target.SourceProductID].Adopted {
						t.Fatal("title missing adoption")
					}
				case "english":
					if !c.English.Adopted {
						t.Fatal("English missing adoption")
					}
				case "translate":
					if !c.Translation.Adopted {
						t.Fatal("translation missing adoption")
					}
				}
			}
			if c.Titles[groupAdoptForeign].Adopted {
				t.Fatal("foreign candidate marked adopted")
			}
		})
	}
}

func TestAIGroupBatchRequestStrict(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{`{"operation":"adopt_batch","step":"batch","expected_revision":1,"targets":[{"step":"english"},{"step":"translate"}]}`, true},
		{`{"operation":"adopt_batch","ſtep":"batch","expected_revision":1,"targets":[{"step":"english"},{"step":"translate"}]}`, false},
		{`{"operation":"adopt_batch","step":"batch","expected_revision":1,"targets":[{"ſtep":"english"},{"step":"translate"}]}`, false},
		{`{"operation":"adopt_batch","step":"batch","expected_revision":1,"targets":[{"step":"english"},{"step":"translate"}],"source_product_id":""}`, false},
		{`{"operation":"adopt_batch","step":"batch","expected_revision":1,"targets":[{"step":"english"},{"step":"translate"}],"value":{"description":"forged"}}`, false},
		{`{"operation":"adopt_batch","step":"batch","expected_revision":1,"targets":[{"step":"english"},{"step":"translate"}],"source_product_id":"` + groupAdoptA + `"}`, false},
		{`{"operation":"adopt_batch","step":"batch","expected_revision":1,"targets":[{"step":"english"},{"step":"english"}]}`, false},
		{`{"operation":"adopt_batch","step":"batch","expected_revision":1,"targets":[{"step":"english","STEP":"translate"},{"step":"translate"}]}`, false},
		{`{"operation":"adopt_batch","step":"batch","expected_revision":1,"targets":[{"step":"english"},{"step":"translate"}],"targets":[]}`, false},
		{`{"operation":"adopt","step":"english","expected_revision":1,"targets":[{"step":"english"},{"step":"translate"}]}`, false},
	} {
		var in aiGroupCopyRequest
		if ok := strictAICopyJSON(tc.raw, &in) && in.valid() && (in.Operation != "adopt_batch" || exactGroupBatchKeys([]byte(tc.raw))); ok != tc.want {
			t.Fatalf("got %v want %v for %s", ok, tc.want, tc.raw)
		}
	}
}
