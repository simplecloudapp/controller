package web

import (
	"bytes"
	"go/ast"
	"go/format"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"
)

type routeInventoryEntry struct {
	group   string
	method  string
	path    string
	handler string

	operation                 string
	permissionResource        string
	permissionAction          string
	permissionResourceIDParam string
}

func loadRouteInventory(t *testing.T) []routeInventoryEntry {
	t.Helper()

	sourcePath := filepath.Join(resolveRepoRoot(t), "internal/web")
	fset := token.NewFileSet()
	loadedPackages, err := packages.Load(&packages.Config{
		Mode: packages.NeedName | packages.NeedCompiledGoFiles | packages.NeedSyntax,
		Dir:  sourcePath,
		Fset: fset,
	}, ".")
	if err != nil {
		t.Fatalf("parse %s: %v", sourcePath, err)
	}
	if len(loadedPackages) != 1 {
		t.Fatalf("loaded %d packages from %s; want 1", len(loadedPackages), sourcePath)
	}
	webPackage := loadedPackages[0]
	if webPackage.Name != "web" {
		t.Fatalf("loaded package %q from %s; want web", webPackage.Name, sourcePath)
	}
	if len(webPackage.Errors) > 0 {
		t.Fatalf("load web package from %s: %v", sourcePath, webPackage.Errors)
	}
	files := webPackage.Syntax

	var entries []routeInventoryEntry
	plainLiteral := findRegisteredPlainRouteLiteral(t, files)
	entries = append(entries, routeEntries(t, fset, "plain", plainLiteral)...)
	for group, literal := range findRegisteredScopedRouteLiterals(t, files) {
		entries = append(entries, routeEntries(t, fset, group, literal)...)
	}
	return entries
}

func findRegisteredPlainRouteLiteral(t *testing.T, files []*ast.File) *ast.CompositeLit {
	t.Helper()

	var routeLiteral *ast.CompositeLit
	literals := namedRouteLiterals(files, "plainRoute")
	start := findFunction(t, files, "Start")
	ast.Inspect(start.Body, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok || calledFunctionName(call.Fun) != "registerPlainRoutes" {
			return true
		}
		if routeLiteral != nil {
			t.Fatal("multiple registerPlainRoutes calls found in HTTPServer.Start")
		}
		if len(call.Args) != 3 {
			t.Fatalf("registerPlainRoutes argument count = %d; want 3", len(call.Args))
		}
		routeLiteral = resolvePlainRouteLiteral(t, files, call.Args[1], literals)
		return true
	})
	if routeLiteral == nil {
		t.Fatal("HTTPServer.Start does not register plain routes through registerPlainRoutes")
	}
	return routeLiteral
}

func resolvePlainRouteLiteral(
	t *testing.T,
	files []*ast.File,
	expression ast.Expr,
	literals map[string]*ast.CompositeLit,
) *ast.CompositeLit {
	t.Helper()

	if literal, ok := routeCompositeLiteral(expression, "plainRoute"); ok {
		return literal
	}
	if name, ok := expression.(*ast.Ident); ok {
		literal, exists := literals[name.Name]
		if !exists {
			t.Fatalf("registered plain route literal %s not found", name.Name)
		}
		return literal
	}
	call, ok := expression.(*ast.CallExpr)
	if !ok {
		t.Fatalf("registered plain routes have unsupported expression type %T", expression)
	}
	functionName := calledFunctionName(call.Fun)
	if functionName == "" {
		t.Fatal("registered plain route factory has no identifiable function name")
	}
	fn := findFunction(t, files, functionName)
	return resolvePlainRouteLiteral(t, files, returnedExpression(t, fn), literals)
}

func returnedExpression(t *testing.T, fn *ast.FuncDecl) ast.Expr {
	t.Helper()

	var expression ast.Expr
	for _, statement := range fn.Body.List {
		ret, ok := statement.(*ast.ReturnStmt)
		if !ok {
			continue
		}
		if expression != nil || len(ret.Results) != 1 {
			t.Fatalf("%s must have one direct single-value return to supply registered routes", fn.Name.Name)
		}
		expression = ret.Results[0]
	}
	if expression == nil {
		t.Fatalf("%s has no direct return expression for registered routes", fn.Name.Name)
	}
	return expression
}

func findRegisteredScopedRouteLiterals(t *testing.T, files []*ast.File) map[string]*ast.CompositeLit {
	t.Helper()

	literals := namedRouteLiterals(files, "scopedRoute")
	start := findFunction(t, files, "Start")
	groups := make(map[string]*ast.CompositeLit, 2)
	ast.Inspect(start.Body, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok || calledFunctionName(call.Fun) != "registerScopedRoutes" {
			return true
		}
		if len(call.Args) != 3 {
			t.Fatalf("registerScopedRoutes argument count = %d; want 3", len(call.Args))
		}
		group := scopedRegistrationGroup(t, call.Args[2])
		if _, exists := groups[group]; exists {
			t.Fatalf("multiple registerScopedRoutes calls found for %s group", group)
		}
		groups[group] = resolveRouteLiteral(t, call.Args[1], literals)
		return true
	})
	if len(groups) != 2 {
		t.Fatalf("registered scoped route groups = %d; want 2", len(groups))
	}
	return groups
}

