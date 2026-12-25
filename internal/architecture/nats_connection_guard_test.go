package architecture_test

import (
	"fmt"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"
)

const (
	natsPackagePath       = "controller-v2/internal/nats"
	natsClientPackagePath = "github.com/nats-io/nats.go"
)

// In production code, only internal/nats may hold a NATS connection. Its
// ConnectionManager guards every subscription against replies outside the
// sender's network; a raw connection anywhere else could subscribe around that
// guard. Test files and integration-tagged files are not scanned.
func TestOnlyNATSPackageHoldsAConnection(t *testing.T) {
	productionPackages := loadProductionPackages(t)
	connectionLines := findNATSConnectionLines(productionPackages)

	// The controller's connection lives in internal/nats, so finding none there
	// means the scan is broken, not that the rule holds.
	if len(connectionLines[natsPackagePath]) == 0 {
		t.Fatalf("found no NATS connection in %s; the scan no longer sees connections", natsPackagePath)
	}
	delete(connectionLines, natsPackagePath)

	var violations []string
	for _, packagePath := range slices.Sorted(maps.Keys(connectionLines)) {
		violations = append(violations, connectionLines[packagePath]...)
	}
	if len(violations) > 0 {
		t.Fatalf(
			"found NATS connections outside %s; subscribe through its ConnectionManager instead:\n%s",
			natsPackagePath,
			strings.Join(violations, "\n"),
		)
	}
}

func loadProductionPackages(t *testing.T) []*packages.Package {
	t.Helper()
	config := &packages.Config{
		Mode: packages.NeedName | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedSyntax,
		Dir:  resolveRepositoryRoot(t),
	}
	loadedPackages, err := packages.Load(config, "./...")
	if err != nil {
		t.Fatalf("load production packages: %v", err)
	}
	for _, loadedPackage := range loadedPackages {
		if len(loadedPackage.Errors) > 0 {
			t.Fatalf("load %s: %v", loadedPackage.PkgPath, loadedPackage.Errors)
		}
	}
	return loadedPackages
}

// findNATSConnectionLines returns, per package path and in a stable order, the
// "file:line" locations of expressions whose type is a NATS client connection.
func findNATSConnectionLines(loadedPackages []*packages.Package) map[string][]string {
	connectionLines := make(map[string][]string)
	for _, loadedPackage := range loadedPackages {
		lines := make(map[string]bool)
		for expression, typeAndValue := range loadedPackage.TypesInfo.Types {
			if !isNATSConnection(typeAndValue.Type) {
				continue
			}
			position := loadedPackage.Fset.Position(expression.Pos())
			line := fmt.Sprintf("%s:%d", position.Filename, position.Line)
			lines[line] = true
		}
		if len(lines) > 0 {
			connectionLines[loadedPackage.PkgPath] = slices.Sorted(maps.Keys(lines))
		}
	}
	return connectionLines
}

// isNATSConnection reports whether expressionType is nats.Conn or a pointer to
// it, also when spelled through a type alias.
func isNATSConnection(expressionType types.Type) bool {
	unaliasedType := types.Unalias(expressionType)
	if pointer, isPointer := unaliasedType.(*types.Pointer); isPointer {
		unaliasedType = types.Unalias(pointer.Elem())
	}
	named, isNamed := unaliasedType.(*types.Named)
	if !isNamed {
		return false
	}
	typeName := named.Obj()
	if typeName.Pkg() == nil {
		return false
	}
	return typeName.Pkg().Path() == natsClientPackagePath && typeName.Name() == "Conn"
}

func TestIsNATSConnectionSeesThroughAliases(t *testing.T) {
	natsClientPackage := types.NewPackage(natsClientPackagePath, "nats")
	connectionTypeName := types.NewTypeName(token.NoPos, natsClientPackage, "Conn", nil)
	connectionType := types.NewNamed(connectionTypeName, types.NewStruct(nil, nil), nil)
	consumerPackage := types.NewPackage("example.com/consumer", "consumer")
	aliasTypeName := types.NewTypeName(token.NoPos, consumerPackage, "Connection", nil)
	connectionAlias := types.NewAlias(aliasTypeName, connectionType)
	pointerAliasTypeName := types.NewTypeName(token.NoPos, consumerPackage, "ConnectionPointer", nil)
	pointerAlias := types.NewAlias(pointerAliasTypeName, types.NewPointer(connectionType))

	if !isNATSConnection(types.NewPointer(connectionAlias)) {
		t.Error("a pointer to an alias of nats.Conn must count as a connection")
	}
	if !isNATSConnection(pointerAlias) {
		t.Error("an alias of *nats.Conn must count as a connection")
	}
}
