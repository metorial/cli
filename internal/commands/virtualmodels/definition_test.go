package virtualmodels

import (
	"encoding/json"
	"math/rand/v2"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const fullDefinition = `{
  "max_estimated_request_cost_usd": 0.025,
  "decision": {"model": "clef-flash", "connection_id": null, "timeout_ms": 400, "on_error": null,
    "context": {"prior_turns": null, "max_chars": null, "include_system": false, "include_tool_names": null}},
  "signals": {
    "topic": {"type": "choice", "instructions": "Which topic?", "options": {"b": "Second", "a": "First"}},
    "hard": {"type": "score", "instructions": "How hard?", "levels": ["easy", "hard"]},
    "code": {"type": "boolean", "instructions": "Is it about code?"}
  },
  "rules": [
    {"id": "zebra", "description": "First on purpose", "when": "signals.code.value", "models": [{"model": "a/one", "weight": 2}, {"model": "a/two", "weight": null}],
      "overrides": {"reasoning_effort": null, "max_output_tokens": null, "temperature": 0},
      "optimization": {"priority": "highest_quality", "max_estimated_cost_usd": 0.012, "min_quality": 100}},
    {"id": "apple", "description": null, "when": "true", "models": [{"model": "a/three", "weight": null}],
      "optimization": null,
      "overrides": {"reasoning_effort": null, "max_output_tokens": null, "temperature": null}}
  ],
  "default": {"models": [{"model": "a/one", "weight": null}], "overrides": null,
    "optimization": {"priority": null, "max_estimated_cost_usd": 0, "min_quality": 0}},
  "stickiness": {"metadata_key": "session", "ttl_seconds": null}
}`

const fullFile = `slug: smart
name: Smart
definition:
  max_estimated_request_cost_usd: 0.025
  decision:
    model: clef-flash
    timeout_ms: 400
    context:
      include_system: false
  signals:
    code:
      type: boolean
      instructions: Is it about code?
    hard:
      type: score
      instructions: How hard?
      levels:
        - easy
        - hard
    topic:
      type: choice
      instructions: Which topic?
      options:
        a: First
        b: Second
  rules:
    - id: zebra
      description: First on purpose
      when: signals.code.value
      models:
        - model: a/one
          weight: 2
        - model: a/two
      overrides:
        temperature: 0
      optimization:
        priority: highest_quality
        max_estimated_cost_usd: 0.012
        min_quality: 100
    - id: apple
      when: "true"
      models:
        - model: a/three
  default:
    models:
      - model: a/one
    optimization:
      max_estimated_cost_usd: 0
      min_quality: 0
  stickiness:
    metadata_key: session
`

func TestDocumentRoundTripKeepsOrderAndLeavesOutNulls(t *testing.T) {
	definition, err := decodeDefinition(json.RawMessage(fullDefinition))
	if err != nil {
		t.Fatal(err)
	}
	document := &Document{Slug: "smart", Name: "Smart", Definition: definition}

	data, err := document.encode()
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != fullFile {
		t.Fatalf("unexpected file:\n%s", data)
	}

	parsed, problems := parseDocument("smart", data)
	if len(problems) > 0 || !parsed.equal(document) {
		t.Fatalf("the file does not read back as the same document: %v", problems)
	}
}

func TestDecodeDefinitionRefusesUnknownSettings(t *testing.T) {
	_, err := decodeDefinition(json.RawMessage(`{"rules": [], "default": {"models": []}, "retries": 3}`))
	if err == nil || !strings.Contains(err.Error(), "retries") {
		t.Fatalf("expected the unknown setting to be named, got %v", err)
	}
	if _, err := decodeDefinition(json.RawMessage(`{"rules": [], "default": {"models": []}, "retries": null}`)); err != nil {
		t.Fatalf("an unset setting must not fail: %v", err)
	}
}

func TestDropNullFieldsPreservesListPositionsAndNumbers(t *testing.T) {
	value := []any{nil, map[string]any{"unset": nil, "value": json.Number("9007199254740993")}}
	dropNullFields(value)
	got, err := json.Marshal(value)
	if err != nil || string(got) != `[null,{"value":9007199254740993}]` {
		t.Fatalf("unexpected result: %s (%v)", got, err)
	}
}

func TestEmptySettingsAreOmittedAndExplicitValuesSurvive(t *testing.T) {
	data := `slug: smart
name: Smart
definition:
  decision: {model: clef, context: {}}
  signals:
    size: {type: score, instructions: size, levels: ["null", "~"]}
  rules:
    - id: first
      when: 'true'
      models: [{model: a/one}]
      overrides: {}
  default:
    models: [{model: a/two}]
    overrides: {temperature: 0}
`
	document, problems := parseDocument("smart", []byte(data))
	if len(problems) > 0 {
		t.Fatal(problems)
	}

	got, err := json.Marshal(document.Definition)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"levels":["null","~"]`, `"overrides":{"temperature":0}`} {
		if !strings.Contains(string(got), field) {
			t.Fatalf("missing %s in %s", field, got)
		}
	}
	if strings.Contains(string(got), `"context"`) || strings.Contains(string(got), `"overrides":{}`) {
		t.Fatalf("unexpected empty setting in %s", got)
	}
	if _, err := document.encode(); err != nil {
		t.Fatal(err)
	}
}

func TestRequestCostLimitRejectsInvalidSettings(t *testing.T) {
	for _, value := range []string{"-0.01", ".nan", ".inf", "-.inf", `"0.025"`, "false"} {
		data := strings.Replace(fullFile, "0.025", value, 1)
		if _, problems := parseDocument("smart", []byte(data)); len(problems) == 0 {
			t.Errorf("accepted invalid request cost limit %s in YAML", value)
		}
	}

	for _, value := range []string{"-0.01", "1e999", `"0.025"`, "false"} {
		data := strings.Replace(fullDefinition, "0.025", value, 1)
		if _, err := decodeDefinition(json.RawMessage(data)); err == nil {
			t.Errorf("accepted invalid request cost limit %s in the live definition", value)
		}
	}
}

func TestBlankOptionalSettingsAreRejected(t *testing.T) {
	for field, prefix := range map[string]string{
		"max_estimated_request_cost_usd": "  ",
		"decision":                       "  ",
		"connection_id":                  "  decision:\n    ",
		"timeout_ms":                     "  decision:\n    ",
		"on_error":                       "  decision:\n    ",
		"context":                        "  decision:\n    ",
		"prior_turns":                    "  decision:\n    context:\n      ",
		"max_chars":                      "  decision:\n    context:\n      ",
		"include_system":                 "  decision:\n    context:\n      ",
		"include_tool_names":             "  decision:\n    context:\n      ",
		"signals":                        "  ",
		"options":                        "  signals:\n    topic:\n      ",
		"levels":                         "  signals:\n    size:\n      ",
		"weight":                         "  default:\n    models:\n      - model: a/one\n        ",
		"overrides":                      "  default:\n    ",
		"reasoning_effort":               "  rules:\n    - id: first\n      overrides:\n        ",
		"max_output_tokens":              "  default:\n    overrides:\n      ",
		"temperature":                    "  default:\n    overrides:\n      ",
		"stickiness":                     "  ",
		"ttl_seconds":                    "  stickiness:\n    ",
		"optimization":                   "  default:\n    ",
		"max_estimated_cost_usd":         "  default:\n    optimization:\n      ",
		"min_quality":                    "  rules:\n    - id: first\n      optimization:\n        ",
		"priority":                       "  default:\n    optimization:\n      ",
	} {
		for _, value := range []string{"", "null", "~"} {
			data := "slug: smart\nname: Smart\ndefinition:\n" + prefix + field + ": " + value + "\n"
			_, problems := parseDocument("smart", []byte(data))
			if !strings.Contains(strings.Join(problems, " "), field+" cannot be null") {
				t.Errorf("expected %s: %q to be rejected, got %v", field, value, problems)
			}
		}
		for _, value := range []string{`""`, "''", `"  "`} {
			data := "slug: smart\nname: Smart\ndefinition:\n" + prefix + field + ": " + value + "\n"
			if _, problems := parseDocument("smart", []byte(data)); len(problems) == 0 {
				t.Errorf("accepted blank %s: %s", field, value)
			}
		}
	}

	data := "slug: smart\nname: Smart\ndefinition:\n  <<: {max_estimated_request_cost_usd: null}\n"
	_, problems := parseDocument("smart", []byte(data))
	if !strings.Contains(strings.Join(problems, " "), "max_estimated_request_cost_usd cannot be null") {
		t.Errorf("expected merged null field to be rejected, got %v", problems)
	}
}

func TestBlankDescriptionsAndOptionTextsAreAllowed(t *testing.T) {
	data := `slug: smart
name: Smart
description: ""
definition:
  signals:
    options: {type: choice, instructions: Pick, options: {on_error: "", priority: ""}}
  rules:
    - id: first
      description: ""
      when: 'true'
      models: [{model: a/one}]
  default: {models: [{model: a/two}]}
`
	document, problems := parseDocument("smart", []byte(data))
	if len(problems) != 0 {
		t.Fatal(problems)
	}
	if _, err := document.encode(); err != nil {
		t.Fatal(err)
	}
}

func TestOptimizationRejectsInvalidSettings(t *testing.T) {
	for old, changes := range map[string]map[string]string{
		"max_estimated_request_cost_usd: 0.025": {
			"max_estimated_request_cost_usd: -0.01": "max_estimated_request_cost_usd must be a finite number",
			"max_estimated_request_cost_usd: .nan":  "max_estimated_request_cost_usd must be a finite number",
			"max_estimated_request_cost_usd: .inf":  "max_estimated_request_cost_usd must be a finite number",
		},
		"temperature: 0": {
			"temperature: .nan":  "rules.0.overrides.temperature",
			"temperature: -.inf": "rules.0.overrides.temperature",
		},
		"priority: highest_quality": {
			"priority: cheap": "rules.0.optimization.priority",
			"priority: ''":    "rules.0.optimization.priority",
			"priorities: []":  "field priorities not found",
		},
		"max_estimated_cost_usd: 0.012": {
			"max_estimated_cost_usd: -0.01": "rules.0.optimization.max_estimated_cost_usd",
			"max_estimated_cost_usd: .nan":  "rules.0.optimization.max_estimated_cost_usd",
			"max_estimated_cost_usd: .inf":  "rules.0.optimization.max_estimated_cost_usd",
		},
		"min_quality: 0": {
			"min_quality: -1":  "default.optimization.min_quality",
			"min_quality: 101": "default.optimization.min_quality",
			"min_quality: 1.5": "1.5 is not a whole number",
		},
	} {
		for replacement, expected := range changes {
			t.Run(replacement, func(t *testing.T) {
				_, problems := parseDocument("smart", []byte(strings.Replace(fullFile, old, replacement, 1)))
				if !strings.Contains(strings.Join(problems, " "), expected) {
					t.Fatalf("expected %q in %v", expected, problems)
				}
			})
		}
	}

	if _, err := decodeDefinition(json.RawMessage(`{"max_estimated_request_cost_usd": -1}`)); err == nil {
		t.Fatal("accepted a negative request cost limit in a live definition")
	}

	for _, field := range []string{`"priority": "cheap"`, `"min_quality": 101`, `"max_estimated_cost_usd": -1`, `"unknown": 1`} {
		if _, err := decodeDefinition(json.RawMessage(`{"default":{"optimization":{` + field + `}}}`)); err == nil {
			t.Fatalf("accepted invalid optimization in live definition: %s", field)
		}
	}
}

func TestEmptyOptimizationIsVisibleAndRoundTrips(t *testing.T) {
	document, problems := parseDocument("smart", []byte(fullFile))
	if len(problems) > 0 {
		t.Fatal(problems)
	}

	changed, problems := parseDocument("smart", []byte(strings.Replace(fullFile, "    - id: apple", "    - id: apple\n      optimization: {}", 1)))
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	changes := changesBetween(t, document, changed)
	if len(changes) != 1 || changes[0] != "definition.rules.apple.optimization: (none) -> {}" {
		t.Fatalf("unexpected changes: %v", changes)
	}
	if _, err := changed.encode(); err != nil {
		t.Fatal(err)
	}
}

func TestParseDocumentNamesTheLineAndTheFix(t *testing.T) {
	file := func(rule string) string {
		return "slug: smart\nname: Smart\ndefinition:\n  rules:\n    - id: first\n      when: 'true'\n      models: [{ model: a/one }]\n" + rule + "  default:\n    models: [{ model: a/one }]\n"
	}

	for name, test := range map[string]struct {
		data     string
		expected string
	}{
		"unknown rule field":    {file("    - id: second\n      when: 'true'\n      overides: {}\n      models: []\n"), "line 10: field overides not found. Fix the YAML or update the CLI"},
		"blank rule":            {file("    -\n"), "line 8: empty list item"},
		"blank model":           {strings.Replace(file(""), "    models: [{ model: a/one }]\n  default", "    models:\n        -\n        - model: a/one\n  default", 1), "line 8: empty list item"},
		"null score level":      {file("") + "  signals:\n    size: { type: score, instructions: size, levels: [easy, null, hard] }\n", "line 11: empty list item"},
		"tilde score level":     {file("") + "  signals:\n    size: { type: score, instructions: size, levels: [easy, ~, hard] }\n", "line 11: empty list item"},
		"unknown top field":     {file("") + "limits: {}\n", "line 10: field limits not found."},
		"wrong type":            {file("    - id: second\n      when: 'true'\n      models: a/one\n"), "line 10: cannot unmarshal"},
		"duplicate id":          {file("    - id: first\n      when: 'true'\n      models: []\n"), "rule first: the id is used more than once"},
		"missing id":            {file("    - when: 'true'\n      models: []\n"), "rule number 2 has no id"},
		"duplicate key":         {file("") + "name: Other\n", "already defined"},
		"second document":       {file("") + "---\nslug: other\n", "more than one YAML document"},
		"other slug":            {strings.Replace(file(""), "slug: smart", "slug: ../smart", 1), "slug is ../smart, but the file is named smart.yaml"},
		"no definition":         {"slug: smart\nname: Smart\n", "definition is missing"},
		"no name":               {strings.Replace(file(""), "name: Smart\n", "", 1), "name is missing"},
		"empty":                 {"", "the file is empty. Delete it, then run export"},
		"fraction":              {file("    - id: second\n      when: 'true'\n      models: [{ model: a/one, weight: 1.5 }]\n"), "line 10: 1.5 is not a whole number"},
		"quoted number":         {file("    - id: second\n      when: 'true'\n      models: [{ model: a/one, weight: '2' }]\n"), "line 10: 2 is not a whole number"},
		"alias":                 {file("") + "description: &text Hello\n", ""},
		"alias in use":          {strings.Replace(file(""), "name: Smart", "name: &text Smart\ndescription: *text", 1), "line 3: YAML aliases don't work here"},
		"long name":             {strings.Replace(file(""), "name: Smart", "name: "+strings.Repeat("é", 201), 1), "name has 201 characters. Use 200 or less."},
		"long description":      {file("") + "description: " + strings.Repeat("😀", 1001) + "\n", "description has 2002 characters. Use 2000 or less."},
		"broken YAML":           {"slug: [", "Fix the YAML"},
		"options on a boolean":  {file("") + "  signals:\n    code: { type: boolean, instructions: x, options: { a: b } }\n", "signal code: options only work with type choice"},
		"wrong type for a rule": {file("    - just text\n"), "line 8: cannot unmarshal"},
	} {
		t.Run(name, func(t *testing.T) {
			_, problems := parseDocument("smart", []byte(test.data))
			joined := strings.Join(problems, "\n")
			if !strings.Contains(joined, test.expected) || test.expected == "" && joined != "" {
				t.Fatalf("expected %q in:\n%s", test.expected, joined)
			}
			if strings.Contains(joined, "virtualmodels.") {
				t.Fatalf("an internal type name is shown:\n%s", joined)
			}
		})
	}
}

func changesBetween(t *testing.T, live, file *Document) []string {
	t.Helper()
	changes, err := describeChanges(live, file)
	if err != nil {
		t.Fatal(err)
	}
	return changes
}

func TestEncodeReadsBackEveryText(t *testing.T) {
	texts := []string{"\n  indented", "\n\nblank first", "\ttab\nsecond", "a\u2028b\nc", "a\u2029b", "a\u0085b\nc", "\ufeffmark", "a\r\nb", " lead\n", "trail \n\n", "- a\n- b", "# note\nb", "true", "~", "1.5", "2026-01-01", "a: b", "'\"", "...\n---\n"}
	pieces := []string{"a", " ", "\n", "\t", "\r", "\u2028", "\u2029", "\u0085", "\ufeff", ":", "#", "-", "'", "\"", "|", ">", "é", "😀", "\\", "\x01"}
	random := rand.New(rand.NewPCG(1, 2))
	for range 3000 {
		value := ""
		for range 1 + random.IntN(8) {
			value += pieces[random.IntN(len(pieces))]
		}
		texts = append(texts, value)
	}

	for _, value := range texts {
		value := text(value)
		document := &Document{Slug: "smart", Name: "Smart", Description: value, Definition: &Definition{
			Signals: map[string]Signal{"topic": {Type: "choice", Instructions: value, Options: map[string]text{"a": value}}},
			Rules:   []Rule{{ID: "first", When: value, Models: []Target{{Model: "a/one"}}}},
			Default: Default{Models: []Target{{Model: "a/one"}}},
		}}
		document.Definition.normalize()
		if _, err := document.encode(); err != nil {
			t.Fatalf("%q: %v", value, err)
		}
	}
}

func TestEncodeRefusesWhatReadsBackDifferently(t *testing.T) {
	document := &Document{Slug: "smart", Name: "Smart", Definition: &Definition{
		Default: Default{Models: []Target{{Model: "a/one"}}},
	}}
	if _, err := document.encode(); err == nil || !strings.Contains(err.Error(), "without a change") {
		t.Fatalf("expected the difference to be refused, got %v", err)
	}

	document.Definition.normalize()
	if _, err := document.encode(); err != nil {
		t.Fatal(err)
	}
}

func TestEditsOutsideGitComeBeforeMissingComparisons(t *testing.T) {
	edited, missing := newChange("edited"), newChange("missing")
	edited.Conflicts, missing.Comparisons = []string{"edited"}, []string{"missing"}

	for _, models := range [][]*change{{edited, missing}, {missing, edited}} {
		if code := (&plan{Models: models}).exitCode(); code != exitEditedOutsideGit {
			t.Fatalf("exit code %d for %s first", code, models[0].Slug)
		}
	}
	if code := (&plan{Models: []*change{missing}}).exitCode(); code != exitComparisonMissing {
		t.Fatalf("exit code %d for a missing comparison", code)
	}
}

func TestOutputCannotContainCommands(t *testing.T) {
	for _, output := range []string{show("##[error]x"), show("a\n##[error]x"), singleLine("a ##[error]x\n::error::y")} {
		if strings.Contains(output, "##") || strings.Contains(output, "\n") {
			t.Fatalf("unsafe output: %s", output)
		}
	}
}

func TestRuleNamedNoneIsDistinctFromEmptyOrder(t *testing.T) {
	live := &Document{Definition: &Definition{}}
	file := &Document{Definition: &Definition{Rules: []Rule{{ID: "none"}}}}
	diff := strings.Join(changesBetween(t, live, file), "\n")
	if !strings.Contains(diff, "definition.rules, order: (none) -> none") {
		t.Fatalf("missing rule order: %s", diff)
	}
}

func TestFlattenFindsRuleIDAfterOtherFields(t *testing.T) {
	var root yaml.Node
	if err := yaml.Unmarshal([]byte("- description: First\n  id: short\n"), &root); err != nil {
		t.Fatal(err)
	}
	settings := flatten(root.Content[0], "definition.rules")
	if len(settings) != 2 || settings[0].path != "definition.rules.short.description" {
		t.Fatalf("unexpected settings: %v", settings)
	}
}

func TestDescribeChanges(t *testing.T) {
	live, _ := parseDocument("smart", []byte(fullFile))
	long := strings.Repeat("x", 300)
	changed := strings.NewReplacer(
		"name: Smart\n", "name: Smarter\n",
		"timeout_ms: 400", "timeout_ms: 800",
		"a: First", `a: "First\n::error::x"`,
		"    - id: zebra", "    - id: long\n      when: "+long+"\n      models: [{ model: a/new }]\n    - id: zebra",
		"weight: 2", "weight: 3",
		"  stickiness:\n    metadata_key: session\n", "",
	).Replace(fullFile)
	file, problems := parseDocument("smart", []byte(changed))
	if len(problems) > 0 {
		t.Fatal(problems)
	}

	changes := strings.Join(changesBetween(t, live, file), "\n")
	for _, expected := range []string{
		"name: Smart -> Smarter",
		"definition.decision.timeout_ms: 400 -> 800",
		`definition.signals.topic.options.a: First -> "First\n::error::x"`,
		"definition.rules.long.when: (none) -> " + strings.Repeat("x", 100) + "...",
		"definition.rules.long.models.0.model: (none) -> a/new",
		"definition.rules, order: zebra, apple -> long, zebra, apple",
		"definition.rules.zebra.models.0.weight: 2 -> 3",
		"definition.stickiness.metadata_key: session -> (none)",
	} {
		if !strings.Contains(changes, expected) {
			t.Fatalf("expected %q in:\n%s", expected, changes)
		}
	}
	if strings.Contains(changes, "\n::error") {
		t.Fatalf("unexpected changes:\n%s", changes)
	}

	swapped := *live.Definition
	swapped.Rules = []Rule{live.Definition.Rules[1], live.Definition.Rules[0]}
	order := changesBetween(t, live, &Document{Slug: "smart", Name: "Smart", Definition: &swapped})
	if len(order) != 1 || order[0] != "definition.rules, order: zebra, apple -> apple, zebra" {
		t.Fatalf("unexpected order change: %v", order)
	}

	before, after := excerpts(long+"a", long+"b")
	if before == after || !strings.HasPrefix(before, "...") {
		t.Fatalf("the difference is not visible: %s / %s", before, after)
	}
}