func namedRouteLiterals(files []*ast.File, routeType string) map[string]*ast.CompositeLit {
	literals := make(map[string]*ast.CompositeLit)
	for _, file := range files {
		ast.Inspect(file, func(node ast.Node) bool {
			switch declaration := node.(type) {
			case *ast.AssignStmt:
				for i := 0; i < len(declaration.Lhs) && i < len(declaration.Rhs); i++ {
					name, ok := declaration.Lhs[i].(*ast.Ident)
					literal, isRouteLiteral := routeCompositeLiteral(declaration.Rhs[i], routeType)
					if ok && isRouteLiteral {
						literals[name.Name] = literal
					}
				}
			case *ast.ValueSpec:
				for i := 0; i < len(declaration.Names) && i < len(declaration.Values); i++ {
					if literal, ok := routeCompositeLiteral(declaration.Values[i], routeType); ok {
						literals[declaration.Names[i].Name] = literal
					}
				}
			}
			return true
		})
	}
	return literals
}

func routeEntries(t *testing.T, fset *token.FileSet, group string, literal *ast.CompositeLit) []routeInventoryEntry {
	t.Helper()

	entries := make([]routeInventoryEntry, 0, len(literal.Elts))
	for _, element := range literal.Elts {
		route, ok := element.(*ast.CompositeLit)
		if !ok {
			t.Fatalf("%s route entry has type %T; want keyed composite literal", group, element)
		}
		pattern := routePattern(t, route)
		method, path, ok := strings.Cut(pattern, " ")
		if !ok || method == "" || path == "" {
			t.Fatalf("%s route pattern %q is not method + path", group, pattern)
		}
		handler := routeHandlerName(t, fset, group, route)
		entry := routeInventoryEntry{
			group:   group,
			method:  method,
			path:    path,
			handler: handler,
		}
		if group != "plain" {
			entry.operation = routeStringField(t, route, "operation")
			entry.permissionResource, entry.permissionAction, entry.permissionResourceIDParam =
				routePermissionProperties(t, route)
		}
		entries = append(entries, entry)
	}
	return entries
}

func routePattern(t *testing.T, route *ast.CompositeLit) string {
	t.Helper()

	return routeStringField(t, route, "pattern")
}

func routeStringField(t *testing.T, route *ast.CompositeLit, name string) string {
	t.Helper()

	expression := routeField(t, route, name)
	literal, ok := expression.(*ast.BasicLit)
	if !ok || literal.Kind != token.STRING {
		t.Fatalf("route field %s has type %T; want string literal", name, expression)
	}
	value, err := strconv.Unquote(literal.Value)
	if err != nil {
		t.Fatalf("unquote route field %s value %s: %v", name, literal.Value, err)
	}
	return value
}

func routeHandlerName(t *testing.T, fset *token.FileSet, group string, route *ast.CompositeLit) string {
	t.Helper()

	expression := routeField(t, route, "handler")
	selector, ok := expression.(*ast.SelectorExpr)
	if !ok {
		t.Fatalf("%s route handler %q is not a method expression", group, formatExpression(t, fset, expression))
	}
	receiver := handlerReceiverName(selector.X)
	if receiver == "s" && group == "plain" {
		receiver = "HTTPServer"
	}
	if receiver == "" {
		t.Fatalf("cannot identify handler receiver in %q", formatExpression(t, fset, expression))
	}
	return receiver + "." + selector.Sel.Name
}

func routePermissionProperties(t *testing.T, route *ast.CompositeLit) (string, string, string) {
	t.Helper()

	expression, exists := optionalRouteField(t, route, "permission")
	if !exists {
		return "", "", ""
	}
	call, ok := expression.(*ast.CallExpr)
	if !ok {
		t.Fatalf("route permission has type %T; want function call", expression)
	}
	name := calledFunctionName(call.Fun)
	if name != "scopedPermission" && name != "scopedPermissionWithResolver" {
		t.Fatalf("route permission uses %s; want scopedPermission or scopedPermissionWithResolver", name)
	}
	wantArgs := 2
	if name == "scopedPermissionWithResolver" {
		wantArgs = 3
	}
	if len(call.Args) != wantArgs {
		t.Fatalf("route permission %s argument count = %d; want %d", name, len(call.Args), wantArgs)
	}
	resource := authConstantName(t, call.Args[0], "Resource")
	action := authConstantName(t, call.Args[1], "Action")
	if wantArgs == 2 {
		return resource, action, ""
	}
	return resource, action, resourceIDQueryParam(t, call.Args[2])
}

func authConstantName(t *testing.T, expression ast.Expr, prefix string) string {
	t.Helper()

	selector, ok := expression.(*ast.SelectorExpr)
	if !ok {
		t.Fatalf("permission %s has expression type %T; want auth.%s constant", prefix, expression, prefix)
	}
	packageName, packageOK := selector.X.(*ast.Ident)
	if !packageOK || packageName.Name != "auth" || !strings.HasPrefix(selector.Sel.Name, prefix) {
		t.Fatalf("permission %s has expression type %T; want auth.%s constant", prefix, expression, prefix)
	}
	return selector.Sel.Name
}

