package iac

import (
	"encoding/json"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "write the golden files")

func testSpec(t *testing.T) *Spec {
	t.Helper()
	data, err := os.ReadFile("testdata/spec.json")
	if err != nil {
		t.Fatal(err)
	}
	spec, err := ParseSpec(data)
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func translate(t *testing.T, name, config string) (*Result, error) {
	t.Helper()
	document, err := Parse(name, []byte(config))
	if err != nil {
		return nil, err
	}
	return Translate(document, testSpec(t), Options{ConfigDir: "/work", OutputDir: "/work/.metorial", StatePath: "../metorial.tfstate"})
}

func TestGolden(t *testing.T) {
	files, err := filepath.Glob("testdata/golden/*")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if strings.HasSuffix(file, ".tf.json") {
			continue
		}
		t.Run(filepath.Base(file), func(t *testing.T) {
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			result, err := translate(t, file, string(data))
			if err != nil {
				t.Fatal(err)
			}

			golden := strings.TrimSuffix(file, filepath.Ext(file)) + ".tf.json"
			if *update {
				if err := os.WriteFile(golden, result.JSON, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			expected, err := os.ReadFile(golden)
			if err != nil {
				t.Fatal(err)
			}
			if string(expected) != string(result.JSON) {
				t.Fatalf("%s is different. Got:\n%s", golden, result.JSON)
			}
		})
	}
}

func TestProblems(t *testing.T) {
	resources := func(text string) string { return "version: 1\nresources:\n" + text }
	portal := "  portal:\n    main: { name: Acme }\n"

	for name, test := range map[string]struct {
		file   string
		config string
		want   []string
	}{
		"empty":               {config: "", want: []string{"metorial.yaml: the file is empty."}},
		"not an object":       {config: "- a", want: []string{"metorial.yaml:1:1: must be an object with keys and values."}},
		"no version":          {config: "resources: {}", want: []string{`metorial.yaml:1:1: version is missing. Add "version: 1" at the top.`}},
		"other version":       {config: "version: 2", want: []string{"metorial.yaml:1:10: version: must be 1. If the config needs a newer version, update the CLI."}},
		"unknown key":         {config: "version: 1\nresource: {}", want: []string{"metorial.yaml:2:1: unknown key resource. Did you mean resources?"}},
		"YAML syntax":         {config: "version: 1\na: b: c", want: []string{"metorial.yaml:2: mapping values are not allowed in this context."}},
		"reference in braces": {config: "version: 1\na: [${portal.main.id}]", want: []string{"metorial.yaml:2: did not find expected ',' or ']'. Inside of [ ] and { }, a reference needs quotes: '${portal.main.id}'."}},
		"two documents":       {config: "version: 1\n---\nversion: 1", want: []string{"metorial.yaml:2:1: a second YAML document starts here. Use one document per file."}},
		"alias":               {config: "version: 1\ndata: &a {}\nresources: *a", want: []string{"metorial.yaml:3:12: YAML aliases don't work here. Write the value out."}},
		"unknown type":        {config: resources("  portl:\n    main: {}\n"), want: []string{"metorial.yaml:3:3: there is no resource called portl. Did you mean portal?"}},
		"Terraform's type":    {config: resources("  metorial_portal:\n    main: {}\n"), want: []string{"metorial.yaml:3:3: there is no resource called metorial_portal. Did you mean portal?"}},
		"unknown data source": {config: "version: 1\ndata:\n  portal: {}", want: []string{"metorial.yaml:3:3: there is no data source called portal."}},
		"bad name":            {config: resources("  portal:\n    a/b: { name: a }\n"), want: []string{"metorial.yaml:4:5: portal.a/b: is not a valid name. Start with a letter or _, then use letters, digits, _ and -."}},
		"same name twice":     {config: resources("  portal:\n    a: { name: a }\n    a: { name: b }\n"), want: []string{"metorial.yaml:5:5: resources.portal.a: is there twice."}},
		"unknown attribute":   {config: resources("  portal:\n    main:\n      name: a\n      toolMode: code\n"), want: []string{"metorial.yaml:6:7: portal.main: unknown attribute toolMode. Did you mean tool_mode?"}},
		"nested unknown":      {config: resources("  portal:\n    main:\n      name: a\n      filters:\n        - { url: a, uri: b }\n"), want: []string{"metorial.yaml:7:21: portal.main.filters[0]: unknown attribute uri. Did you mean url?"}},
		"computed":            {config: resources("  portal:\n    main: { name: a, id: b }\n"), want: []string{"metorial.yaml:4:22: portal.main.id: is set by Metorial. Remove it."}},
		"missing":             {config: resources("  consumer_group:\n    a:\n"), want: []string{"metorial.yaml:4:5: consumer_group.a: name is missing.", "metorial.yaml:4:5: consumer_group.a: portal_id is missing."}},
		"required is null":    {config: resources("  portal:\n    a: { name: null }\n"), want: []string{"metorial.yaml:4:5: portal.a: name is missing."}},
		"number for text":     {config: resources("  portal:\n    a: { name: 12 }\n"), want: []string{`metorial.yaml:4:16: portal.a.name: must be text. Put it in quotes: "12".`}},
		"text for number":     {config: resources("  portal:\n    a: { name: a, session_seconds: '60' }\n"), want: []string{"metorial.yaml:4:36: portal.a.session_seconds: must be a whole number, not text."}},
		"fraction":            {config: resources("  portal:\n    a: { name: a, session_seconds: 1.5 }\n"), want: []string{"metorial.yaml:4:36: portal.a.session_seconds: must be a whole number."}},
		"text for list":       {config: resources("  connector:\n    a: { name: a, provider_ids: b }\n"), want: []string{"metorial.yaml:4:33: connector.a.provider_ids: must be a list, not text."}},
		"enum":                {config: resources("  portal:\n    a: { name: a, tool_mode: cod }\n"), want: []string{`metorial.yaml:4:30: portal.a.tool_mode: must be one of tools, hybrid, code, not "cod". Did you mean code?`}},
		"null in list":        {config: resources("  connector:\n    a: { name: a, provider_ids: [null] }\n"), want: []string{"metorial.yaml:4:34: connector.a.provider_ids[0]: must be text."}},
		"two of tagged":       {config: resources("  connector:\n    a:\n      name: a\n      flow:\n        middleware:\n          - { rate_limit: { limit: 1 }, redact_secrets: {} }\n"), want: []string{"metorial.yaml:8:13: connector.a.flow.middleware[0]: has rate_limit and redact_secrets. Only one of them can be set."}},
		"none of tagged":      {config: resources("  connector:\n    a:\n      name: a\n      flow:\n        middleware:\n          - { message: a }\n"), want: []string{"metorial.yaml:8:13: connector.a.flow.middleware[0]: needs one of rate_limit, redact_secrets, set_args."}},

		"no target":           {config: resources("  portal_access:\n    a: { portal_id: b }\n"), want: []string{"metorial.yaml:4:5: portal_access.a: needs one of connector_id, skill_group_id, skill_marketplace_id, skill_marketplace_id with skill_plugin_id."}},
		"two targets":         {config: resources("  portal_access:\n    a: { portal_id: b, connector_id: c, skill_group_id: d }\n"), want: []string{"metorial.yaml:4:5: portal_access.a: connector_id and skill_group_id can't be set together. Set one of connector_id, skill_group_id, skill_marketplace_id, skill_marketplace_id with skill_plugin_id."}},
		"half a target":       {config: resources("  portal_access:\n    a: { portal_id: b, skill_plugin_id: c }\n"), want: []string{"metorial.yaml:4:5: portal_access.a: skill_plugin_id doesn't work alone. Set one of connector_id, skill_group_id, skill_marketplace_id, skill_marketplace_id with skill_plugin_id."}},
		"nested choice":       {config: resources("  custom_provider:\n    a: { name: a, function: {} }\n"), want: []string{"metorial.yaml:4:5: custom_provider.a: needs one of function.source_dir, function.repository."}},
		"only with":           {config: resources("  portal_access:\n    a: { portal_id: b, connector_id: c, permission: read }\n"), want: []string{"metorial.yaml:4:5: portal_access.a.permission: only works with skill_group_id or skill_marketplace_id."}},
		"data without key":    {config: "version: 1\ndata:\n  skill:\n    a: {}", want: []string{"metorial.yaml:4:5: data.skill.a: needs id or slug to find it."}},
		"data with two keys":  {config: "version: 1\ndata:\n  skill:\n    a: { id: b, slug: c }", want: []string{"metorial.yaml:4:5: data.skill.a: has id and slug. Only one of them can be set."}},
		"data without parent": {config: "version: 1\ndata:\n  consumer_group:\n    a: { name: b }", want: []string{"metorial.yaml:4:5: data.consumer_group.a: portal_id is missing."}},

		"not a reference":          {config: resources("  portal:\n    a: { name: '${upper(\"a\")}' }\n"), want: []string{`metorial.yaml:4:16: portal.a.name: ${upper("a")} is not a reference. Use ${type.name.attribute}, ${data.type.name.attribute} or ${var.name}, and $${ for a plain ${.`}},
		"open reference":           {config: resources("  portal:\n    a: { name: 'a ${b' }\n"), want: []string{"metorial.yaml:4:16: portal.a.name: ${ has no closing }. Write $${ for a plain ${."}},
		"reference to nothing":     {config: resources(portal + "  consumer_group:\n    a: { name: a, portal_id: '${portal.mian.id}' }\n"), want: []string{"metorial.yaml:6:30: consumer_group.a.portal_id: ${portal.mian.id}: portal.mian is not in resources. Did you mean portal.main?"}},
		"reference to data":        {config: resources("  portal:\n    a: { name: '${data.skill.b.id}' }\n"), want: []string{"metorial.yaml:4:16: portal.a.name: ${data.skill.b.id}: skill.b is not in data."}},
		"reference to attribute":   {config: resources(portal + "  consumer_group:\n    a: { name: a, portal_id: '${portal.main.idd}' }\n"), want: []string{"metorial.yaml:6:30: consumer_group.a.portal_id: ${portal.main.idd}: portal.main has no attribute idd. Did you mean id?"}},
		"reference into text":      {config: resources(portal + "  consumer_group:\n    a: { name: a, portal_id: '${portal.main.id.x}' }\n"), want: []string{"metorial.yaml:6:30: consumer_group.a.portal_id: ${portal.main.id.x}: id is a string, so nothing can follow it."}},
		"reference to other type":  {config: resources("  consumer_group:\n    a: { name: a, portal_id: '${consumer_group.a.id}' }\n"), want: []string{"metorial.yaml:4:30: consumer_group.a.portal_id: needs the ID of a portal, but ${consumer_group.a.id} is the ID of a consumer_group."}},
		"reference of other kind":  {config: resources("  connector:\n    a: { name: '${portal.main.urls}' }\n" + portal), want: []string{"metorial.yaml:4:16: connector.a.name: must be text, but ${portal.main.urls} is a list."}},
		"reference to a secret":    {config: resources("  provider_auth_credentials:\n    a: { client_id: '${provider_auth_credentials.a.client_secret}' }\n"), want: []string{"metorial.yaml:4:21: provider_auth_credentials.a.client_id: ${provider_auth_credentials.a.client_secret}: client_secret is never returned by Metorial, so nothing can refer to it."}},
		"reference to no variable": {config: "version: 1\nvariables: { team: }\nresources:\n  portal:\n    a: { name: '${var.taem}' }\n", want: []string{"metorial.yaml:5:16: portal.a.name: ${var.taem}: there is no variable taem. Did you mean team?"}},
		"secret in plain sight":    {config: "version: 1\nvariables: { s: { secret: true } }\nresources:\n  portal:\n    a: { name: 'a ${var.s}' }\n", want: []string{"metorial.yaml:5:16: portal.a.name: ${var.s} is secret, and this attribute would show it. Secrets only work where Metorial never returns the value."}},
		"reference in key":         {config: resources(portal + "  connector:\n    a: { name: a, metadata: { '${portal.main.id}': 1 } }\n"), want: []string{"metorial.yaml:6:31: connector.a.metadata: the key ${portal.main.id} can't have a reference."}},
		"reference in path":        {config: "version: 1\nvariables: { d: }\nresources:\n  custom_provider:\n    a: { name: a, function: { source_dir: '${var.d}' } }\n", want: []string{"metorial.yaml:5:43: custom_provider.a.function.source_dir: must be a plain path without references."}},

		"secret with default":          {config: "version: 1\nvariables:\n  s: { secret: true, default: a }", want: []string{"metorial.yaml:3:22: variables.s.default: a secret can't have a default, because it would end up in a file. Set METORIAL_VAR_s instead."}},
		"reserved variable":            {config: "version: 1\nvariables:\n  count: {}", want: []string{"metorial.yaml:3:3: variables.count: Terraform reserves this name. Use another one."}},
		"unknown setting":              {config: "version: 1\nvariables:\n  s: { secrets: true }", want: []string{"metorial.yaml:3:8: variables.s.secrets: unknown setting. Did you mean secret?"}},
		"depends on nothing":           {config: resources("  portal:\n    a: { name: a, depends_on: [portal.b] }\n"), want: []string{`metorial.yaml:4:32: portal.a.depends_on: "portal.b" is not in the config. Did you mean portal.a?`}},
		"prevent_destroy as text":      {config: resources("  portal:\n    a: { name: a, prevent_destroy: 'true' }\n"), want: []string{"metorial.yaml:4:36: portal.a.prevent_destroy: must be true or false."}},
		"prevent_destroy by reference": {config: "version: 1\nvariables: { p: }\nresources:\n  portal:\n    a: { name: a, prevent_destroy: '${var.p}' }\n", want: []string{"metorial.yaml:5:36: portal.a.prevent_destroy: must be true or false."}},
		"prevent_destroy on data":      {config: "version: 1\ndata:\n  skill:\n    a: { id: b, prevent_destroy: true }", want: []string{"metorial.yaml:4:17: data.skill.a: unknown attribute prevent_destroy."}},
		"import of nothing":            {config: "version: 1\nimports:\n  portal.a: por_1", want: []string{`metorial.yaml:3:3: imports: "portal.a" is not in the config.`}},
		"short import ID":              {config: resources("  consumer_group:\n    a: { name: a, portal_id: b }\nimports:\n  consumer_group.a: cog_1\n"), want: []string{"metorial.yaml:6:21: imports.consumer_group.a: the ID must have the form portal_id/id."}},
		"two backends":                 {config: "version: 1\nbackend: { s3: {}, gcs: {} }", want: []string{"metorial.yaml:2:10: backend: needs exactly one type, like { s3: { bucket: my-state, key: metorial, region: us-east-1 } }."}},
		"reference in backend":         {config: "version: 1\nbackend: { s3: { bucket: '${var.a}' } }", want: []string{"metorial.yaml:2:26: backend.s3.bucket: a backend can't use references. Leave secrets out and set them in the environment, such as AWS_PROFILE for s3."}},

		"JSON position": {file: "metorial.json", config: "{\n\t\"version\": 1,\n\t\"resources\": { \"portal\": { \"é\": { \"name\": \"a\", \"nam\": 1 } } }\n}", want: []string{"metorial.json:3:49: portal.é: unknown attribute nam. Did you mean name?"}},
		"JSON syntax":   {file: "metorial.json", config: "{\n  \"version\": 1,\n  oops\n}", want: []string{"metorial.json:3:3: invalid character 'o' looking for beginning of value."}},
		"short JSON":    {file: "metorial.json", config: "{ \"version\": 1", want: []string{"metorial.json:1:15: the JSON ends too early."}},
		"JSON tail":     {file: "metorial.json", config: "{ \"version\": 1 } {}", want: []string{"metorial.json:1:18: there is something after the end of the config."}},
	} {
		t.Run(name, func(t *testing.T) {
			file := test.file
			if file == "" {
				file = "metorial.yaml"
			}
			_, err := translate(t, file, test.config)
			if err == nil {
				t.Fatal("expected a problem")
			}
			if want := strings.Join(test.want, "\n"); err.Error() != want {
				t.Fatalf("got:\n%s\nwant:\n%s", err, want)
			}
		})
	}
}

func TestAllProblemsAreReportedInOrder(t *testing.T) {
	_, err := translate(t, "metorial.yaml", "version: 1\nresources:\n  portal:\n    b: { nam: 1 }\n    a: { name: 1 }\n  consumer: {}\n")
	want := `metorial.yaml:4:5: portal.b: name is missing.
metorial.yaml:4:10: portal.b: unknown attribute nam. Did you mean name?
metorial.yaml:5:16: portal.a.name: must be text. Put it in quotes: "1".
metorial.yaml:6:3: there is no resource called consumer.`
	if err == nil || err.Error() != want {
		t.Fatalf("got:\n%v\nwant:\n%s", err, want)
	}
}

func TestGeneratedConfigHasNoLines(t *testing.T) {
	document, err := ParseGenerated("metorial.config.ts", []byte(`{"version":1,"resources":{"portal":{"main":{}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	_, err = Translate(document, testSpec(t), Options{ConfigDir: "/a", OutputDir: "/a"})
	if err == nil || err.Error() != "metorial.config.ts: portal.main: name is missing." {
		t.Fatalf("got %v", err)
	}
}

func TestSpecVersion(t *testing.T) {
	if _, err := ParseSpec([]byte(`{"specVersion":2,"resources":[]}`)); err == nil || !strings.Contains(err.Error(), "Update the CLI") {
		t.Fatalf("got %v", err)
	}
	spec, err := DefaultSpec()
	if err != nil {
		t.Fatal(err)
	}
	if spec.Resources["portal"] == nil {
		t.Fatal("the embedded spec has no portal")
	}
}

func TestPathsCountFromTheOutput(t *testing.T) {
	document, err := Parse("a.yaml", []byte("version: 1\nresources:\n  custom_provider:\n    a: { name: a, function: { source_dir: ./fn } }\n    b: { name: b, function: { source_dir: /abs } }\n"))
	if err != nil {
		t.Fatal(err)
	}
	result, err := Translate(document, testSpec(t), Options{ConfigDir: "/work/app", OutputDir: "/work/infra/prod"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"source_dir": "../../app/fn"`, `"source_dir": "/abs"`} {
		if !strings.Contains(string(result.JSON), want) {
			t.Fatalf("%s is missing in\n%s", want, result.JSON)
		}
	}
	if strings.Contains(string(result.JSON), "backend") {
		t.Fatal("a backend was added")
	}
}

func TestQuoteHCL(t *testing.T) {
	for text, want := range map[string]string{
		"engineering": `"engineering"`,
		"a\"b\\${c%{": `"a\"b\\$${c%%{"`,
		"a\nb\u200b":  `"a\u000ab\u200b"`,
	} {
		if got := quoteHCL(text); got != want {
			t.Errorf("%q: got %s, want %s", text, got, want)
		}
	}
}

func TestConfigNames(t *testing.T) {
	result, err := translate(t, "metorial.yaml", "version: 1\ndata:\n  skill:\n    a: { slug: a }\nresources:\n  portal:\n    main: { name: a }\n    main-2: { name: a }\n")
	if err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]string{
		"with metorial_portal.main,":                             "with portal.main,",
		"\x1b[1mmetorial_portal.main-2\x1b[0m":                   "\x1b[1mportal.main-2\x1b[0m",
		"in resource.metorial_portal.main:":                      "in portal.main:",
		"data.metorial_skill.a: failed":                          "data.skill.a: failed",
		"metorial_portal.other and metorial_portal.main.id only": "metorial_portal.other and portal.main.id only",
	} {
		if got := result.ConfigNames(text); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// Terraform and OpenTofu read the escaped strings back as they were written.
func TestEscapingWithRealBinaries(t *testing.T) {
	texts := []string{"${x}", "%{x}", "$${x}", "%%{x}", "$$${x}", "%%%{x}", "a$", "100%", "${", "%{", "\"\\\n<&>", "🚀"}
	input := map[string]any{}
	for _, text := range texts {
		input[escapeTemplate(text)] = escapeTemplate(text)
	}
	config, err := encode(map[string]any{"output": map[string]any{"all": map[string]any{"value": input}}})
	if err != nil {
		t.Fatal(err)
	}

	forEachBinary(t, func(t *testing.T, run func(args ...string) string) {
		folder := t.TempDir()
		if err := os.WriteFile(filepath.Join(folder, "main.tf.json"), config, 0o600); err != nil {
			t.Fatal(err)
		}
		run("-chdir="+folder, "init", "-no-color")
		run("-chdir="+folder, "apply", "-auto-approve", "-no-color")
		output := map[string]string{}
		if err := json.Unmarshal([]byte(run("-chdir="+folder, "output", "-json", "all")), &output); err != nil {
			t.Fatal(err)
		}
		for _, text := range texts {
			if output[text] != text {
				t.Errorf("%q came back as %q", text, output[text])
			}
		}
	})
}

// A value that goes into a string with JSON comes back as it was written, also next to a reference.
func TestJSONTextWithRealBinaries(t *testing.T) {
	document, err := Parse("metorial.yaml", []byte(`
version: 1
variables: { name: { default: Acme } }
resources:
  connector:
    main:
      name: Main
      flow:
        middleware:
          - set_args:
              value: { texts: ["$${x}", "a\\b", "\\\\b", "\b\f\n<&>", "🚀"], name: "${var.name} Inc.", number: 5, none: null }
`))
	if err != nil {
		t.Fatal(err)
	}
	result, err := Translate(document, testSpec(t), Options{ConfigDir: "/work", OutputDir: "/work/.metorial", StatePath: "../metorial.tfstate"})
	if err != nil {
		t.Fatal(err)
	}
	config := struct {
		Resource map[string]map[string]struct {
			Flow struct {
				Middleware []struct {
					SetArgs struct {
						Value string `json:"value"`
					} `json:"set_args"`
				} `json:"middleware"`
			} `json:"flow"`
		} `json:"resource"`
	}{}
	if err := json.Unmarshal(result.JSON, &config); err != nil {
		t.Fatal(err)
	}
	value := config.Resource["metorial_connector"]["main"].Flow.Middleware[0].SetArgs.Value
	main, err := encode(map[string]any{
		"variable": map[string]any{"name": map[string]any{"default": "Acme"}},
		"output":   map[string]any{"value": map[string]any{"value": value}},
	})
	if err != nil {
		t.Fatal(err)
	}

	forEachBinary(t, func(t *testing.T, run func(args ...string) string) {
		folder := t.TempDir()
		if err := os.WriteFile(filepath.Join(folder, "main.tf.json"), main, 0o600); err != nil {
			t.Fatal(err)
		}
		run("-chdir="+folder, "init", "-no-color")
		run("-chdir="+folder, "apply", "-auto-approve", "-no-color")
		var text string
		if err := json.Unmarshal([]byte(run("-chdir="+folder, "output", "-json", "value")), &text); err != nil {
			t.Fatal(err)
		}
		output := struct {
			Texts  []string `json:"texts"`
			Name   string   `json:"name"`
			Number int      `json:"number"`
		}{}
		if err := json.Unmarshal([]byte(text), &output); err != nil {
			t.Fatal(err)
		}
		if want := []string{"${x}", `a\b`, `\\b`, "\b\f\n<&>", "🚀"}; !slices.Equal(output.Texts, want) {
			t.Errorf("got %q, want %q", output.Texts, want)
		}
		if output.Name != "Acme Inc." || output.Number != 5 {
			t.Errorf("got %+v", output)
		}
	})
}

// Without the provider, validate gets as far as asking for it once the syntax is fine.
func TestGoldenSyntaxWithRealBinaries(t *testing.T) {
	files, err := filepath.Glob("testdata/golden/*.tf.json")
	if err != nil || len(files) == 0 {
		t.Fatal("no golden files", err)
	}
	forEachBinary(t, func(t *testing.T, run func(args ...string) string) {
		for _, file := range files {
			config, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			folder := t.TempDir()
			if err := os.WriteFile(filepath.Join(folder, "main.tf.json"), config, 0o600); err != nil {
				t.Fatal(err)
			}

			result := struct {
				Diagnostics []struct {
					Severity string `json:"severity"`
					Summary  string `json:"summary"`
					Detail   string `json:"detail"`
				} `json:"diagnostics"`
			}{}
			if err := json.Unmarshal([]byte(run("-chdir="+folder, "validate", "-json")), &result); err != nil {
				t.Fatal(err)
			}
			for _, item := range result.Diagnostics {
				if item.Severity == "error" && item.Summary != "Missing required provider" {
					t.Errorf("%s: %s: %s", file, item.Summary, item.Detail)
				}
			}
		}
	})
}

func forEachBinary(t *testing.T, test func(t *testing.T, run func(args ...string) string)) {
	for _, name := range []string{"tofu", "terraform"} {
		t.Run(name, func(t *testing.T) {
			path, err := exec.LookPath(name)
			if err != nil {
				t.Skip(name + " is not installed")
			}
			test(t, func(args ...string) string {
				command := exec.Command(path, args...)
				command.Env = append(os.Environ(), "CHECKPOINT_DISABLE=1", "TF_CLI_CONFIG_FILE="+os.DevNull)
				var stderr strings.Builder
				command.Stderr = &stderr
				output, err := command.Output()
				// validate -json reports problems in its output.
				if err != nil && len(output) == 0 {
					t.Fatalf("%s %v: %v\n%s", name, args, err, stderr.String())
				}
				return string(output)
			})
		})
	}
}
