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
	t.Run("backend_sql_call_inventory", perfC2BackendSQLCallInventory)
	t.Logf("PERF-C2 fifth writer_inventory PASS literal_sites=%d dynamic_sql_and_roles=UNVERIFIED", len(findings))
}

// Enumerate potential SQL/transaction call sites, including cmd and migration
// code. A nonliteral argument is an unresolved candidate, not proof of dynamic
// SQL or a complete data-flow/call-graph analysis. No SQL text or data is logged.
func perfC2BackendSQLCallInventory(t *testing.T) {
	files := gotoken.NewFileSet()
	counts := make(map[string]int)
	var nonliteral []string
	err := filepath.WalkDir("../..", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == "vendor" || entry.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(files, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			switch sel.Sel.Name {
			case "Exec", "Query", "QueryRow", "ExecContext", "QueryContext", "QueryRowContext":
				counts["sql_calls"]++
				if len(call.Args) > 1 {
					lit, ok := call.Args[1].(*ast.BasicLit)
					if ok && lit.Kind == gotoken.STRING {
						counts["literal"]++
					} else {
						counts["nonliteral"]++
						pos := files.Position(call.Pos())
						nonliteral = append(nonliteral, filepath.ToSlash(path)+":"+strconv.Itoa(pos.Line)+":"+sel.Sel.Name)
					}
				} else {
					counts["other_signature"]++
				}
			case "Begin", "BeginTx", "Acquire", "AcquireFunc", "SendBatch", "CopyFrom", "BeginFunc", "BeginTxFunc":
				counts[sel.Sel.Name]++
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if counts["sql_calls"] == 0 || counts["literal"] == 0 || counts["Begin"] == 0 ||
		counts["sql_calls"] != counts["literal"]+counts["nonliteral"]+counts["other_signature"] {
		t.Fatalf("incomplete SQL call inventory: %v", counts)
	}
	sort.Strings(nonliteral)
	for _, site := range nonliteral {
		t.Logf("C2 P1-03 nonliteral_sql_candidate %s", site)
	}
	t.Logf("C2 P1-03 backend_sql_call_inventory counts=%v external_and_dynamic_dataflow=UNVERIFIED", counts)
}
