// Package iac translates a Metorial config (YAML, JSON or the output of @metorial/iac) to Terraform's
// JSON syntax. It never touches files, the environment or the network.
package iac

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	configVersion   = "1"
	providerPrefix  = "metorial_"
	providerSource  = "metorial/metorial"
	providerVersion = "~> 1.0"
	requiredVersion = ">= 1.11"
)

type Options struct {
	// ConfigDir and OutputDir are absolute. Paths in the config count from the first one and are
	// rewritten to count from the second one, where Terraform runs.
	ConfigDir string
	OutputDir string
	// StatePath is where the state goes if the config has no backend, counted from OutputDir.
	// Empty: nothing is written about the state.
	StatePath string
}

type Result struct {
	// JSON is the content of main.tf.json.
	JSON      []byte
	Variables []Variable
	// Terraform is the terraform block as JSON. Terraform needs an init when it changes.
	Terraform []byte
	// Backend is the terraform.backend block as JSON, or nil.
	Backend []byte
	// LocalState is true if the config has no backend.
	LocalState bool

	addresses map[string]bool
}

type Variable struct {
	Name       string
	Secret     bool
	HasDefault bool
}

type translator struct {
	document  *Document
	spec      *Spec
	options   Options
	problems  Problems
	variables map[string]Variable
	declared  map[string]bool
}

type entry struct {
	key   *yaml.Node
	value *yaml.Node
}

// Translate checks the config against the spec. If something is wrong, the error is Problems.
func Translate(document *Document, spec *Spec, options Options) (*Result, error) {
	t := &translator{
		document:  document,
		spec:      spec,
		options:   options,
		variables: map[string]Variable{},
		declared:  map[string]bool{},
	}

	sections := map[string]*yaml.Node{}
	known := []string{"$schema", "version", "variables", "data", "resources", "backend", "imports"}
	for _, item := range t.entries(document.root, "") {
		if !slices.Contains(known, item.key.Value) {
			t.problem(item.key, "", "unknown key %s.%s", item.key.Value, didYouMean(item.key.Value, known))
			continue
		}
		sections[item.key.Value] = item.value
	}
	if len(t.problems) == 0 || sections["version"] != nil {
		t.checkVersion(sections["version"])
	}

	terraform := map[string]any{
		"required_version": requiredVersion,
		"required_providers": map[string]any{
			"metorial": map[string]any{"source": providerSource, "version": providerVersion},
		},
	}
	output := map[string]any{"terraform": terraform}
	result := &Result{addresses: t.declared}

	if variables := t.translateVariables(sections["variables"], result); len(variables) > 0 {
		output["variable"] = variables
	}

	data := t.declare(sections["data"], true)
	resources := t.declare(sections["resources"], false)
	if blocks := t.translateBlocks(data); len(blocks) > 0 {
		output["data"] = blocks
	}
	if blocks := t.translateBlocks(resources); len(blocks) > 0 {
		output["resource"] = blocks
	}
	if imports := t.translateImports(sections["imports"]); len(imports) > 0 {
		output["import"] = imports
	}

	backend := t.translateBackend(sections["backend"])
	if backend == nil {
		result.LocalState = true
		if options.StatePath != "" {
			backend = map[string]any{"local": map[string]any{
				"path":          filepath.ToSlash(options.StatePath),
				"workspace_dir": filepath.ToSlash(options.StatePath) + ".d",
			}}
		}
	}
	if backend != nil {
		terraform["backend"] = backend
	}

	if len(t.problems) > 0 {
		sortProblems(t.problems)
		return nil, t.problems
	}

	var err error
	if backend != nil {
		if result.Backend, err = encode(backend); err != nil {
			return nil, err
		}
	}
	if result.Terraform, err = encode(terraform); err != nil {
		return nil, err
	}
	result.JSON, err = encode(output)
	return result, err
}

func encode(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return nil, fmt.Errorf("metorial: can't write the Terraform config: %w", err)
	}
	return buffer.Bytes(), nil
}

func isNull(node *yaml.Node) bool {
	return node == nil || (node.Kind == yaml.ScalarNode && node.ShortTag() == "!!null")
}

func isText(node *yaml.Node) bool {
	if node.Kind != yaml.ScalarNode {
		return false
	}
	// A date without quotes is text, as it has no type of its own in a config.
	return node.ShortTag() == "!!str" || node.ShortTag() == "!!timestamp"
}

func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

// entries returns the pairs of an object. Nothing at all counts as an empty object.
func (t *translator) entries(node *yaml.Node, path string) []entry {
	if isNull(node) {
		return nil
	}
	if node.Kind != yaml.MappingNode {
		t.problem(node, path, "must be an object with keys and values.")
		return nil
	}

	seen := map[string]bool{}
	var entries []entry
	for i := 0; i+1 < len(node.Content); i += 2 {
		key := node.Content[i]
		if key.Kind != yaml.ScalarNode {
			t.problem(key, path, "a key must be text.")
			continue
		}
		if seen[key.Value] {
			t.problem(key, join(path, key.Value), "is there twice.")
			continue
		}
		seen[key.Value] = true
		entries = append(entries, entry{key: key, value: node.Content[i+1]})
	}
	return entries
}

