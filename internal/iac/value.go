package iac

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// scope is what a value inherits from the attributes around it.
type scope struct {
	path      string
	ref       string
	writeOnly bool
}

// object translates the attributes of a resource or of a nested object. Missing ones are reported at owner.
func (t *translator) object(owner *yaml.Node, entries []entry, attributes map[string]*Attribute, outer scope) map[string]any {
	output := map[string]any{}
	set := map[string]bool{}
	for _, item := range entries {
		name := item.key.Value
		inner := outer
		inner.path = join(outer.path, name)

		attribute, ok := attributes[name]
		switch {
		case !ok:
			writable := slices.DeleteFunc(slices.Collect(maps.Keys(attributes)), func(name string) bool { return attributes[name].Mode == modeComputed })
			t.problem(item.key, outer.path, "unknown attribute %s.%s", name, didYouMean(name, writable))
			continue
		case attribute.Mode == modeComputed:
			t.problem(item.key, inner.path, "is set by Metorial. Remove it.")
			continue
		}

		if isNull(item.value) {
			if attribute.Mode != modeRequired {
				output[name] = nil
			}
			continue
		}
		set[name] = true
		inner.ref = attribute.Ref
		inner.writeOnly = outer.writeOnly || attribute.WriteOnly != nil
		if attribute.Codec == codecJSON {
			output[name] = t.jsonText(item.value, inner)
		} else {
			output[name] = t.value(item.value, attribute, inner)
		}
	}

	for _, name := range slices.Sorted(maps.Keys(attributes)) {
		if attributes[name].Mode == modeRequired && !set[name] {
			t.problem(owner, outer.path, "%s is missing.", name)
		}
	}
	return output
}

func (t *translator) value(node *yaml.Node, attribute *Attribute, current scope) any {
	if isText(node) {
		return t.text(node, attribute, current)
	}

	switch attribute.Type {
	case "dynamic":
		return t.dynamic(node, current)
	case "bool":
		if node.ShortTag() == "!!bool" {
			return t.plainScalar(node, current.path)
		}
	case "integer":
		if node.ShortTag() == "!!int" {
			return t.plainScalar(node, current.path)
		}
	case "number":
		if tag := node.ShortTag(); tag == "!!int" || tag == "!!float" {
			return t.plainScalar(node, current.path)
		}
	case "string":
		if node.Kind == yaml.ScalarNode && !isNull(node) {
			t.problem(node, current.path, "must be text. Put it in quotes: %q.", node.Value)
			return nil
		}
	case "map":
		if node.Kind == yaml.MappingNode {
			element := attribute.Element
			if element == nil {
				element = &Attribute{Type: "string"}
			}
			output := map[string]any{}
			for _, item := range t.entries(node, current.path) {
				inner := current
				inner.path = join(current.path, item.key.Value)
				output[t.key(item.key, current.path)] = t.value(item.value, element, inner)
			}
			return output
		}
	case "list", "set":
		if node.Kind == yaml.SequenceNode {
			output := []any{}
			for i, item := range node.Content {
				inner := current
				inner.path = fmt.Sprintf("%s[%d]", current.path, i)
				output = append(output, t.value(item, attribute.Element, inner))
			}
			return output
		}
	case "object":
		if node.Kind == yaml.MappingNode {
			output := t.object(node, t.entries(node, current.path), attribute.Attributes, current)
			t.checkTagged(node, attribute, output, current.path)
			return output
		}
	}

	t.problem(node, current.path, "must be %s.", attribute.describe())
	return nil
}

func (t *translator) checkTagged(node *yaml.Node, attribute *Attribute, values map[string]any, path string) {
	if len(attribute.Tagged) == 0 {
		return
	}
	var set []string
	for _, name := range attribute.Tagged {
		if _, ok := values[name]; ok && !isNull(find(node, name)) {
			set = append(set, name)
		}
	}
	switch {
	case len(set) == 0:
		t.problem(node, path, "needs one of %s.", strings.Join(attribute.Tagged, ", "))
	case len(set) > 1:
		t.problem(node, path, "has %s. Only one of them can be set.", strings.Join(set, " and "))
	}
}

