package architecture_test

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const webPackagePath = "controller-v2/internal/web"

type webDependencyViolation struct {
	position   token.Position
	importPath string
}

func TestProductionPackagesDoNotDependOnWeb(t *testing.T) {
	violations, err := findForbiddenWebDependencies(resolveRepositoryRoot(t))
	if err != nil {
		t.Fatalf("scan repository: %v", err)
	}
	if len(violations) == 0 {
		return
	}

	var details strings.Builder
	for _, violation := range violations {
		fmt.Fprintf(&details, "\n%s: imports %s", violation.position, violation.importPath)
	}
	t.Fatalf(
		"web dependency guard found %d forbidden production import(s); "+
			"move shared types or behavior to a neutral internal package:%s",
		len(violations),
		details.String(),
	)
}

func TestProductionPackagesDoNotDependOnWebRejectsRootAndSubpackageImports(t *testing.T) {
	root := writeFixtureRepository(t, map[string]string{
		"internal/reconciler/root.go": `package reconciler
import "controller-v2/internal/web"
var _ = web.HTTPServer{}
`,
		"internal/reconciliation/models.go": `package reconciliation
import api "controller-v2/internal/web/models"
var _ api.ErrorResponse
`,
	})

	violations, err := findForbiddenWebDependencies(root)
	if err != nil {
		t.Fatalf("scan fixture repository: %v", err)
	}
	if len(violations) != 2 {
		t.Fatalf("violations = %#v, want two web dependency violations", violations)
	}
}

func TestProductionPackagesDoNotDependOnWebRejectsCommandImportsOutsideCompositionPackage(t *testing.T) {
	tests := []struct {
		name         string
		relativePath string
		source       string
		importPath   string
	}{
		{
			name:         "nested command file",
			relativePath: "cmd/admin/main.go",
			source: `package main
import . "controller-v2/internal/web/models"
var _ ErrorResponse
`,
			importPath: "controller-v2/internal/web/models",
		},
		{
			name:         "new command directory",
			relativePath: "cmd/newcommand/wiring.go",
			source: `package main
import "controller-v2/internal/web"
var _ = web.HTTPServer{}
`,
			importPath: "controller-v2/internal/web",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := writeFixtureRepository(t, map[string]string{
				tt.relativePath: tt.source,
			})
			violations, err := findForbiddenWebDependencies(root)
			if err != nil {
				t.Fatalf("scan fixture repository: %v", err)
			}
			if len(violations) != 1 ||
				violations[0].position.Filename != tt.relativePath ||
				violations[0].importPath != tt.importPath {
				t.Fatalf(
					"violations = %#v, want one %s violation in %s",
					violations,
					tt.importPath,
					tt.relativePath,
				)
			}
		})
	}
}

func TestProductionPackagesDoNotDependOnWebAllowsCompositionPackageWebAndTests(t *testing.T) {
	root := writeFixtureRepository(t, map[string]string{
		"cmd/main.go": `package main
import "controller-v2/internal/web"
var _ = web.HTTPServer{}
`,
		"cmd/wiring.go": `package main
import api "controller-v2/internal/web"
var _ = api.HTTPServer{}
`,
		"internal/web/handler.go": `package web
import "controller-v2/internal/web/models"
var _ models.ErrorResponse
`,
		"internal/reconciler/reconciler_test.go": `package reconciler
import "controller-v2/internal/web"
var _ = web.HTTPServer{}
`,
		"internal/server/service.go": `package server
import "controller-v2/internal/models"
var _ models.ErrorResponse
`,
	})

	violations, err := findForbiddenWebDependencies(root)
	if err != nil {
		t.Fatalf("scan fixture repository: %v", err)
	}
	if len(violations) != 0 {
		t.Fatalf("violations = %#v, want web-internal, test, and neutral imports allowed", violations)
	}
}

func TestProductionPackagesDoNotDependOnWebReportsParseFailures(t *testing.T) {
	tests := []struct {
		name         string
		relativePath string
	}{
		{
			name:         "composition root",
			relativePath: "cmd/main.go",
		},
		{
			name:         "internal production file",
			relativePath: "internal/newconsumer/dependency.go",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := writeFixtureRepository(t, map[string]string{
				tt.relativePath: "package",
			})
			_, err := findForbiddenWebDependencies(root)
			if err == nil {
				t.Fatalf("scan fixture repository error = nil, want parse failure for %s", tt.relativePath)
			}
			if !strings.Contains(err.Error(), tt.relativePath) {
				t.Fatalf("scan fixture repository error = %q, want path %q", err, tt.relativePath)
			}
		})
	}
}

func findForbiddenWebDependencies(root string) ([]webDependencyViolation, error) {
	var violations []webDependencyViolation
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relativePath, err := filepath.Rel(root, path)
		if err != nil {
			return fmt.Errorf("resolve relative path for %s: %w", path, err)
		}
		if entry.IsDir() {
			if relativePath == ".git" ||
				isWithinDirectory(relativePath, filepath.Join("internal", "web")) {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}

		fileViolations, err := inspectWebDependencies(path)
		if err != nil {
			return fmt.Errorf("inspect %s: %w", relativePath, err)
		}
		if isWebCompositionPackage(relativePath) {
			return nil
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

func inspectWebDependencies(path string) ([]webDependencyViolation, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
	if err != nil {
		return nil, err
	}

	var violations []webDependencyViolation
	for _, importSpec := range file.Imports {
		importPath, err := strconv.Unquote(importSpec.Path.Value)
		if err != nil {
			return nil, fmt.Errorf("unquote import %s: %w", importSpec.Path.Value, err)
		}
		if importPath != webPackagePath && !strings.HasPrefix(importPath, webPackagePath+"/") {
			continue
		}
		violations = append(violations, webDependencyViolation{
			position:   fset.Position(importSpec.Pos()),
			importPath: importPath,
		})
	}
	return violations, nil
}

func isWebCompositionPackage(relativePath string) bool {
	return filepath.Dir(relativePath) == "cmd"
}

func isWithinDirectory(path, directory string) bool {
	return path == directory || strings.HasPrefix(path, directory+string(filepath.Separator))
}
