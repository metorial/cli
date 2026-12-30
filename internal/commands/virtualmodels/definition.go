package virtualmodels

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

const (
	fileExtension = ".yaml"
	maxFileBytes  = 1024 * 1024

	maxNameLength        = 200
	maxDescriptionLength = 2000
)

var slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,99}$`)

// Document is one file. The order of the fields is the order they are written in.
type Document struct {
	Slug        string      `yaml:"slug"`
	Name        text        `yaml:"name"`
	Description text        `yaml:"description,omitempty"`
	Definition  *Definition `yaml:"definition"`
}

type Definition struct {
	MaxEstimatedRequestCostUSD *float64          `yaml:"max_estimated_request_cost_usd,omitempty" json:"max_estimated_request_cost_usd,omitempty"`
	Decision                   *Decision         `yaml:"decision,omitempty" json:"decision,omitempty"`
	Signals                    map[string]Signal `yaml:"signals,omitempty" json:"signals,omitempty"`
	Rules                      []Rule            `yaml:"rules" json:"rules"`
	Default                    Default           `yaml:"default" json:"default"`
	Stickiness                 *Stickiness       `yaml:"stickiness,omitempty" json:"stickiness,omitempty"`
}

type Decision struct {
	Model        string          `yaml:"model" json:"model"`
	ConnectionID string          `yaml:"connection_id,omitempty" json:"connection_id,omitempty"`
	TimeoutMs    *wholeNumber    `yaml:"timeout_ms,omitempty" json:"timeout_ms,omitempty"`
	OnError      string          `yaml:"on_error,omitempty" json:"on_error,omitempty"`
	Context      DecisionContext `yaml:"context,omitempty" json:"context,omitzero"`
}

type DecisionContext struct {
	PriorTurns       *wholeNumber `yaml:"prior_turns,omitempty" json:"prior_turns,omitempty"`
	MaxChars         *wholeNumber `yaml:"max_chars,omitempty" json:"max_chars,omitempty"`
	IncludeSystem    *bool        `yaml:"include_system,omitempty" json:"include_system,omitempty"`
	IncludeToolNames *bool        `yaml:"include_tool_names,omitempty" json:"include_tool_names,omitempty"`
}

type Signal struct {
	Type         string          `yaml:"type" json:"type"`
	Instructions text            `yaml:"instructions" json:"instructions"`
	Options      map[string]text `yaml:"options,omitempty" json:"options,omitempty"`
	Levels       []text          `yaml:"levels,omitempty" json:"levels,omitempty"`
}

type Rule struct {
	ID           string        `yaml:"id" json:"id"`
	Description  text          `yaml:"description,omitempty" json:"description,omitempty"`
	When         text          `yaml:"when" json:"when"`
	Models       []Target      `yaml:"models" json:"models"`
	Overrides    Overrides     `yaml:"overrides,omitempty" json:"overrides,omitzero"`
	Optimization *Optimization `yaml:"optimization,omitempty" json:"optimization,omitempty"`
}

type Default struct {
	Models       []Target      `yaml:"models" json:"models"`
	Overrides    Overrides     `yaml:"overrides,omitempty" json:"overrides,omitzero"`
	Optimization *Optimization `yaml:"optimization,omitempty" json:"optimization,omitempty"`
}

type Target struct {
	Model  string       `yaml:"model" json:"model"`
	Weight *wholeNumber `yaml:"weight,omitempty" json:"weight,omitempty"`
}

type Overrides struct {
	ReasoningEffort string       `yaml:"reasoning_effort,omitempty" json:"reasoning_effort,omitempty"`
	MaxOutputTokens *wholeNumber `yaml:"max_output_tokens,omitempty" json:"max_output_tokens,omitempty"`
	Temperature     *float64     `yaml:"temperature,omitempty" json:"temperature,omitempty"`
}

type Optimization struct {
	Priority            *string      `yaml:"priority,omitempty" json:"priority,omitempty"`
	MaxEstimatedCostUSD *float64     `yaml:"max_estimated_cost_usd,omitempty" json:"max_estimated_cost_usd,omitempty"`
	MinQuality          *wholeNumber `yaml:"min_quality,omitempty" json:"min_quality,omitempty"`
}

type Stickiness struct {
	MetadataKey string       `yaml:"metadata_key" json:"metadata_key"`
	TTLSeconds  *wholeNumber `yaml:"ttl_seconds,omitempty" json:"ttl_seconds,omitempty"`
}

// text is written in quotes when the encoder would use a block that reads back differently.
type text string

func (t text) MarshalYAML() (any, error) {
	first, _ := utf8.DecodeRuneInString(string(t))
	if strings.Contains(string(t), "\n") && unicode.IsSpace(first) {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Style: yaml.DoubleQuotedStyle, Value: string(t)}, nil
	}
	return string(t), nil
}

// wholeNumber refuses fractions, which the YAML decoder would cut off.
type wholeNumber int

func (n *wholeNumber) UnmarshalYAML(node *yaml.Node) error {
	if node.ShortTag() != "!!int" {
		return &yaml.TypeError{Errors: []string{fmt.Sprintf("line %d: %s is not a whole number", node.Line, show(node.Value))}}
	}
	return node.Decode((*int)(n))
}

// normalize makes empty and missing settings equal, so that they don't show up as a change.
func (d *Definition) normalize() {
	if len(d.Signals) == 0 {
		d.Signals = nil
	}
	for name, signal := range d.Signals {
		if len(signal.Options) == 0 {
			signal.Options = nil
		}
		if len(signal.Levels) == 0 {
			signal.Levels = nil
		}
		d.Signals[name] = signal
	}

	if d.Rules == nil {
		d.Rules = []Rule{}
	}
	for index := range d.Rules {
		d.Rules[index].Models = nonNil(d.Rules[index].Models)
	}
	d.Default.Models = nonNil(d.Default.Models)
}

func nonNil(targets []Target) []Target {
	if targets == nil {
		return []Target{}
	}
	return targets
}

func (d *Definition) hasOptimization() bool {
	return d.Default.Optimization != nil || slices.ContainsFunc(d.Rules, func(rule Rule) bool {
		return rule.Optimization != nil
	})
}

func (d *Definition) routeProblems() []string {
	var problems []string
	checkCost := func(path string, cost *float64) {
		if cost != nil && (*cost < 0 || math.IsNaN(*cost) || math.IsInf(*cost, 0)) {
			problems = append(problems, path+" must be a finite number of at least 0.")
		}
	}

	check := func(path string, overrides Overrides, policy *Optimization) {
		if t := overrides.Temperature; t != nil && (math.IsNaN(*t) || math.IsInf(*t, 0)) {
			problems = append(problems, path+".overrides.temperature must be a finite number.")
		}

		if policy == nil {
			return
		}
		path += ".optimization"
		if policy.Priority != nil {
			switch *policy.Priority {
			case "weighted", "lowest_cost", "highest_quality":
			default:
				problems = append(problems, path+".priority must be weighted, lowest_cost or highest_quality.")
			}
		}
		checkCost(path+".max_estimated_cost_usd", policy.MaxEstimatedCostUSD)
		if quality := policy.MinQuality; quality != nil && (*quality < 0 || *quality > 100) {
			problems = append(problems, path+".min_quality must be between 0 and 100.")
		}
	}

	checkCost("max_estimated_request_cost_usd", d.MaxEstimatedRequestCostUSD)
	for index, rule := range d.Rules {
		check(fmt.Sprintf("rules.%d", index), rule.Overrides, rule.Optimization)
	}
	check("default", d.Default.Overrides, d.Default.Optimization)
	return problems
}

func (d *Document) equal(other *Document) bool {
	return reflect.DeepEqual(d, other)
}

func (d *Document) encode() ([]byte, error) {
	buffer := &bytes.Buffer{}
	encoder := yaml.NewEncoder(buffer)
	encoder.SetIndent(2)
	if err := encoder.Encode(d); err != nil {
		return nil, err
	}
	if err := encoder.Close(); err != nil {
		return nil, err
	}

	// A file that reads back differently would show up as an edit in the dashboard.
	written, problems := parseDocument(d.Slug, buffer.Bytes())
	if len(problems) > 0 {
		return nil, errors.New(strings.Join(problems, " "))
	}
	if !written.equal(d) {
		return nil, errors.New("a text in it can't be written to a file without a change")
	}
	return buffer.Bytes(), nil
}

// parseDocument is strict because the API ignores unknown fields: a misspelled setting would
// otherwise be dropped without an error.
func parseDocument(slug string, data []byte) (*Document, []string) {
	root := yaml.Node{}
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, []string{describeYAMLError(err.Error())}
	}
	if err := checkYAML(&root, ""); err != nil {
		return nil, []string{err.Error()}
	}

	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)

	document := &Document{}
	if err := decoder.Decode(document); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, []string{"the file is empty. Delete it, then run export to write it again."}
		}

		typeError := &yaml.TypeError{}
		if !errors.As(err, &typeError) {
			return nil, []string{describeYAMLError(err.Error())}
		}
		problems := []string{}
		for _, message := range typeError.Errors {
			problems = append(problems, describeYAMLError(message))
		}
		return nil, problems
	}
	if err := decoder.Decode(&yaml.Node{}); !errors.Is(err, io.EOF) {
		return nil, []string{"the file has more than one YAML document. Use one file per virtual model."}
	}

	problems := document.problems(slug)
	if len(problems) > 0 {
		return nil, problems
	}
	document.Definition.normalize()
	return document, nil
}

// textLength counts like the server.
func textLength(value text) int {
	return len(utf16.Encode([]rune(string(value))))
}

func (d *Document) problems(slug string) []string {
	problems := []string{}
	if d.Slug != slug {
		problems = append(problems, fmt.Sprintf("slug is %s, but the file is named %s. Make them match.", show(d.Slug), slug+fileExtension))
	}
	if d.Name == "" {
		problems = append(problems, "name is missing. Add the name shown in the dashboard.")
	}
	if length := textLength(d.Name); length > maxNameLength {
		problems = append(problems, fmt.Sprintf("name has %d characters. Use %d or less.", length, maxNameLength))
	}
	if length := textLength(d.Description); length > maxDescriptionLength {
		problems = append(problems, fmt.Sprintf("description has %d characters. Use %d or less.", length, maxDescriptionLength))
	}
	if d.Definition == nil {
		return append(problems, "definition is missing. Add the rules and the default models.")
	}
	problems = append(problems, d.Definition.routeProblems()...)

	seen := map[string]bool{}
	for index, rule := range d.Definition.Rules {
		switch {
		case rule.ID == "":
			problems = append(problems, fmt.Sprintf("rule number %d has no id. Add one, such as long-context.", index+1))
		case seen[rule.ID]:
			problems = append(problems, fmt.Sprintf("rule %s: the id is used more than once. Give every rule its own id.", show(rule.ID)))
		}
		seen[rule.ID] = true
	}

	for _, name := range slices.Sorted(maps.Keys(d.Definition.Signals)) {
		signal := d.Definition.Signals[name]
		if len(signal.Options) > 0 && signal.Type != "choice" {
			problems = append(problems, fmt.Sprintf("signal %s: options only work with type choice. Change the type or remove them.", show(name)))
		}
		if len(signal.Levels) > 0 && signal.Type != "score" {
			problems = append(problems, fmt.Sprintf("signal %s: levels only work with type score. Change the type or remove them.", show(name)))
		}
	}
	return problems
}

var yamlTypePattern = regexp.MustCompile(` (?:in type|into) \S*(?:virtualmodels\.|\[)\S*`)

// describeYAMLError leaves out the names of our own types.
func describeYAMLError(message string) string {
	message = yamlTypePattern.ReplaceAllString(strings.TrimPrefix(message, "yaml: "), "")
	if strings.Contains(message, "field ") && strings.HasSuffix(message, " not found") {
		return singleLine(message) + ". Fix the YAML or update the CLI."
	}
	return singleLine(message) + ". Fix the YAML and run this again."
}

func isOptionalSetting(parent, field string) bool {
	switch parent {
	case "definition":
		return field == "max_estimated_request_cost_usd" || field == "decision" || field == "signals" || field == "stickiness"
	case "decision":
		return field == "connection_id" || field == "timeout_ms" || field == "on_error" || field == "context"
	case "signal":
		return field == "options" || field == "levels"
	case "rules", "default":
		return field == "overrides" || field == "optimization"
	case "models":
		return field == "weight"
	case "stickiness":
		return field == "ttl_seconds"
	case "context", "overrides", "optimization":
		return true
	}
	return false
}

// Typed YAML decoding expands aliases and can turn blank settings into omissions.
func checkYAML(node *yaml.Node, parent string) error {
	if node.Kind == yaml.AliasNode {
		return fmt.Errorf("line %d: YAML aliases don't work here. Write the value out.", node.Line)
	}
	for index, child := range node.Content {
		if node.Kind == yaml.SequenceNode && child.Kind == yaml.ScalarNode && child.ShortTag() == "!!null" {
			return fmt.Errorf("line %d: empty list item. Give it a value or remove it.", child.Line)
		}

		field := parent
		if node.Kind == yaml.MappingNode && index%2 == 1 && node.Content[index-1].ShortTag() != "!!merge" {
			field = node.Content[index-1].Value
			if child.Kind == yaml.ScalarNode && isOptionalSetting(parent, field) {
				if child.ShortTag() == "!!null" {
					return fmt.Errorf("line %d: %s cannot be null. Set a value or omit the field to remove it.", child.Line, field)
				}
				// These plain strings would be omitted before the server could validate them.
				switch field {
				case "connection_id", "on_error", "reasoning_effort":
					if strings.TrimSpace(child.Value) == "" {
						return fmt.Errorf("line %d: %s cannot be blank. Set a value or omit the field to remove it.", child.Line, field)
					}
				}
			}
			if parent == "signals" {
				// Signal names are user-defined and can match settings such as "options".
				field = "signal"
			}
		}
		if err := checkYAML(child, field); err != nil {
			return err
		}
	}
	return nil
}

// Unknown live settings would be lost on the next export and apply.
func decodeDefinition(raw json.RawMessage) (*Definition, error) {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}

	dropNullFields(value)
	compact, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}

	strict := json.NewDecoder(bytes.NewReader(compact))
	strict.DisallowUnknownFields()
	definition := &Definition{}
	if err := strict.Decode(definition); err != nil {
		return nil, err
	}
	if problems := definition.routeProblems(); len(problems) > 0 {
		return nil, errors.New(strings.Join(problems, " "))
	}
	definition.normalize()
	return definition, nil
}

func dropNullFields(value any) {
	switch typed := value.(type) {
	case map[string]any:
		for key, item := range typed {
			if item == nil {
				delete(typed, key)
			} else {
				dropNullFields(item)
			}
		}
	case []any:
		for _, item := range typed {
			dropNullFields(item)
		}
	}
}
