package virtualmodels

import (
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestDefinitionMatchesAPIFields(t *testing.T) {
	expected, err := os.ReadFile("testdata/definition-fields.txt")
	if err != nil {
		t.Fatal(err)
	}

	var fields []string
	var visit func(reflect.Type, string)
	visit = func(typ reflect.Type, prefix string) {
		switch typ.Kind() {
		case reflect.Pointer, reflect.Map, reflect.Slice:
			visit(typ.Elem(), prefix)
		case reflect.Struct:
			for _, field := range reflect.VisibleFields(typ) {
				name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
				yamlName, _, _ := strings.Cut(field.Tag.Get("yaml"), ",")
				if name == "" || name != yamlName {
					t.Errorf("%s.%s must have matching JSON and YAML names", typ, field.Name)
				}
				fields = append(fields, prefix+name)
				visit(field.Type, prefix+name+".")
			}
		}
	}

	visit(reflect.TypeFor[Definition](), "")
	slices.Sort(fields)
	if actual := strings.Join(fields, "\n") + "\n"; actual != string(expected) {
		t.Fatalf("update the CLI definition to match the generated API fields\nAPI:\n%s\nCLI:\n%s", expected, actual)
	}
}
