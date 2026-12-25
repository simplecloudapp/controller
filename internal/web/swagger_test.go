package web

import (
	"encoding/json"
	"fmt"
	"testing"
)

// swag rc4 dropped the enum values of enum types used as struct fields,
// keeping only x-enum-varnames. Generated clients then sent the Go constant
// names instead of the values.
func TestSwaggerSpecEnumsKeepTheirValues(t *testing.T) {
	walkSwaggerSpec(t, func(path string, node map[string]any) {
		varNames, ok := node["x-enum-varnames"].([]any)
		if !ok {
			return
		}
		values, _ := node["enum"].([]any)
		if len(values) != len(varNames) {
			t.Errorf("%s: %d enum values for %d x-enum-varnames", path, len(values), len(varNames))
		}
	})
}

// walkSwaggerSpec calls visit for every object in the embedded swagger.json.
func walkSwaggerSpec(t *testing.T, visit func(path string, node map[string]any)) {
	t.Helper()
	data, err := swaggerJSON.ReadFile("docs/swagger.json")
	if err != nil {
		t.Fatalf("read swagger.json: %v", err)
	}
	var spec any
	if err := json.Unmarshal(data, &spec); err != nil {
		t.Fatalf("parse swagger.json: %v", err)
	}
	walkJSON("$", spec, visit)
}

func walkJSON(path string, node any, visit func(path string, node map[string]any)) {
	switch value := node.(type) {
	case map[string]any:
		visit(path, value)
		for key, child := range value {
			walkJSON(path+"."+key, child, visit)
		}
	case []any:
		for i, child := range value {
			walkJSON(fmt.Sprintf("%s[%d]", path, i), child, visit)
		}
	}
}

// swag rc5 wrapped request bodies in oneOf [{type: object}, {$ref}]. Every
// valid body matches both branches, so validators rejected it.
func TestSwaggerSpecOneOfHasNoCatchAllObjectBranch(t *testing.T) {
	walkSwaggerSpec(t, func(path string, node map[string]any) {
		branches, _ := node["oneOf"].([]any)
		for i, branch := range branches {
			schema, _ := branch.(map[string]any)
			if len(schema) == 1 && schema["type"] == "object" {
				t.Errorf("%s.oneOf[%d]: bare object branch matches every object body", path, i)
			}
		}
	})
}