// text translates a string, which can stand for any type if it is nothing but a reference.
func (t *translator) text(node *yaml.Node, attribute *Attribute, current scope) any {
	parts, err := splitTemplate(node.Value)
	if err != nil {
		t.problem(node, current.path, "%s", err)
		return nil
	}

	whole := len(parts) == 1 && parts[0].reference != nil
	hasReference := slices.ContainsFunc(parts, func(item part) bool { return item.reference != nil })
	if !whole && attribute.Type != "string" && attribute.Type != "dynamic" {
		t.problem(node, current.path, "must be %s, not text.", attribute.describe())
		return nil
	}
	if attribute.Codec == codecSourceDir {
		if hasReference {
			t.problem(node, current.path, "must be a plain path without references.")
			return nil
		}
		return escapeTemplate(t.movePath(node, current.path, plainText(parts)))
	}
	if !hasReference && len(attribute.Enum) > 0 && !slices.Contains(attribute.Enum, plainText(parts)) {
		t.problem(node, current.path, "must be one of %s, not %q.%s", strings.Join(attribute.Enum, ", "), node.Value, didYouMean(node.Value, attribute.Enum))
		return nil
	}

	expected := attribute
	if !whole {
		expected = &Attribute{Type: "string"}
	}
	var output strings.Builder
	for _, item := range parts {
		if item.reference == nil {
			output.WriteString(escapeTemplate(item.text))
			continue
		}
		expression, ok := t.expression(node, item.reference, expected, current)
		if !ok {
			return nil
		}
		output.WriteString("${" + expression + "}")
	}
	return output.String()
}

func plainText(parts []part) string {
	var text strings.Builder
	for _, item := range parts {
		text.WriteString(item.text)
	}
	return text.String()
}

func (t *translator) expression(node *yaml.Node, ref *reference, expected *Attribute, current scope) (string, bool) {
	found, err := t.resolve(ref)
	switch {
	case err != nil:
		t.problem(node, current.path, "%s", err)
	case found.expression == "":
		// Reported already.
	case found.secret && !current.writeOnly:
		t.problem(node, current.path, "%s is secret, and this attribute would show it. Secrets only work where Metorial never returns the value.", ref)
	case !expected.accepts(found.attribute):
		t.problem(node, current.path, "must be %s, but %s is %s.", expected.describe(), ref, found.describe())
	case current.ref != "" && len(ref.path) == 1 && ref.path[0] == "id" && ref.typeName != current.ref:
		t.problem(node, current.path, "needs the ID of a %s, but %s is the ID of a %s.", current.ref, ref, ref.typeName)
	default:
		return found.expression, true
	}
	return "", false
}

func (t target) describe() string {
	if t.attribute == nil {
		return "text"
	}
	return t.attribute.describe()
}

// key translates a key that customers choose. Terraform reads references in keys too.
func (t *translator) key(node *yaml.Node, path string) string {
	parts, err := splitTemplate(node.Value)
	if err != nil {
		t.problem(node, path, "%s", err)
		return ""
	}
	if slices.ContainsFunc(parts, func(item part) bool { return item.reference != nil }) {
		t.problem(node, path, "the key %s can't have a reference.", node.Value)
		return ""
	}
	return escapeTemplate(plainText(parts))
}

func (t *translator) dynamic(node *yaml.Node, current scope) any {
	switch {
	case node.Kind == yaml.MappingNode:
		output := map[string]any{}
		for _, item := range t.entries(node, current.path) {
			inner := current
			inner.path = join(current.path, item.key.Value)
			output[t.key(item.key, current.path)] = t.dynamic(item.value, inner)
		}
		return output
	case node.Kind == yaml.SequenceNode:
		output := []any{}
		for i, item := range node.Content {
			inner := current
			inner.path = fmt.Sprintf("%s[%d]", current.path, i)
			output = append(output, t.dynamic(item, inner))
		}
		return output
	case isText(node):
		return t.text(node, &Attribute{Type: "dynamic"}, current)
	}
	return t.plainScalar(node, current.path)
}

var jsonEscapes = regexp.MustCompile(`\\.`)

