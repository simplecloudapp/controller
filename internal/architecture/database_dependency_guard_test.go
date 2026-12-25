package architecture_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const databasePackagePath = "controller-v2/internal/db"

var forbiddenDatabaseTypes = map[string]bool{
	"Queries": true,
	"Querier": true,
}

type databaseDependencyViolation struct {
	position token.Position
	typeName string
}

func TestForbiddenDatabaseDependenciesRepository(t *testing.T) {
	violations, err := findForbiddenDatabaseDependencies(resolveRepositoryRoot(t))
	if err != nil {
		t.Fatalf("scan repository: %v", err)
	}
	if len(violations) == 0 {
		return
	}

	var details strings.Builder
	for _, violation := range violations {
		fmt.Fprintf(&details, "\n%s: must not depend on db.%s", violation.position, violation.typeName)
	}
	t.Fatalf(
		"database dependency guard found %d forbidden type reference(s); "+
			"use a consumer-defined narrow interface:%s",
		len(violations),
		details.String(),
	)
}

func TestForbiddenDatabaseDependenciesRejectsNewAliasedUses(t *testing.T) {
	tests := []struct {
		name         string
		relativePath string
		source       string
		wantType     string
	}{
		{
			name:         "queries pointer field",
			relativePath: "internal/newconsumer/dependency.go",
			source: `package consumer
import store "controller-v2/internal/db"
type Service struct { queries *store.Queries }
`,
			wantType: "Queries",
		},
		{
			name:         "queries value function parameter in test file",
			relativePath: "internal/newconsumer/dependency_test.go",
			source: `package consumer
import storage "controller-v2/internal/db"
func Run(queries storage.Queries) {}
`,
			wantType: "Queries",
		},
		{
			name:         "querier function parameter",
			relativePath: "internal/newconsumer/dependency.go",
			source: `package consumer
import persistence "controller-v2/internal/db"
func Run(queries persistence.Querier) {}
`,
			wantType: "Querier",
		},
		{
			name:         "dot imported queries parameter",
			relativePath: "internal/newconsumer/dependency.go",
			source: `package consumer
import . "controller-v2/internal/db"
func Run(queries *Queries) {}
`,
			wantType: "Queries",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := writeFixtureRepository(t, map[string]string{
				tt.relativePath: tt.source,
			})
			violations, err := findForbiddenDatabaseDependencies(root)
			if err != nil {
				t.Fatalf("scan fixture repository: %v", err)
			}
			if len(violations) != 1 || violations[0].typeName != tt.wantType {
				t.Fatalf("violations = %#v, want one db.%s violation", violations, tt.wantType)
			}
		})
	}
}

func TestForbiddenDatabaseDependenciesAllowsCompositionAndGeneratedRoots(t *testing.T) {
	root := writeFixtureRepository(t, map[string]string{
		"cmd/controller/main.go": `package main
import "controller-v2/internal/db"
func build(queries *db.Queries, querier db.Querier) {}
`,
		"internal/db/generated.go": `package db
func use(queries *Queries, querier Querier) {}
`,
	})

	violations, err := findForbiddenDatabaseDependencies(root)
	if err != nil {
		t.Fatalf("scan fixture repository: %v", err)
	}
	if len(violations) != 0 {
		t.Fatalf("violations = %#v, want allowed roots excluded", violations)
	}
}

func TestForbiddenDatabaseDependenciesAllowsNarrowDatabaseTypes(t *testing.T) {
	root := writeFixtureRepository(t, map[string]string{
		"internal/consumer/service.go": `package consumer
import records "controller-v2/internal/db"
type ServerLoader interface {
	Load() (records.Server, error)
}
func use(server records.Server) records.ListServersRow { return records.ListServersRow{} }
`,
	})

	violations, err := findForbiddenDatabaseDependencies(root)
	if err != nil {
		t.Fatalf("scan fixture repository: %v", err)
	}
	if len(violations) != 0 {
		t.Fatalf("violations = %#v, want unrelated database row and result types allowed", violations)
	}
}

func findForbiddenDatabaseDependencies(root string) ([]databaseDependencyViolation, error) {
	var violations []databaseDependencyViolation
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relativePath, err := filepath.Rel(root, path)
		if err != nil {
			return fmt.Errorf("resolve relative path for %s: %w", path, err)
		}
		if entry.IsDir() {
			if relativePath == ".git" || isAllowedDatabaseDependencyRoot(relativePath) {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" {
			return nil
		}

		fileViolations, err := inspectDatabaseDependencies(path)
		if err != nil {
			return fmt.Errorf("inspect %s: %w", relativePath, err)
		}
		for _, violation := range fileViolations {
			violation.position.Filename = relativePath
			violations = append(violations, violation)
		}
		return nil
	})
	sort.Slice(violations, func(i, j int) bool {
		left := violations[i].position
		right := violations[j].position
		if left.Filename != right.Filename {
			return left.Filename < right.Filename
		}
		if left.Line != right.Line {
			return left.Line < right.Line
		}
		return left.Column < right.Column
	})
	return violations, err
}

func inspectDatabaseDependencies(path string) ([]databaseDependencyViolation, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return nil, err
	}

	aliases, dotImport, err := databaseImportNames(file)
	if err != nil || len(aliases) == 0 && !dotImport {
		return nil, err
	}

	var violations []databaseDependencyViolation
	ast.Inspect(file, func(node ast.Node) bool {
		switch typed := node.(type) {
		case *ast.SelectorExpr:
			alias, ok := typed.X.(*ast.Ident)
			if ok && aliases[alias.Name] && forbiddenDatabaseTypes[typed.Sel.Name] {
				violations = append(violations, databaseDependencyViolation{
					position: fset.Position(typed.Pos()),
					typeName: typed.Sel.Name,
				})
			}
			return false
		case *ast.Ident:
			if dotImport && forbiddenDatabaseTypes[typed.Name] {
				violations = append(violations, databaseDependencyViolation{
					position: fset.Position(typed.Pos()),
					typeName: typed.Name,
				})
			}
		}
		return true
	})
	return violations, nil
}

func databaseImportNames(file *ast.File) (map[string]bool, bool, error) {
	aliases := make(map[string]bool)
	var dotImport bool
	for _, importSpec := range file.Imports {
		importPath, err := strconv.Unquote(importSpec.Path.Value)
		if err != nil {
			return nil, false, fmt.Errorf("unquote import %s: %w", importSpec.Path.Value, err)
		}
		if importPath != databasePackagePath {
			continue
		}

		name := "db"
		if importSpec.Name != nil {
			name = importSpec.Name.Name
		}
		switch name {
		case "_":
		case ".":
			dotImport = true
		default:
			aliases[name] = true
		}
	}
	return aliases, dotImport, nil
}

func isAllowedDatabaseDependencyRoot(relativePath string) bool {
	return relativePath == "cmd" ||
		relativePath == filepath.Join("internal", "db")
}

func resolveRepositoryRoot(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve guard test path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", ".."))
}

func writeFixtureRepository(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for relativePath, source := range files {
		path := filepath.Join(root, relativePath)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("create fixture directory: %v", err)
		}
		if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
			t.Fatalf("write fixture %s: %v", relativePath, err)
		}
	}
	return root
}
