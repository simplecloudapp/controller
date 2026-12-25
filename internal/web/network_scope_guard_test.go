package web

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNetworkScopedWebHandlersUseScopedReceiver(t *testing.T) {
	repoRoot := resolveRepoRoot(t)
	files := []string{
		"internal/web/audit_events.go",
		"internal/web/blueprints.go",
		"internal/web/environment_variables.go",
		"internal/web/metrics.go",
		"internal/web/metrics_logs.go",
		"internal/web/persistent_servers.go",
		"internal/web/players.go",
		"internal/web/plugin_collection_assignments.go",
		"internal/web/plugin_collection_plugins.go",
		"internal/web/plugin_collections.go",
		"internal/web/plugin_assignments.go",
		"internal/web/plugins.go",
		"internal/web/properties.go",
		"internal/web/secret_store.go",
		"internal/web/server.go",
		"internal/web/server_groups.go",
		"internal/web/serverhosts.go",
		"internal/web/stats.go",
	}

	for _, relativePath := range files {
		file, fset := parseGoFile(t, repoRoot, relativePath)
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || fn.Name == nil {
				continue
			}
			if !strings.HasPrefix(fn.Name.Name, "handle") {
				continue
			}

			if got := receiverType(fn); got != "*HTTPNetworkScopedRequest" {
				position := fset.Position(fn.Pos())
				t.Fatalf("%s: %s must have receiver *HTTPNetworkScopedRequest, got %s", position, fn.Name.Name, got)
			}
		}
	}
}

func TestNetworkScopedNATSHandlersUseScopedReceiver(t *testing.T) {
	repoRoot := resolveRepoRoot(t)
	type receiverRule struct {
		defaultReceiver string
		allowedByName   map[string]string
	}

	rules := map[string]receiverRule{
		"internal/server/status_handler.go": {
			defaultReceiver: "*statusScopedRequest",
		},
		"internal/server/starting_handler.go": {
			defaultReceiver: "*startingScopedRequest",
		},
		"internal/server/stopped_handler.go": {
			defaultReceiver: "*stoppedScopedRequest",
		},
		"internal/server/cleanup_complete_handler.go": {
			defaultReceiver: "*cleanupCompleteScopedRequest",
		},
		"internal/server/logs_handler.go": {
			defaultReceiver: "*logsScopedRequest",
		},
		"internal/serverhost/keep_alive.go": {
			defaultReceiver: "*keepAliveScopedRequest",
			allowedByName: map[string]string{
				"handleKeepAlive": "*KeepAliveSubscriber",
			},
		},
	}

	for relativePath, rule := range rules {
		file, fset := parseGoFile(t, repoRoot, relativePath)
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || fn.Name == nil {
				continue
			}
			if !strings.HasPrefix(fn.Name.Name, "handle") {
				continue
			}

			expected := rule.defaultReceiver
			if override, ok := rule.allowedByName[fn.Name.Name]; ok {
				expected = override
			}

			if got := receiverType(fn); got != expected {
				position := fset.Position(fn.Pos())
				t.Fatalf("%s: %s must have receiver %s, got %s", position, fn.Name.Name, expected, got)
			}
		}
	}
}

func TestPlayerNATSHandlersHaveScopedBusinessMethods(t *testing.T) {
	repoRoot := resolveRepoRoot(t)
	file, fset := parseGoFile(t, repoRoot, "internal/player/handlers.go")

	required := map[string]bool{
		"handleLogin":          false,
		"handleDisconnect":     false,
		"handleServerSwitch":   false,
		"handleClientSettings": false,
	}

	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || fn.Name == nil {
			continue
		}

		if _, ok := required[fn.Name.Name]; !ok {
			continue
		}

		if receiverType(fn) == "*playerNatsScopedRequest" {
			required[fn.Name.Name] = true
		}
	}

	for name, found := range required {
		if !found {
			t.Fatalf("%s: expected scoped business method %s on *playerNatsScopedRequest", fset.Position(file.Pos()), name)
		}
	}
}

func TestNetworkScopedWebHandlersDoNotReauthenticate(t *testing.T) {
	repoRoot := resolveRepoRoot(t)
	files := []string{
		"internal/web/audit_events.go",
		"internal/web/blueprints.go",
		"internal/web/environment_variables.go",
		"internal/web/metrics.go",
		"internal/web/metrics_logs.go",
		"internal/web/persistent_servers.go",
		"internal/web/players.go",
		"internal/web/plugin_collection_assignments.go",
		"internal/web/plugin_collection_plugins.go",
		"internal/web/plugin_collections.go",
		"internal/web/plugin_assignments.go",
		"internal/web/plugins.go",
		"internal/web/properties.go",
		"internal/web/secret_store.go",
		"internal/web/server.go",
		"internal/web/server_groups.go",
		"internal/web/serverhosts.go",
		"internal/web/stats.go",
	}

	for _, relativePath := range files {
		file, fset := parseGoFile(t, repoRoot, relativePath)
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || selector.Sel == nil || selector.Sel.Name != "authenticateAndAuthorize" {
				return true
			}

			position := fset.Position(selector.Pos())
			t.Fatalf("%s: scoped web handlers must not call authenticateAndAuthorize directly", position)
			return false
		})
	}
}

