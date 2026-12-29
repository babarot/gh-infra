package infra

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/babarot/go-yaml/v2/ast"
	"github.com/babarot/go-yaml/v2/parser"

	"github.com/babarot/gh-infra/internal/manifest"
)

// notExported are the spec fields import never writes: GitHub does not return
// the values of secrets, and label_sync is no setting of the repository.
var notExported = []string{"secrets", "label_sync"}

func validateImportFields(fields []string) ([]string, error) {
	fields = slices.Clone(fields)
	for i, field := range fields {
		field = strings.TrimSpace(field)
		if !hasImportField(reflect.TypeFor[manifest.RepositorySpec](), strings.Split(field, ".")) {
			return nil, fmt.Errorf("unknown import field %q", field)
		}
		if slices.Contains(notExported, field) {
			return nil, fmt.Errorf("import does not export %q, so it cannot be selected", field)
		}
		if strings.HasPrefix(field, "pages.source.") {
			// Omitting path would default it to "/", changing the folder
			// Pages publishes from: branch and path stay together.
			return nil, fmt.Errorf("pages.source must be selected as a whole, not %q", field)
		}
		fields[i] = field
	}
	return fields, nil
}

func hasImportField(t reflect.Type, path []string) bool {
	if len(path) == 0 {
		return true
	}
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || path[0] == "" {
		return false
	}
	for f := range t.Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		if name != "-" && name == path[0] {
			return hasImportField(f.Type, path[1:])
		}
	}
	return false
}

// selectUnread returns the keys of unread (see CurrentState.Unread) that hold
// a selected field or are part of one. All are kept when none is selected.
func selectUnread(unread, fields []string) []string {
	if len(fields) == 0 {
		return unread
	}
	return slices.DeleteFunc(slices.Clone(unread), func(key string) bool {
		return !slices.ContainsFunc(fields, func(field string) bool {
			return key == field || strings.HasPrefix(key, field+".") || strings.HasPrefix(field, key+".")
		})
	})
}

// Filter the exported YAML rather than round-tripping its values through maps:
// custom marshaling, scalar quoting and the existing field order are retained.
func selectImportFields(data []byte, fields []string) ([]byte, error) {
	file, err := parser.ParseBytes(data, 0)
	if err != nil {
		return nil, err
	}
	if len(file.Docs) == 1 {
		if root, ok := file.Docs[0].Body.(*ast.MappingNode); ok {
			for _, entry := range root.Values {
				if entry.Key.String() == "spec" {
					if spec, ok := entry.Value.(*ast.MappingNode); ok {
						selectImportMapping(spec, "", fields)
						if len(spec.Values) == 0 {
							entry.IsFlowStyle = true
						}
						return []byte(file.String()), nil
					}
				}
			}
		}
	}
	return nil, fmt.Errorf("expected an exported Repository manifest with a spec mapping")
}

func selectImportMapping(mapping *ast.MappingNode, prefix string, fields []string) {
	mapping.Values = slices.DeleteFunc(mapping.Values, func(entry *ast.MappingValueNode) bool {
		path := prefix + entry.Key.String()
		if slices.Contains(fields, path) {
			return false
		}
		if nested, ok := entry.Value.(*ast.MappingNode); ok && slices.ContainsFunc(fields, func(field string) bool {
			return strings.HasPrefix(field, path+".")
		}) {
			selectImportMapping(nested, path+".", fields)
			return len(nested.Values) == 0
		}
		return true
	})
}