// jsonText writes any value into an attribute that Terraform takes as a string with JSON. It stays an
// expression, so that references inside of it work.
func (t *translator) jsonText(node *yaml.Node, current scope) any {
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(t.dynamic(node, current)); err != nil {
		t.problem(node, current.path, "can't be written as JSON.")
		return nil
	}

	// HCL reads JSON, except for two escapes.
	expression := jsonEscapes.ReplaceAllStringFunc(strings.TrimSpace(encoded.String()), func(escape string) string {
		switch escape {
		case `\b`:
			return `\u0008`
		case `\f`:
			return `\u000c`
		}
		return escape
	})
	return "${jsonencode(" + expression + ")}"
}

func (t *translator) plainScalar(node *yaml.Node, path string) any {
	switch node.ShortTag() {
	case "!!null":
		return nil
	case "!!bool", "!!int", "!!float":
		if !t.document.positions || json.Valid([]byte(node.Value)) {
			return json.RawMessage(node.Value)
		}
		var value any
		if err := node.Decode(&value); err != nil {
			t.problem(node, path, "%q is not a valid value.", node.Value)
			return nil
		}
		if number, ok := value.(float64); ok && (math.IsInf(number, 0) || math.IsNaN(number)) {
			t.problem(node, path, "%s is not a number that can be saved.", node.Value)
			return nil
		}
		return value
	}
	t.problem(node, path, "the YAML tag %s doesn't work here.", node.ShortTag())
	return nil
}

func find(node *yaml.Node, name string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == name {
			return node.Content[i+1]
		}
	}
	return nil
}

func findPath(node *yaml.Node, path string) *yaml.Node {
	for _, name := range strings.Split(path, ".") {
		node = find(node, name)
	}
	return node
}

func (t *translator) checkDataSource(current block, entries []entry) {
	source := t.spec.DataSources[current.typeName]
	var by []string
	for _, item := range entries {
		if slices.Contains(source.By, item.key.Value) && !isNull(item.value) {
			by = append(by, item.key.Value)
		}
	}
	switch {
	case len(by) == 0:
		t.problem(current.name, current.path(), "needs %s to find it.", strings.Join(source.By, " or "))
	case len(by) > 1:
		t.problem(current.name, current.path(), "has %s. Only one of them can be set.", strings.Join(by, " and "))
	}
	for _, parent := range source.Parents {
		if isNull(find(current.body, parent)) {
			t.problem(current.name, current.path(), "%s is missing.", parent)
		}
	}
}

func (t *translator) checkCombinations(current block) {
	resource := t.spec.Resources[current.typeName]
	isSet := func(path string) bool { return !isNull(findPath(current.body, path)) }

	for _, rule := range resource.ExactlyOneOf {
		var set, choices []string
		var groups [][]string
		for _, group := range rule.Groups {
			// A nested attribute only counts while the object around it is set.
			counts := !slices.ContainsFunc(group, func(path string) bool {
				end := strings.LastIndex(path, ".")
				return end >= 0 && !isSet(path[:end])
			})
			if !counts {
				continue
			}
			groups = append(groups, group)
			choices = append(choices, strings.Join(group, " with "))
			for _, path := range group {
				if isSet(path) && !slices.Contains(set, path) {
					set = append(set, path)
				}
			}
		}
		fits := slices.ContainsFunc(groups, func(group []string) bool {
			return len(group) == len(set) && !slices.ContainsFunc(group, func(path string) bool { return !slices.Contains(set, path) })
		})
		switch {
		case len(groups) == 0 || fits:
		case len(set) == 0:
			t.problem(current.name, current.path(), "needs one of %s.", strings.Join(choices, ", "))
		case len(set) == 1:
			t.problem(current.name, current.path(), "%s doesn't work alone. Set one of %s.", set[0], strings.Join(choices, ", "))
		default:
			t.problem(current.name, current.path(), "%s can't be set together. Set one of %s.", strings.Join(set, " and "), strings.Join(choices, ", "))
		}
	}

	for _, rule := range resource.OnlyWith {
		if isSet(rule.Attribute) && !slices.ContainsFunc(rule.With, isSet) {
			t.problem(current.name, join(current.path(), rule.Attribute), "only works with %s.", strings.Join(rule.With, " or "))
		}
	}
}
