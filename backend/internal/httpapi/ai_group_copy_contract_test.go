package httpapi

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAIGroupEnglishContract(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    bool
	}{
		{"description and missing facts", `{"description":"A steel tool with a compact handle.","missing_facts":[]}`, true},
		{"conflicting fact", `{"description":"A compact tool.","missing_facts":["Material needs confirmation"]}`, true},
		{"reject selling points", `{"description":"A compact tool.","missing_facts":[],"selling_points":["Compact"]}`, false},
		{"reject missing field", `{"description":"A compact tool."}`, false},
		{"reject null facts", `{"description":"A compact tool.","missing_facts":null}`, false},
		{"reject empty description", `{"description":" ","missing_facts":[]}`, false},
		{"reject outside link", `{"description":"See https://example.com","missing_facts":[]}`, false},
		{"reject duplicate key", `{"description":"A","description":"B","missing_facts":[]}`, false},
		{"reject duplicate facts", `{"description":"A compact tool.","missing_facts":["Material","material"]}`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, got := parseAIGroupEnglish(tt.content)
			if got != tt.want {
				t.Fatalf("valid = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestAIGroupBuyerTitleLimits(t *testing.T) {
	for _, tt := range []struct {
		name, es, pt string
		want         bool
	}{
		{"both at limit", strings.Repeat("á", 60), strings.Repeat("ç", 60), true},
		{"spanish too long", strings.Repeat("á", 61), "Ferramenta", false},
		{"portuguese too long", "Herramienta", strings.Repeat("ç", 61), false},
		{"normalize accents", strings.Repeat("a\u0301", 60), "Ferramenta", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			raw, err := json.Marshal(map[string]any{"titles": map[string]string{
				"en": "Compact steel tool with a comfortable grip",
				"es": tt.es,
				"pt": tt.pt,
			}})
			if err != nil {
				t.Fatal(err)
			}
			_, got := parseAIGroupTitles(string(raw))
			if got != tt.want {
				t.Fatalf("valid = %v, want %v", got, tt.want)
			}
		})
	}
}