func TestScopedRequestStructsDoNotContainNetworkScopeFactory(t *testing.T) {
	repoRoot := resolveRepoRoot(t)
	targets := map[string]map[string]bool{
		"internal/web/network_scoped_request.go": {
			"HTTPNetworkScopedRequest": true,
		},
		"internal/server/status_handler.go": {
			"StatusHandler":       true,
			"statusScopedRequest": true,
		},
		"internal/server/starting_handler.go": {
			"StartingHandler":       true,
			"startingScopedRequest": true,
		},
		"internal/server/stopped_handler.go": {
			"StoppedHandler":       true,
			"stoppedScopedRequest": true,
		},
		"internal/server/cleanup_complete_handler.go": {
			"CleanupCompleteHandler":       true,
			"cleanupCompleteScopedRequest": true,
		},
		"internal/server/logs_handler.go": {
			"LogsHandler":       true,
			"logsScopedRequest": true,
		},
		"internal/serverhost/keep_alive.go": {
			"KeepAliveSubscriber":    true,
			"keepAliveScopedRequest": true,
		},
		"internal/player/handlers.go": {
			"NatsHandler": true,
		},
		"internal/communicator/communicator.go": {
			"NatsServerHostCommunicator": true,
		},
	}

	for relativePath, names := range targets {
		file, fset := parseGoFile(t, repoRoot, relativePath)
		for _, decl := range file.Decls {
			genDecl, ok := decl.(*ast.GenDecl)
			if !ok || genDecl.Tok != token.TYPE {
				continue
			}
			for _, spec := range genDecl.Specs {
				typeSpec, ok := spec.(*ast.TypeSpec)
				if !ok || !names[typeSpec.Name.Name] {
					continue
				}
				structType, ok := typeSpec.Type.(*ast.StructType)
				if !ok {
					continue
				}
				for _, field := range structType.Fields.List {
					if isScopedRequestType(typeSpec.Name.Name) && isNetworkScopeFactory(field.Type) {
						position := fset.Position(field.Pos())
						t.Fatalf("%s: %s must not contain networkscope.Factory field", position, typeSpec.Name.Name)
					}
				}
			}
		}
	}
}

func TestNetworkScopesAreCreatedThroughFactory(t *testing.T) {
	repoRoot := resolveRepoRoot(t)
	allowedFiles := map[string]bool{
		filepath.Join("internal", "dbscope", "network_queries.go"):      true,
		filepath.Join("internal", "networkscope", "network_scope.go"):   true,
		filepath.Join("internal", "web", "network_scope_guard_test.go"): true,
	}
	bannedConstructors := map[string]bool{
		"dbscope.NewNetworkQueries":                              true,
		"dbscope.NewNetworkQueriesWithServerStatusSnapshotCache": true,
		"networkscope.FromNetworkID":                             true,
		"networkscope.FromNetworkUUID":                           true,
	}

	err := filepath.WalkDir(repoRoot, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relativePath, err := filepath.Rel(repoRoot, path)
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == ".git" || relativePath == filepath.Join("internal", "db") || entry.Name() == "proto" {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" {
			return nil
		}

		if allowedFiles[relativePath] {
			return nil
		}

		file, fset := parseGoFile(t, repoRoot, relativePath)
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || selector.Sel == nil {
				return true
			}
			pkg, ok := selector.X.(*ast.Ident)
			if !ok {
				return true
			}
			constructor := pkg.Name + "." + selector.Sel.Name
			if bannedConstructors[constructor] {
				position := fset.Position(call.Pos())
				t.Fatalf("%s: use networkscope.Factory at the request boundary instead of %s", position, constructor)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk repo: %v", err)
	}
}

func resolveRepoRoot(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed to resolve test file path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", ".."))
}

func parseGoFile(t *testing.T, repoRoot, relativePath string) (*ast.File, *token.FileSet) {
	t.Helper()
	fset := token.NewFileSet()
	fullPath := filepath.Join(repoRoot, relativePath)
	file, err := parser.ParseFile(fset, fullPath, nil, parser.ParseComments)
	if err != nil {
		t.Fatalf("failed to parse %s: %v", relativePath, err)
	}
	return file, fset
}

func receiverType(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return ""
	}

	switch recv := fn.Recv.List[0].Type.(type) {
	case *ast.StarExpr:
		if ident, ok := recv.X.(*ast.Ident); ok {
			return "*" + ident.Name
		}
	case *ast.Ident:
		return recv.Name
	}
	return ""
}

func isScopedRequestType(name string) bool {
	return strings.Contains(name, "ScopedRequest")
}

func isNetworkScopeFactory(expr ast.Expr) bool {
	selector, ok := expr.(*ast.SelectorExpr)
	if !ok || selector.Sel == nil || selector.Sel.Name != "Factory" {
		return false
	}
	ident, ok := selector.X.(*ast.Ident)
	return ok && ident.Name == "networkscope"
}