func (t *translator) checkVersion(node *yaml.Node) {
	if node == nil {
		t.problem(t.document.root, "", "version is missing. Add \"version: %s\" at the top.", configVersion)
		return
	}
	if node.Value != configVersion || node.ShortTag() != "!!int" {
		t.problem(node, "version", "must be %s. If the config needs a newer version, update the CLI.", configVersion)
	}
}

// Terraform uses these names for something else.
var reservedVariables = []string{"source", "version", "providers", "count", "for_each", "lifecycle", "depends_on", "locals"}

func (t *translator) translateVariables(node *yaml.Node, result *Result) map[string]any {
	output := map[string]any{}
	settings := []string{"secret", "description", "default"}
	for _, item := range t.entries(node, "variables") {
		variable := Variable{Name: item.key.Value}
		path := join("variables", variable.Name)
		if !t.checkName(item.key, path) {
			continue
		}
		if slices.Contains(reservedVariables, variable.Name) {
			t.problem(item.key, path, "Terraform reserves this name. Use another one.")
			continue
		}

		// Terraform reads descriptions and defaults of variables as they are, without escapes.
		block := map[string]any{"type": "string"}
		var defaultKey *yaml.Node
		for _, setting := range t.entries(item.value, path) {
			settingPath := join(path, setting.key.Value)
			if isNull(setting.value) {
				continue
			}
			switch setting.key.Value {
			case "secret":
				if setting.value.ShortTag() != "!!bool" {
					t.problem(setting.value, settingPath, "must be true or false.")
					continue
				}
				_ = setting.value.Decode(&variable.Secret)
			case "description":
				if !isText(setting.value) {
					t.problem(setting.value, settingPath, "must be text.")
					continue
				}
				block["description"] = setting.value.Value
			case "default":
				if setting.value.Kind != yaml.ScalarNode {
					t.problem(setting.value, settingPath, "must be text, a number, or true or false.")
					continue
				}
				defaultKey = setting.key
				variable.HasDefault = true
				block["default"] = setting.value.Value
			default:
				t.problem(setting.key, settingPath, "unknown setting.%s", didYouMean(setting.key.Value, settings))
			}
		}
		if variable.Secret {
			block["sensitive"], block["ephemeral"] = true, true
			if variable.HasDefault {
				t.problem(defaultKey, join(path, "default"), "a secret can't have a default, because it would end up in a file. Set METORIAL_VAR_%s instead.", variable.Name)
			}
		}

		t.variables[variable.Name] = variable
		result.Variables = append(result.Variables, variable)
		output[variable.Name] = block
	}
	return output
}

func (t *translator) checkName(node *yaml.Node, path string) bool {
	if validName(node.Value) {
		return true
	}
	t.problem(node, path, "is not a valid name. Start with a letter or _, then use letters, digits, _ and -.")
	return false
}

// block is one resource or data source.
type block struct {
	data     bool
	typeName string
	name     *yaml.Node
	body     *yaml.Node
}

func (b block) path() string {
	return address(b.data, b.typeName, b.name.Value)
}

func (t *translator) attributes(data bool, typeName string) (map[string]*Attribute, bool) {
	if data {
		if source, ok := t.spec.DataSources[typeName]; ok {
			return source.Attributes, true
		}
	} else if resource, ok := t.spec.Resources[typeName]; ok {
		return resource.Attributes, true
	}
	return nil, false
}

// declare lists what there is, so that references can point to something further down.
func (t *translator) declare(node *yaml.Node, data bool) []block {
	section, kind, known := "resources", "resource", slices.Collect(maps.Keys(t.spec.Resources))
	if data {
		section, kind, known = "data", "data source", slices.Collect(maps.Keys(t.spec.DataSources))
	}

	var blocks []block
	for _, item := range t.entries(node, section) {
		typeName := item.key.Value
		_, ok := t.attributes(data, typeName)
		if !ok {
			t.problem(item.key, "", "there is no %s called %s.%s", kind, typeName, didYouMean(typeName, known))
		}
		for _, named := range t.entries(item.value, join(section, typeName)) {
			current := block{data: data, typeName: typeName, name: named.key, body: named.value}
			t.declared[current.path()] = true
			if t.checkName(named.key, current.path()) && ok {
				blocks = append(blocks, current)
			}
		}
	}
	return blocks
}

func (t *translator) translateBlocks(blocks []block) map[string]any {
	output := map[string]any{}
	for _, current := range blocks {
		terraformType := providerPrefix + current.typeName
		named, ok := output[terraformType].(map[string]any)
		if !ok {
			named = map[string]any{}
			output[terraformType] = named
		}
		named[current.name.Value] = t.translateBlock(current)
	}
	return output
}