func resourceIDQueryParam(t *testing.T, expression ast.Expr) string {
	t.Helper()

	call, ok := expression.(*ast.CallExpr)
	if !ok || calledFunctionName(call.Fun) != "requiredUUIDQueryResourceID" || len(call.Args) != 1 {
		t.Fatalf("permission resource resolver has type %T; want requiredUUIDQueryResourceID with one argument", expression)
	}
	literal, ok := call.Args[0].(*ast.BasicLit)
	if !ok || literal.Kind != token.STRING {
		t.Fatalf("permission resource resolver argument has type %T; want string literal", call.Args[0])
	}
	param, err := strconv.Unquote(literal.Value)
	if err != nil {
		t.Fatalf("unquote permission resource resolver argument %s: %v", literal.Value, err)
	}
	return param
}

func findFunction(t *testing.T, files []*ast.File, name string) *ast.FuncDecl {
	t.Helper()

	for _, file := range files {
		for _, declaration := range file.Decls {
			fn, ok := declaration.(*ast.FuncDecl)
			if ok && fn.Name.Name == name {
				return fn
			}
		}
	}
	t.Fatalf("function %s not found", name)
	return nil
}

func routeCompositeLiteral(expression ast.Expr, routeType string) (*ast.CompositeLit, bool) {
	literal, ok := expression.(*ast.CompositeLit)
	if !ok {
		return nil, false
	}
	sliceType, ok := literal.Type.(*ast.ArrayType)
	if !ok {
		return nil, false
	}
	elementType, ok := sliceType.Elt.(*ast.Ident)
	return literal, ok && elementType.Name == routeType
}

func resolveRouteLiteral(
	t *testing.T,
	expression ast.Expr,
	literals map[string]*ast.CompositeLit,
) *ast.CompositeLit {
	t.Helper()

	if literal, ok := routeCompositeLiteral(expression, "scopedRoute"); ok {
		return literal
	}
	name, ok := expression.(*ast.Ident)
	if !ok {
		t.Fatalf("registered scoped routes have expression type %T; want identifier or composite literal", expression)
	}
	literal, exists := literals[name.Name]
	if !exists {
		t.Fatalf("registered scoped route literal %s not found", name.Name)
	}
	return literal
}

func scopedRegistrationGroup(t *testing.T, wrapper ast.Expr) string {
	t.Helper()

	if name, ok := wrapper.(*ast.Ident); ok && name.Name == "networkScoped" {
		return "scoped"
	}
	usesWithoutTimeout := false
	ast.Inspect(wrapper, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if ok && calledFunctionName(call.Fun) == "withoutTimeout" {
			usesWithoutTimeout = true
		}
		return true
	})
	if usesWithoutTimeout {
		return "scoped-no-timeout"
	}
	t.Fatalf("unrecognized scoped route wrapper type %T", wrapper)
	return ""
}

func calledFunctionName(expression ast.Expr) string {
	switch fn := expression.(type) {
	case *ast.Ident:
		return fn.Name
	case *ast.SelectorExpr:
		return fn.Sel.Name
	default:
		return ""
	}
}

func routeField(t *testing.T, route *ast.CompositeLit, name string) ast.Expr {
	t.Helper()

	value, exists := optionalRouteField(t, route, name)
	if !exists {
		t.Fatalf("route field %s is missing", name)
	}
	return value
}

func optionalRouteField(t *testing.T, route *ast.CompositeLit, name string) (ast.Expr, bool) {
	t.Helper()

	var value ast.Expr
	for _, element := range route.Elts {
		field, ok := element.(*ast.KeyValueExpr)
		if !ok {
			t.Fatalf("route field has type %T; want keyed field", element)
		}
		key, ok := field.Key.(*ast.Ident)
		if !ok || key.Name != name {
			continue
		}
		if value != nil {
			t.Fatalf("route field %s appears more than once", name)
		}
		value = field.Value
	}
	return value, value != nil
}

func handlerReceiverName(expression ast.Expr) string {
	switch receiver := expression.(type) {
	case *ast.Ident:
		return receiver.Name
	case *ast.ParenExpr:
		return handlerReceiverName(receiver.X)
	case *ast.StarExpr:
		return handlerReceiverName(receiver.X)
	case *ast.SelectorExpr:
		prefix := handlerReceiverName(receiver.X)
		if prefix == "" {
			return receiver.Sel.Name
		}
		return prefix + "." + receiver.Sel.Name
	default:
		return ""
	}
}

func formatExpression(t *testing.T, fset *token.FileSet, expression ast.Expr) string {
	t.Helper()

	var formatted bytes.Buffer
	if err := format.Node(&formatted, fset, expression); err != nil {
		t.Fatalf("format route expression: %v", err)
	}
	return formatted.String()
}
