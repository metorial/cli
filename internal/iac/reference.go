package iac

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

type reference struct {
	data     bool
	variable string
	typeName string
	name     string
	path     []string
}

// part is a piece of a string: either plain text or a reference.
type part struct {
	text      string
	reference *reference
}

// splitTemplate finds the references in a string and turns $${ into a plain ${.
func splitTemplate(text string) ([]part, error) {
	var parts []part
	var plain strings.Builder
	flush := func() {
		if plain.Len() > 0 {
			parts = append(parts, part{text: plain.String()})
			plain.Reset()
		}
	}

	for text != "" {
		switch {
		case strings.HasPrefix(text, "$${"):
			plain.WriteString("${")
			text = text[3:]
		case strings.HasPrefix(text, "${"):
			content, rest, closed := strings.Cut(text[2:], "}")
			if !closed {
				return nil, errors.New("${ has no closing }. Write $${ for a plain ${.")
			}
			reference, err := parseReference(content)
			if err != nil {
				return nil, err
			}
			flush()
			parts = append(parts, part{reference: reference})
			text = rest
		default:
			plain.WriteByte(text[0])
			text = text[1:]
		}
	}
	flush()
	return parts, nil
}

func parseReference(content string) (*reference, error) {
	invalid := fmt.Errorf("${%s} is not a reference. Use ${type.name.attribute}, ${data.type.name.attribute} or ${var.name}, and $${ for a plain ${.", content)

	names := strings.Split(content, ".")
	if names[0] == "var" {
		if len(names) != 2 || !validName(names[1]) {
			return nil, invalid
		}
		return &reference{variable: names[1]}, nil
	}

	result := &reference{}
	if names[0] == "data" {
		result.data = true
		names = names[1:]
	}
	if len(names) < 3 || !validName(names[0]) || !validName(names[1]) || !validName(names[2]) {
		return nil, invalid
	}
	result.typeName, result.name, result.path = names[0], names[1], names[2:]
	return result, nil
}

// validName follows Terraform's rule for names.
func validName(name string) bool {
	for i, char := range name {
		if char == '_' || unicode.IsLetter(char) {
			continue
		}
		if i == 0 || (char != '-' && !unicode.IsDigit(char)) {
			return false
		}
	}
	return name != ""
}

func (r *reference) String() string {
	if r.variable != "" {
		return "${var." + r.variable + "}"
	}
	return "${" + r.address() + "." + strings.Join(r.path, ".") + "}"
}

func (r *reference) address() string {
	return address(r.data, r.typeName, r.name)
}

func address(data bool, typeName, name string) string {
	if data {
		return "data." + typeName + "." + name
	}
	return typeName + "." + name
}

func terraformAddress(data bool, typeName, name string) string {
	return address(data, providerPrefix+typeName, name)
}

// target is what a reference points to. Its expression is valid HCL.
type target struct {
	attribute  *Attribute
	expression string
	secret     bool
}

func (t *translator) resolve(ref *reference) (target, error) {
	if ref.variable != "" {
		variable, ok := t.variables[ref.variable]
		if !ok {
			return target{}, fmt.Errorf("%s: there is no variable %s.%s", ref, ref.variable, didYouMean(ref.variable, slices.Collect(maps.Keys(t.variables))))
		}
		return target{expression: "var." + ref.variable, secret: variable.Secret}, nil
	}

	section := "resources"
	if ref.data {
		section = "data"
	}
	if !t.declared[ref.address()] {
		return target{}, fmt.Errorf("%s: %s.%s is not in %s.%s", ref, ref.typeName, ref.name, section, didYouMean(ref.address(), slices.Collect(maps.Keys(t.declared))))
	}
	attributes, ok := t.attributes(ref.data, ref.typeName)
	if !ok {
		// The unknown type has been reported where it is declared.
		return target{}, nil
	}

	expression := terraformAddress(ref.data, ref.typeName, ref.name)
	attribute := &Attribute{Type: "object", Attributes: attributes}
	for i, name := range ref.path {
		switch attribute.Type {
		case "object":
			next, ok := attribute.Attributes[name]
			if !ok {
				return target{}, fmt.Errorf("%s: %s has no attribute %s.%s", ref, strings.Join(append([]string{ref.address()}, ref.path[:i]...), "."), name, didYouMean(name, slices.Collect(maps.Keys(attribute.Attributes))))
			}
			if next.WriteOnly != nil {
				return target{}, fmt.Errorf("%s: %s is never returned by Metorial, so nothing can refer to it.", ref, name)
			}
			expression += "." + name
			attribute = next
		case "map":
			key := strings.Join(ref.path[i:], ".")
			return target{attribute: &Attribute{Type: "string"}, expression: expression + "[" + quoteHCL(key) + "]"}, nil
		default:
			return target{}, fmt.Errorf("%s: %s is a %s, so nothing can follow it.", ref, ref.path[i-1], attribute.Type)
		}
	}
	return target{attribute: attribute, expression: expression}, nil
}

func escapeTemplate(text string) string {
	return strings.NewReplacer("${", "$${", "%{", "%%{").Replace(text)
}

func quoteHCL(text string) string {
	var quoted strings.Builder
	for _, char := range escapeTemplate(text) {
		switch {
		case char == '"' || char == '\\':
			quoted.WriteString(`\` + string(char))
		case unicode.IsPrint(char):
			quoted.WriteRune(char)
		case char > 0xffff:
			quoted.WriteString(fmt.Sprintf(`\U%08x`, char))
		default:
			quoted.WriteString(`\u` + fmt.Sprintf("%04s", strconv.FormatInt(int64(char), 16)))
		}
	}
	return `"` + quoted.String() + `"`
}

// accepts says whether a value of type from fits, with the conversions Terraform does by itself.
// Variables have no type of their own: they are text that Terraform converts.
func (a *Attribute) accepts(from *Attribute) bool {
	if from == nil {
		return a.isScalar() || a.Type == "dynamic"
	}
	if a.Type == "dynamic" || from.Type == "dynamic" {
		return true
	}
	switch a.Type {
	case "string":
		return from.isScalar()
	case "number", "integer":
		return from.Type == "number" || from.Type == "integer"
	case "list", "set":
		return (from.Type == "list" || from.Type == "set") && a.Element.accepts(from.Element)
	default:
		return a.Type == from.Type
	}
}

func (a *Attribute) isScalar() bool {
	switch a.Type {
	case "string", "number", "integer", "bool":
		return true
	}
	return false
}

func (a *Attribute) describe() string {
	switch a.Type {
	case "string":
		return "text"
	case "integer":
		return "a whole number"
	case "bool":
		return "true or false"
	case "map":
		if a.Element != nil {
			return "a map of objects"
		}
		return "a map of texts"
	case "object":
		return "an object"
	case "list", "set":
		return "a list"
	case "dynamic":
		return "any value"
	}
	return "a " + a.Type
}