func (t *translator) translateBlock(current block) map[string]any {
	path := current.path()
	attributes, _ := t.attributes(current.data, current.typeName)
	entries := t.entries(current.body, path)

	// These belong to Terraform, not to the resource itself.
	settings := map[string]*yaml.Node{}
	if !current.data {
		entries = slices.DeleteFunc(entries, func(item entry) bool {
			name := item.key.Value
			if _, taken := attributes[name]; taken || (name != "depends_on" && name != "prevent_destroy") {
				return false
			}
			settings[name] = item.value
			return true
		})
	}

	before := len(t.problems)
	output := t.object(current.name, entries, attributes, scope{path: path})
	if len(t.problems) == before {
		if current.data {
			t.checkDataSource(current, entries)
		} else {
			t.checkCombinations(current)
		}
	}
	if node := settings["depends_on"]; !isNull(node) {
		output["depends_on"] = t.translateDependsOn(node, join(path, "depends_on"))
	}
	if node := settings["prevent_destroy"]; !isNull(node) {
		if node.ShortTag() == "!!bool" {
			output["lifecycle"] = map[string]any{"prevent_destroy": t.plainScalar(node, path)}
		} else {
			t.problem(node, join(path, "prevent_destroy"), "must be true or false.")
		}
	}
	return output
}

func (t *translator) translateDependsOn(node *yaml.Node, path string) []any {
	output := []any{}
	if node.Kind != yaml.SequenceNode {
		t.problem(node, path, "must be a list, like [portal.main].")
		return output
	}
	for _, item := range node.Content {
		if data, typeName, name, ok := t.parseAddress(item, path); ok {
			output = append(output, terraformAddress(data, typeName, name))
		}
	}
	return output
}

// parseAddress reads the name of something that has to be in the config.
func (t *translator) parseAddress(node *yaml.Node, path string) (data bool, typeName, name string, ok bool) {
	if !isText(node) || !t.declared[node.Value] {
		t.problem(node, path, "%q is not in the config.%s", node.Value, didYouMean(node.Value, slices.Collect(maps.Keys(t.declared))))
		return false, "", "", false
	}
	text, data := strings.CutPrefix(node.Value, "data.")
	typeName, name, _ = strings.Cut(text, ".")
	return data, typeName, name, true
}

func (t *translator) translateImports(node *yaml.Node) []any {
	var output []any
	for _, item := range t.entries(node, "imports") {
		path := join("imports", item.key.Value)
		data, typeName, name, ok := t.parseAddress(item.key, "imports")
		if !ok {
			continue
		}
		if data {
			t.problem(item.key, "imports", "%s is only read, so it can't be imported.", item.key.Value)
			continue
		}

		id := t.value(item.value, &Attribute{Type: "string"}, scope{path: path})
		if resource := t.spec.Resources[typeName]; resource != nil && isText(item.value) && !strings.Contains(item.value.Value, "${") {
			parts := strings.Split(item.value.Value, "/")
			if len(parts) != max(1, len(resource.ImportID)) || slices.Contains(parts, "") {
				t.problem(item.value, path, "the ID must have the form %s.", strings.Join(resource.ImportID, "/"))
			}
		}
		output = append(output, map[string]any{"to": terraformAddress(false, typeName, name), "id": id})
	}
	return output
}

func (t *translator) translateBackend(node *yaml.Node) map[string]any {
	if isNull(node) {
		return nil
	}
	entries := t.entries(node, "backend")
	if node.Kind != yaml.MappingNode {
		return nil
	}
	if len(entries) != 1 {
		t.problem(node, "backend", "needs exactly one type, like { s3: { bucket: my-state, key: metorial, region: us-east-1 } }.")
		return nil
	}

	kind := entries[0].key.Value
	settings := map[string]any{}
	for _, item := range t.entries(entries[0].value, join("backend", kind)) {
		path := join(join("backend", kind), item.key.Value)
		value := t.backendValue(item.value, path)
		if text, ok := value.(string); ok && kind == "local" && (item.key.Value == "path" || item.key.Value == "workspace_dir") {
			value = t.movePath(item.value, path, text)
		}
		settings[item.key.Value] = value
	}
	return map[string]any{kind: settings}
}

// backendValue takes plain values only: Terraform doesn't evaluate a backend, and OpenTofu does.
func (t *translator) backendValue(node *yaml.Node, path string) any {
	switch node.Kind {
	case yaml.MappingNode:
		output := map[string]any{}
		for _, item := range t.entries(node, path) {
			output[item.key.Value] = t.backendValue(item.value, join(path, item.key.Value))
		}
		return output
	case yaml.SequenceNode:
		output := []any{}
		for _, item := range node.Content {
			output = append(output, t.backendValue(item, path))
		}
		return output
	}
	if isText(node) {
		if strings.Contains(node.Value, "${") || strings.Contains(node.Value, "%{") {
			t.problem(node, path, "a backend can't use references. Leave secrets out and set them in the environment, such as AWS_PROFILE for s3.")
		}
		return node.Value
	}
	return t.plainScalar(node, path)
}

func (t *translator) movePath(node *yaml.Node, path, value string) string {
	if value == "" || filepath.IsAbs(value) {
		return value
	}
	moved, err := filepath.Rel(t.options.OutputDir, filepath.Join(t.options.ConfigDir, value))
	if err != nil {
		t.problem(node, path, "can't find a way from %s to this folder.", t.options.OutputDir)
		return value
	}
	return filepath.ToSlash(moved)
}
