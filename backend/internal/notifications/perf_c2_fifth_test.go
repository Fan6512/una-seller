package notifications

import (
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// Inventory literal SQL writers across non-test internal Go sources. This
// discovery aid cannot prove dynamic SQL, migration, external or role scope.
func TestPERFC2FifthWriterInventory(t *testing.T) {
	pattern := regexp.MustCompile(`(?i)\b(insert\s+into|update|delete\s+from)\s+(app\.)?meli_store_connections\b`)
	files := gotoken.NewFileSet()
	var findings []string
	counts := make(map[string]int)
	err := filepath.WalkDir("..", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(files, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(node ast.Node) bool {
			lit, ok := node.(*ast.BasicLit)
			if !ok || lit.Kind != gotoken.STRING {
				return true
			}
			value, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Errorf("literal parse: %v", err)
				return true
			}
			if pattern.MatchString(value) {
				counts[filepath.Base(path)]++
				pos := files.Position(lit.Pos())
				findings = append(findings, filepath.ToSlash(path)+":"+strconv.Itoa(pos.Line))
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Known OAuth connect/disconnect and four refresh state transitions
	// are required anchors. New findings are printed, never auto-approved.
	for name, minimum := range map[string]int{"oauth.go": 2, "refresh.go": 4} {
		if counts[name] < minimum {
			t.Fatalf("missing expected writer family %s: %d < %d", name, counts[name], minimum)
		}
	}
	sort.Strings(findings)
	for _, finding := range findings {
		t.Logf("PERF-C2 writer_literal %s", finding)
	}
	t.Logf("PERF-C2 fifth writer_inventory PASS literal_sites=%d dynamic_sql_and_roles=UNVERIFIED", len(findings))
}
