package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/metorial/cli/internal/app"
	"github.com/metorial/cli/internal/terminal"
)

type routingRepo struct {
	t      *testing.T
	server *routingServer
	path   string
	folder string
}

func newRoutingRepo(t *testing.T, slugs ...string) *routingRepo {
	t.Helper()
	server := newRoutingServer(t)
	for _, slug := range slugs {
		server.put(slug, "vendor/large")
	}

	t.Setenv("METORIAL_TOKEN", "")
	t.Setenv("METORIAL_INSTANCE_ID", "")
	t.Setenv("METORIAL_SKIP_UPDATE_CHECK", "1")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("METORIAL_API_KEY", routingKey)
	t.Setenv("METORIAL_API_HOST", server.URL)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	path := t.TempDir()
	repo := &routingRepo{t: t, server: server, path: path, folder: filepath.Join(path, "routing", "production")}
	repo.git("init", "--quiet")
	return repo
}

func exportedRoutingRepo(t *testing.T, slugs ...string) (*routingRepo, string) {
	t.Helper()
	repo := newRoutingRepo(t, slugs...)
	repo.run(0, "export")
	return repo, repo.commit()
}

func (r *routingRepo) git(args ...string) string {
	r.t.Helper()
	command := exec.Command("git", append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	command.Dir = r.path
	env := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		key = strings.ToUpper(key)
		return strings.HasPrefix(key, "GIT_") || strings.HasPrefix(key, "METORIAL_")
	})
	command.Env = append(env, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")

	output, err := command.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func (r *routingRepo) commit() string {
	r.t.Helper()
	r.git("add", "--all")
	r.git("commit", "--quiet", "--allow-empty", "-m", "change")
	return r.git("rev-parse", "HEAD")
}

func (r *routingRepo) file(name string) string {
	return filepath.Join(r.folder, name)
}

func (r *routingRepo) read(name string) string {
	r.t.Helper()
	data, err := os.ReadFile(r.file(name))
	if err != nil {
		r.t.Fatal(err)
	}
	return string(data)
}

func (r *routingRepo) write(name, content string) {
	r.t.Helper()
	if err := os.MkdirAll(r.folder, 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(r.file(name), []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *routingRepo) replace(name, old, new string) {
	r.t.Helper()
	content := r.read(name)
	if !strings.Contains(content, old) {
		r.t.Fatalf("%s does not contain %q:\n%s", name, old, content)
	}
	r.write(name, strings.ReplaceAll(content, old, new))
}

func (r *routingRepo) run(code int, args ...string) string {
	r.t.Helper()
	stdout, stderr := r.runWithStderr(code, args...)
	return stdout + stderr
}

func (r *routingRepo) runWithStderr(code int, args ...string) (string, string) {
	r.t.Helper()
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	application := app.NewWithIO(strings.NewReader(""), stdout, stderr, terminal.Features{}, terminal.Features{})
	full := append([]string{"virtual-models", args[0], r.folder}, args[1:]...)
	actual := RunAdminArgs(application, full)
	output := stdout.String() + stderr.String()
	if actual != code {
		r.t.Fatalf("%v: exit %d, expected %d\n%s", args, actual, code, output)
	}
	if strings.Contains(output, routingKey) || strings.Contains(output, r.server.token) {
		r.t.Fatal("the output contains the key")
	}
	return stdout.String(), stderr.String()
}

func (r *routingRepo) useServiceToken(token string) {
	r.t.Helper()
	r.server.token = token
	r.t.Setenv("METORIAL_API_KEY", "")
	r.t.Setenv("METORIAL_TOKEN", token)
	r.t.Setenv("METORIAL_INSTANCE_ID", routingInstance)
}

func (r *routingRepo) expectWrites(expected ...string) {
	r.t.Helper()
	if !slices.Equal(r.server.writes, expected) {
		r.t.Fatalf("writes = %v, expected %v", r.server.writes, expected)
	}
}

func expectText(t *testing.T, output string, expected ...string) {
	t.Helper()
	for _, text := range expected {
		if !strings.Contains(output, text) {
			t.Fatalf("expected %q in:\n%s", text, output)
		}
	}
}

func TestRoutingRepoIgnoresCallerGitOverrides(t *testing.T) {
	caller, head := exportedRoutingRepo(t, "original")
	caller.write("untracked.yaml", "untracked")
	status := caller.git("status", "--porcelain")
	t.Setenv("GIT_DIR", filepath.Join(caller.path, ".git"))
	t.Setenv("GIT_WORK_TREE", caller.path)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(caller.path, ".git", "index"))

	other, _ := exportedRoutingRepo(t, "other")
	if files := other.git("ls-files"); files != "routing/production/other.yaml" {
		t.Fatalf("unexpected fixture index: %s", files)
	}
	if caller.git("rev-parse", "HEAD") != head || caller.git("status", "--porcelain") != status {
		t.Fatal("fixture changed the caller's repository")
	}
}

func TestVirtualModelsExportThenApplySavesOnlyChanges(t *testing.T) {
	repo := newRoutingRepo(t, "alpha", "beta", "gamma")
	repo.server.models["gamma"]["description"] = "Existing description"

	expectText(t, repo.run(0, "export"), "alpha.yaml: written", "3 written, 0 unchanged.")
	base := repo.commit()
	expectText(t, repo.run(0, "check", "--base", base), "0 to update, 3 unchanged.")
	repo.run(0, "apply", "--base", base)
	repo.expectWrites()

	repo.replace("beta.yaml", "vendor/large", "vendor/small")
	repo.replace("gamma.yaml", "name: gamma", "name: Gamma")
	repo.write("new.yaml", strings.ReplaceAll(repo.read("alpha.yaml"), "alpha", "new"))
	expectText(t, repo.run(0, "check", "--base", base),
		"beta.yaml: update\n  definition.rules.short.models.0.model: vendor/large -> vendor/small\n",
		"gamma.yaml: update\n  name: gamma -> Gamma\n", "new.yaml: create", "Nothing was changed.")
	expectText(t, repo.run(0, "apply", "--base", base, "--dry-run"), "1 to create, 2 to update", "Nothing was changed.")
	repo.expectWrites()

	version := repo.server.versionID("beta")
	expectText(t, repo.run(0, "apply", "--base", base), "beta.yaml: update, saved", "Done. 3 applied.")
	repo.expectWrites("PATCH beta", "PATCH gamma", "POST new")
	if repo.server.bodies[0]["expected_version_id"] != version || repo.server.bodies[0]["name"] != nil || repo.server.bodies[0]["bypass_reason"] != nil {
		t.Fatalf("unexpected update: %v", repo.server.bodies[0])
	}
	if _, ok := repo.server.bodies[1]["definition"]; ok {
		t.Fatalf("a new name must not create a version: %v", repo.server.bodies[1])
	}

	expectText(t, repo.run(0, "apply", "--base", base), "0 to create, 0 to update, 4 unchanged.")
	expectText(t, repo.run(0, "export"), "0 written, 4 unchanged.")
	repo.expectWrites("PATCH beta", "PATCH gamma", "POST new")
}

func TestVirtualModelsCheckReferencesAgainstWholeFolder(t *testing.T) {
	repo := newRoutingRepo(t)
	repo.write("first.yaml", `slug: first
name: First
definition:
  rules:
    - id: short
      when: "true"
      models: [{model: vendor/large}, {model: "  MIDDLE  "}]
  default:
    models: [{model: vendor/large}]
`)
	repo.write("middle.yaml", "slug: middle\nname: Middle\ndefinition: {rules: [], default: {models: [{model: vendor/small}]}}\n")
	repo.write("third.yaml", "slug: third\nname: Third\ndefinition: {rules: [], default: {models: [{model: middle}]}}\n")

	for _, args := range [][]string{{"check"}, {"apply", "--dry-run"}, {"apply", "--overwrite", "middle"}} {
		expectText(t, repo.run(1, args...), "first.yaml: create", "rules.0.models.1.model: middle is a virtual model",
			"third.yaml: create", "default.models.0.model: middle is a virtual model", "Nothing was changed.")
	}
	repo.expectWrites()
}

func TestVirtualModelsProtectsLiveTargetsAndResumesWithServiceToken(t *testing.T) {
	repo := newRoutingRepo(t, "beta")
	repo.server.put("zeta", "Alias")
	repo.useServiceToken("service_account_read")
	repo.run(0, "export")
	base := repo.commit()
	repo.write("alias.yaml", "slug: alias\nname: Alias\ndefinition: {rules: [], default: {models: [{model: vendor/small}]}}\n")
	repo.replace("beta.yaml", "vendor/large", "vendor/small")
	expectText(t, repo.run(1, "check", "--base", base), "zeta.yaml: unchanged", "rules.0.models.0.model: alias is a virtual model")

	if err := os.Remove(repo.file("zeta.yaml")); err != nil {
		t.Fatal(err)
	}
	expectText(t, repo.run(1, "apply", "--base", base), "this slug would hide the target of live virtual model zeta at rules.0.models.0.model")
	repo.expectWrites()

	repo.run(0, "export", "zeta")
	repo.replace("zeta.yaml", "model: Alias", "model: vendor/large")
	expectText(t, repo.run(0, "check", "--base", base), "Using ins_production", "1 to create, 2 to update")
	repo.useServiceToken("service_account_deploy")
	repo.server.failWrites["zeta"] = 503
	expectText(t, repo.run(1, "apply", "--base", base), "Stopped. Applied: beta.", "zeta.yaml: update, not saved")
	repo.expectWrites("PATCH beta", "PATCH zeta")

	delete(repo.server.failWrites, "zeta")
	repo.useServiceToken("service_account_recovery")
	expectText(t, repo.run(0, "check", "--base", base), "1 to create, 1 to update, 1 unchanged")
	repo.run(0, "apply", "--base", base)
	expectText(t, repo.run(0, "apply", "--base", base), "3 unchanged")
	repo.expectWrites("PATCH beta", "PATCH zeta", "PATCH zeta", "POST alias")
}

func TestVirtualModelsStaleValidationStopsBeforeFirstWrite(t *testing.T) {
	for _, scenario := range []string{"deleted", "created", "unchanged edited", "invalid edited", "invalid deleted"} {
		t.Run(scenario, func(t *testing.T) {
			repo := newRoutingRepo(t, "alpha", "beta")
			repo.useServiceToken("service_account_deploy")
			repo.run(0, "export")
			base := repo.commit()
			repo.replace("alpha.yaml", "vendor/large", "vendor/small")

			switch scenario {
			case "deleted":
				repo.replace("beta.yaml", "vendor/large", "vendor/small")
				repo.server.deleteBeforeCheck = "beta"
			case "created":
				repo.write("gamma.yaml", strings.ReplaceAll(repo.read("beta.yaml"), "beta", "gamma"))
				repo.server.editBeforeCheck = "gamma"
			case "unchanged edited":
				repo.server.editBeforeCheck = "beta"
			case "invalid edited":
				repo.server.editBeforeCheck = "beta"
				repo.server.invalid["beta"] = "Unknown variable."
			case "invalid deleted":
				repo.server.deleteBeforeCheck = "beta"
				repo.server.invalid["beta"] = "Unknown variable."
			}
			output := repo.run(3, "apply", "--base", base)
			expectText(t, output, "not safe to replace:", "Nothing was changed.")
			if strings.Contains(output, "the live version has the same problem") {
				t.Fatalf("the version changed during validation: %s", output)
			}
			repo.expectWrites()
		})
	}
}

func TestVirtualModelsOptimizationRequiresServerSupportAndRoundTrips(t *testing.T) {
	repo, base := exportedRoutingRepo(t, "alpha")
	repo.replace("alpha.yaml", "  default:", `      optimization:
        priority: lowest_cost
        max_estimated_cost_usd: 0.015
        min_quality: 0
  default:
    optimization:
      priority: weighted
      max_estimated_cost_usd: 0`)
	repo.write("beta.yaml", strings.ReplaceAll(repo.read("alpha.yaml"), "alpha", "beta"))

	expectText(t, repo.run(1, "apply", "--base", base), "does not report support for optimization")
	repo.expectWrites()

	repo.server.optimization = true
	expectText(t, repo.run(0, "check", "--base", base), "definition.rules.short.optimization.priority: (none) -> lowest_cost",
		"definition.default.optimization.max_estimated_cost_usd: (none) -> 0")
	repo.run(0, "apply", "--base", base)
	repo.expectWrites("PATCH alpha", "POST beta")
	for _, body := range repo.server.bodies {
		definition := body["definition"].(map[string]any)
		rule := definition["rules"].([]any)[0].(map[string]any)["optimization"].(map[string]any)
		fallback := definition["default"].(map[string]any)["optimization"].(map[string]any)
		if rule["priority"] != "lowest_cost" || rule["max_estimated_cost_usd"] != 0.015 || rule["min_quality"] != 0.0 ||
			fallback["priority"] != "weighted" || fallback["max_estimated_cost_usd"] != 0.0 || len(fallback) != 2 {
			t.Fatalf("unexpected settings: %v / %v", rule, fallback)
		}
	}
	expectText(t, repo.run(0, "export"), "0 written, 2 unchanged")
	expectText(t, repo.run(0, "check", "--base", base), "2 unchanged")
}

func TestVirtualModelsRequestCostLimitRequiresServerSupportAndRoundTrips(t *testing.T) {
	repo, base := exportedRoutingRepo(t, "alpha")
	repo.replace("alpha.yaml", "definition:", "definition:\n  max_estimated_request_cost_usd: 0")
	repo.write("beta.yaml", strings.NewReplacer("alpha", "beta", "cost_usd: 0", "cost_usd: 0.025").Replace(repo.read("alpha.yaml")))

	for _, capabilities := range []struct {
		optimization, requestCostLimit bool
		missing                        string
	}{
		{false, false, "max_estimated_request_cost_usd"},
		{true, false, "max_estimated_request_cost_usd"},
		{false, true, "optimization"},
	} {
		repo.server.optimization = capabilities.optimization
		repo.server.requestCostLimit = capabilities.requestCostLimit
		for _, args := range [][]string{{"check"}, {"apply", "--dry-run"}, {"apply"}} {
			output := repo.run(1, append(args, "--base", base)...)
			if strings.Count(output, "does not report support for "+capabilities.missing) != 2 {
				t.Fatalf("expected both create and update to be blocked for %+v:\n%s", capabilities, output)
			}
		}
		repo.expectWrites()
	}

	repo.server.optimization = true
	repo.server.requestCostLimit = true
	expectText(t, repo.run(0, "check", "--base", base), "definition.max_estimated_request_cost_usd: (none) -> 0")
	repo.run(0, "apply", "--base", base)
	repo.expectWrites("PATCH alpha", "POST beta")
	for index, want := range []float64{0, 0.025} {
		definition := repo.server.bodies[index]["definition"].(map[string]any)
		if got := definition["max_estimated_request_cost_usd"]; got != want {
			t.Fatalf("saved request cost limit %v, want %v", got, want)
		}
	}

	repo.replace("alpha.yaml", "  max_estimated_request_cost_usd: 0\n", "")
	expectText(t, repo.run(0, "export"), "1 written, 1 unchanged")
	expectText(t, repo.read("alpha.yaml"), "  max_estimated_request_cost_usd: 0\n")
	expectText(t, repo.run(0, "check"), "2 unchanged")
}

func TestVirtualModelsRemovingLiveRequestCostLimitRequiresServerSupport(t *testing.T) {
	repo := newRoutingRepo(t, "alpha")
	definition := routingDefinition("vendor/large")
	definition["max_estimated_request_cost_usd"] = 0
	repo.server.save("alpha", map[string]any{"definition": definition})
	repo.run(0, "export")
	base := repo.commit()

	repo.server.optimization = true
	repo.server.requestCostLimit = true
	repo.replace("alpha.yaml", "max_estimated_request_cost_usd: 0", "max_estimated_request_cost_usd:")
	expectText(t, repo.run(1, "apply", "--base", base), "max_estimated_request_cost_usd cannot be null")
	repo.expectWrites()

	repo.server.requestCostLimit = false
	repo.replace("alpha.yaml", "  max_estimated_request_cost_usd:\n", "")
	expectText(t, repo.run(1, "apply", "--overwrite", "alpha"), "does not report support for max_estimated_request_cost_usd")
	repo.expectWrites()

	repo.server.optimization = false
	repo.server.requestCostLimit = true
	expectText(t, repo.run(1, "apply", "--overwrite", "alpha"), "does not report support for optimization")
	repo.expectWrites()

	repo.server.optimization = true
	expectText(t, repo.run(0, "check", "--base", base), "definition.max_estimated_request_cost_usd: 0 -> (none)")
	repo.run(0, "apply", "--base", base)
	repo.expectWrites("PATCH alpha")
	if _, exists := repo.server.bodies[0]["definition"].(map[string]any)["max_estimated_request_cost_usd"]; exists {
		t.Fatal("expected the request cost limit to be omitted")
	}
}

func TestVirtualModelsRequestCostLimitRequiresServerSupportAndKeepsZero(t *testing.T) {
	repo, base := exportedRoutingRepo(t, "alpha")
	original := repo.read("alpha.yaml")
	repo.replace("alpha.yaml", "definition:", "definition:\n  max_estimated_request_cost_usd: 0")
	repo.write("beta.yaml", strings.ReplaceAll(repo.read("alpha.yaml"), "alpha", "beta"))

	repo.server.requestCostLimit = true
	expectText(t, repo.run(1, "apply", "--base", base), "does not report support for optimization")
	repo.server.optimization = true
	repo.server.requestCostLimit = false
	expectText(t, repo.run(1, "apply", "--base", base), "does not report support for max_estimated_request_cost_usd")
	repo.expectWrites()

	repo.server.requestCostLimit = true
	expectText(t, repo.run(0, "check", "--base", base), "definition.max_estimated_request_cost_usd: (none) -> 0")
	repo.run(0, "apply", "--base", base)
	repo.expectWrites("PATCH alpha", "POST beta")
	for _, body := range repo.server.bodies {
		if body["definition"].(map[string]any)["max_estimated_request_cost_usd"] != 0.0 {
			t.Fatalf("missing zero request cost limit: %v", body)
		}
	}

	repo.write("alpha.yaml", original)
	expectText(t, repo.run(0, "export"), "1 written, 1 unchanged")
	expectText(t, repo.read("alpha.yaml"), "  max_estimated_request_cost_usd: 0\n")

	if err := os.Remove(repo.file("beta.yaml")); err != nil {
		t.Fatal(err)
	}
	base = repo.commit()
	repo.write("alpha.yaml", original)
	repo.server.requestCostLimit = false
	expectText(t, repo.run(1, "apply", "--base", base), "definition.max_estimated_request_cost_usd: 0 -> (none)", "does not report support for max_estimated_request_cost_usd")
	repo.expectWrites("PATCH alpha", "POST beta")
}

func TestVirtualModelsExportRejectsSkippedNameCollisionsBeforeWriting(t *testing.T) {
	repo := newRoutingRepo(t, "alpha", "beta")
	repo.write("BeTa.YaMl", "local changes\n")

	expectText(t, repo.run(1, "export"), "BeTa.YaMl", "beta.yaml", "Nothing was written")
	if got := repo.read("BeTa.YaMl"); got != "local changes\n" {
		t.Fatalf("skipped file was overwritten: %q", got)
	}
	if files, err := os.ReadDir(repo.folder); err != nil || len(files) != 1 {
		t.Fatalf("a failed export left files: %v, %v", files, err)
	}

	expectText(t, repo.run(0, "export", "alpha"), "alpha.yaml: written", "BeTa.YaMl")
}

func TestVirtualModelsExportKeepsMatchingFiles(t *testing.T) {
	repo := newRoutingRepo(t, "alpha", "beta")
	repo.run(0, "export", "alpha")
	if _, err := os.Stat(repo.file("beta.yaml")); !os.IsNotExist(err) {
		t.Fatalf("beta was not asked for: %v", err)
	}

	commented := "# Agreed in review\n" + repo.read("alpha.yaml")
	repo.write("alpha.yaml", commented)
	repo.write("old.yaml", strings.ReplaceAll(repo.read("alpha.yaml"), "alpha", "old"))
	expectText(t, repo.run(0, "export"), "left alone: old.yaml", "1 written, 1 unchanged.")
	if repo.read("alpha.yaml") != commented {
		t.Fatalf("a matching file was rewritten:\n%s", repo.read("alpha.yaml"))
	}
	expectText(t, repo.run(1, "export", "agvm_alpha"), "no live virtual model has the slug agvm_alpha")
}

func TestVirtualModelsExportWritesAllOrNothing(t *testing.T) {
	repo := newRoutingRepo(t, "alpha", "middle", "zeta")
	repo.server.models["middle"]["name"] = ""

	expectText(t, repo.run(1, "export"), "can't export middle. Nothing was written: name is missing")
	if files, _ := os.ReadDir(repo.folder); len(files) != 0 {
		t.Fatalf("a failed export left files: %v", files)
	}

	repo.server.models["middle"]["name"] = " "
	expectText(t, repo.run(0, "export"), "3 written, 0 unchanged.")
	expectText(t, repo.run(0, "check"), "3 unchanged.")
}

func TestVirtualModelsReadsOnlyBaselineBlobsNeededForComparison(t *testing.T) {
	repo, base := exportedRoutingRepo(t, "alpha", "beta", "removed")
	if err := os.Remove(repo.file("removed.yaml")); err != nil {
		t.Fatal(err)
	}

	check := func(want int, args ...string) {
		t.Helper()
		trace := filepath.Join(t.TempDir(), "trace")
		t.Setenv("GIT_TRACE", trace)
		repo.run(0, append(args, "--base", base)...)
		data, err := os.ReadFile(trace)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "git ls-tree") || strings.Count(string(data), "git cat-file blob") != want {
			t.Fatalf("expected ls-tree and %d cat-file calls, got:\n%s", want, data)
		}
	}

	check(0, "check")
	repo.replace("beta.yaml", "vendor/large", "vendor/small")
	check(0, "apply", "--dry-run", "--overwrite", "beta")
	check(1, "check")
}

func TestVirtualModelsOversizedBaselineIsAConflictBeforeReadingBlob(t *testing.T) {
	repo := newRoutingRepo(t, "alpha")
	repo.run(0, "export")
	file := repo.read("alpha.yaml")
	atLimit := file + strings.Repeat("#", 1024*1024-len(file))
	repo.write("alpha.yaml", atLimit)
	valid := repo.commit()
	repo.write("alpha.yaml", atLimit+"#")
	oversized := repo.commit()

	repo.write("alpha.yaml", strings.ReplaceAll(file, "vendor/large", "vendor/small"))
	repo.run(0, "check", "--base", valid)
	trace := filepath.Join(t.TempDir(), "trace")
	t.Setenv("GIT_TRACE", trace)
	expectText(t, repo.run(3, "apply", "--base", oversized), "not safe to replace", "--overwrite alpha")
	repo.expectWrites()

	data, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "git cat-file blob") {
		t.Fatalf("read an oversized blob:\n%s", data)
	}
}

func TestVirtualModelsStopsAtEditsOutsideGit(t *testing.T) {
	repo := newRoutingRepo(t, "alpha", "beta")
	empty := repo.commit()
	repo.run(0, "export")
	base := repo.commit()
	repo.replace("alpha.yaml", "vendor/large", "vendor/small")
	repo.replace("beta.yaml", "vendor/large", "vendor/small")

	expectText(t, repo.run(0, "check"), "Without --base")
	expectText(t, repo.run(3, "apply"), "Pass the last applied commit as --base")
	expectText(t, repo.run(3, "apply", "--base", empty), "it is live, but was not in Git at "+empty[:10])

	repo.server.put("alpha", "vendor/dashboard")
	for _, command := range []string{"check", "apply"} {
		expectText(t, repo.run(3, command, "--base", base), "the live version is not the one in Git at "+base[:10], "--overwrite alpha")
	}
	expectText(t, repo.run(1, "apply", "--base", base, "--overwrite", "alpa"), "--overwrite alpa has no file")
	repo.expectWrites()

	repo.run(0, "apply", "--base", base, "--overwrite", "alpha")
	repo.expectWrites("PATCH alpha", "PATCH beta")

	expectText(t, repo.run(1, "check", "--base", "0000000000000000000000000000000000000000"), "check out the full history")
	expectText(t, repo.run(1, "check", "--base", "--output=/x"), "can't find the commit")
}

func TestVirtualModelsStopsAtEditsWhileSaving(t *testing.T) {
	for name, setup := range map[string]func(*routingServer){
		"before the last read": func(server *routingServer) { server.editBeforeRead = "beta" },
		"after the last read":  func(server *routingServer) { server.editBeforeSave = "beta" },
	} {
		t.Run(name, func(t *testing.T) {
			repo, base := exportedRoutingRepo(t, "alpha", "beta", "gamma")
			for _, slug := range []string{"alpha", "beta", "gamma"} {
				repo.replace(slug+".yaml", "vendor/large", "vendor/small")
			}

			setup(repo.server)
			expectText(t, repo.run(3, "apply", "--base", base), "Stopped. Applied: alpha. Not applied: beta, gamma.", "it was edited")
			if encoded, _ := json.Marshal(repo.server.models["beta"]); !strings.Contains(string(encoded), "vendor/edited") {
				t.Fatalf("the edit was replaced: %s", encoded)
			}
		})
	}
}

func TestVirtualModelsDeletionAfterLastReadIsAConflict(t *testing.T) {
	repo, base := exportedRoutingRepo(t, "alpha", "beta")
	repo.replace("alpha.yaml", "vendor/large", "vendor/small")
	repo.replace("beta.yaml", "vendor/large", "vendor/small")
	repo.server.deleteBeforeSave = "alpha"

	expectText(t, repo.run(3, "apply", "--base", base), "it was deleted while this ran")
	repo.expectWrites("PATCH alpha")
	if repo.server.models["alpha"] != nil {
		t.Fatal("the deleted virtual model was recreated")
	}
}

func TestVirtualModelsProtectsMetadataAfterLastRead(t *testing.T) {
	for _, field := range []string{"name", "description"} {
		t.Run(field, func(t *testing.T) {
			repo := newRoutingRepo(t, "alpha")
			if field == "description" {
				repo.server.models["alpha"]["description"] = "Original"
			}
			version := repo.server.versionID("alpha")
			repo.run(0, "export")
			base := repo.commit()
			repo.replace("alpha.yaml", "name: alpha", "name: CLI edit")
			if field == "description" {
				repo.replace("alpha.yaml", "description: Original", "description: CLI edit")
				repo.replace("alpha.yaml", "vendor/large", "vendor/small")
			}

			repo.server.metadataEditBeforeSave = field
			expectText(t, repo.run(3, "apply", "--base", base), "it was edited")
			repo.expectWrites("PATCH alpha")
			if repo.server.models["alpha"][field] != "Dashboard edit" || repo.server.versionID("alpha") != version {
				t.Fatalf("stale update changed the model: %v", repo.server.models["alpha"])
			}
		})
	}
}

func TestVirtualModelsRequiresServerProtectionForMetadataEdits(t *testing.T) {
	repo := newRoutingRepo(t, "alpha")
	repo.server.versionOnly = true
	repo.run(0, "export")
	base := repo.commit()
	repo.replace("alpha.yaml", "name: alpha", "name: CLI edit")

	expectText(t, repo.run(1, "apply", "--base", base), "cannot protect concurrent")
	repo.expectWrites()
	repo.replace("alpha.yaml", "name: CLI edit", "name: alpha")
	repo.replace("alpha.yaml", "vendor/large", "vendor/small")
	repo.run(0, "apply", "--base", base)
	repo.expectWrites("PATCH alpha")
}

func TestVirtualModelsMetadataEditsDoNotRequireComparisons(t *testing.T) {
	repo, base := exportedRoutingRepo(t, "alpha", "beta")
	repo.server.missing["alpha"], repo.server.missing["beta"] = true, true
	repo.replace("alpha.yaml", "name: alpha", "name: Alpha")
	repo.replace("beta.yaml", "name: beta", "name: beta\ndescription: Updated")

	repo.run(0, "check", "--base", base)
	repo.expectWrites()
	repo.run(0, "apply", "--base", base)
	repo.expectWrites("PATCH alpha", "PATCH beta")
	for _, body := range repo.server.bodies {
		if _, ok := body["definition"]; ok {
			t.Fatalf("metadata edit republished the definition: %v", body)
		}
	}
	if repo.server.models["alpha"]["name"] != "Alpha" || repo.server.models["beta"]["description"] != "Updated" {
		t.Fatal("metadata edits were not saved")
	}
}

func TestVirtualModelsReportsMissingComparisons(t *testing.T) {
	repo, base := exportedRoutingRepo(t, "alpha", "beta")
	repo.replace("alpha.yaml", "vendor/large", "vendor/small")
	repo.replace("beta.yaml", "vendor/large", "vendor/small")

	repo.server.missing["beta"] = true
	for _, command := range []string{"check", "apply"} {
		expectText(t, repo.run(2, command, "--base", base), "comparison missing: rule short: vendor/small has no passing comparison with vendor/large (missing). Never compared.", "unpublished dashboard draft, including any quality settings", "Approve Comparison", "retry from Git")
	}
	repo.expectWrites()

	repo.server.missing["beta"] = false
	repo.server.failWrites["beta"] = 412
	expectText(t, repo.run(2, "apply", "--base", base), "Stopped. Applied: alpha. Not applied: beta.")
}

func TestVirtualModelsRefusesInvalidFiles(t *testing.T) {
	repo, base := exportedRoutingRepo(t, "alpha", "beta")
	repo.replace("alpha.yaml", "vendor/large", "vendor/small")
	repo.replace("beta.yaml", "when:", "wen:")
	expectText(t, repo.run(1, "apply", "--base", base), "beta.yaml: invalid", "line 6: field wen not found")
	expectText(t, repo.run(1, "export"), "can't replace beta.yaml")

	repo.replace("beta.yaml", "wen:", "when:")
	repo.server.invalid["alpha"] = "Unknown variable."
	repo.server.invalid["beta"] = "Unknown variable."
	expectText(t, repo.run(1, "apply", "--base", base), "error: rules.0.when: Unknown variable.", "note: the live version has the same problem")

	repo.server.invalid = map[string]string{}
	repo.server.models["alpha"]["current_version"].(map[string]any)["definition"].(map[string]any)["retries"] = 3
	expectText(t, repo.run(1, "apply", "--base", base), "Update the CLI", "retries")
	expectText(t, repo.run(1, "export"), "can't export alpha", "retries")
	repo.expectWrites()
}

func TestVirtualModelsLeavesDeletionToTheDashboard(t *testing.T) {
	repo, base := exportedRoutingRepo(t, "alpha", "beta")

	delete(repo.server.models, "alpha")
	for _, command := range []string{"check", "apply"} {
		expectText(t, repo.run(3, command, "--base", base), "alpha.yaml: create", "it was already in Git at "+base[:10]+" but isn't live", "--overwrite alpha to create it again")
	}
	repo.expectWrites()

	repo.server.missing["alpha"] = true
	expectText(t, repo.run(2, "apply", "--base", base, "--overwrite", "alpha"), "This slug belonged to a deleted virtual model", "Choose another slug")
	repo.expectWrites()

	repo.server.missing["alpha"] = false
	repo.run(0, "apply", "--base", base, "--overwrite", "alpha")
	repo.expectWrites("POST alpha")

	if err := os.Remove(repo.file("beta.yaml")); err != nil {
		t.Fatal(err)
	}
	expectText(t, repo.run(0, "apply", "--base", base), "Live without a file, left alone: beta")
	repo.expectWrites("POST alpha")
}

func TestVirtualModelsReportsTheMostImportantProblem(t *testing.T) {
	repo, base := exportedRoutingRepo(t, "alpha", "beta")
	repo.replace("alpha.yaml", "vendor/large", "vendor/small")
	repo.replace("beta.yaml", "vendor/large", "vendor/small")
	repo.server.missing["alpha"], repo.server.missing["beta"] = true, true

	repo.server.editBeforeCheck = "beta"
	expectText(t, repo.run(3, "check", "--base", base), "comparison missing: ", "it was edited while this check ran")

	repo.server.editBeforeCheck = ""
	repo.server.invalid["alpha"] = "Bad\n##[error]\x1b[31mvalue"
	output := repo.run(1, "check", "--base", base)
	expectText(t, output, "alpha.yaml: update", `error: rules.0.when: Bad #\x23[error] [31mvalue`)
	repo.expectWrites()
}

func TestVirtualModelsSaysWhatItSkips(t *testing.T) {
	repo := newRoutingRepo(t, "alpha")
	expectText(t, repo.run(0, "export"), "Using the instance of this key at "+repo.server.URL)
	repo.write("BETA.YAML", "slug: beta\n")
	repo.write("README.md", "Routing rules")
	if err := os.Mkdir(repo.file("staging"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"check", "export"} {
		expectText(t, repo.run(0, command), "Skipped, because only .yaml files directly in the folder are read: BETA.YAML, staging")
	}

	repo.write("alpha.yaml", strings.Repeat("#", 1024*1024+1))
	expectText(t, repo.run(1, "check"), "larger than 1 MB")

	if err := os.Symlink(repo.folder, filepath.Join(repo.path, "link")); err != nil {
		t.Fatal(err)
	}
	repo.folder = filepath.Join(repo.path, "link")
	for _, command := range []string{"check", "export"} {
		expectText(t, repo.run(1, command), "is a link. Use the folder it points to.")
	}
}

func TestVirtualModelsStaysInsideTheFolder(t *testing.T) {
	repo := newRoutingRepo(t, "alpha")
	outside := filepath.Join(repo.path, "outside.yaml")
	if err := os.WriteFile(outside, []byte("slug: secret-text\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(repo.folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../outside.yaml", repo.file("alpha.yaml")); err != nil {
		t.Fatal(err)
	}

	for _, command := range []string{"check", "export"} {
		output := repo.run(1, command)
		expectText(t, output, "link or a folder")
		if strings.Contains(output, "secret-text") {
			t.Fatalf("a file outside the folder was read:\n%s", output)
		}
	}
	if data, _ := os.ReadFile(outside); string(data) != "slug: secret-text\n" {
		t.Fatalf("a file outside the folder was changed: %s", data)
	}

	if err := os.Remove(repo.file("alpha.yaml")); err != nil {
		t.Fatal(err)
	}
	repo.server.models["alpha"]["slug"] = "../escape"
	expectText(t, repo.run(1, "export"), "can't be used as a file name")
	if _, err := os.Stat(filepath.Join(repo.path, "routing", "escape.yaml")); !os.IsNotExist(err) {
		t.Fatalf("export left the folder: %v", err)
	}
}

func TestVirtualModelsOnServersWithoutVersionCheck(t *testing.T) {
	repo := newRoutingRepo(t, "alpha")
	repo.server.legacy = true
	repo.run(0, "export")
	base := repo.commit()
	repo.replace("alpha.yaml", "vendor/large", "vendor/small")

	expectText(t, repo.run(0, "check", "--base", base), "can't refuse a save", "doesn't report missing model comparisons")
	repo.server.editBeforeRead = "alpha"
	repo.run(3, "apply", "--base", base)
	repo.expectWrites()
}

func TestVirtualModelsJSONKeepsDiagnosticsOnStderr(t *testing.T) {
	repo, base := exportedRoutingRepo(t, "alpha")
	repo.replace("alpha.yaml", "vendor/large", "vendor/small")
	repo.server.failWrites["alpha"] = 500

	stdout, stderr := repo.runWithStderr(1, "apply", "--format", "json", "--base", base)
	result := map[string]any{}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	if result["exit_code"] != float64(1) || strings.Contains(stdout, "may have been saved") || !strings.Contains(stderr, "Using the instance") {
		t.Fatalf("stdout:\n%s\nstderr:\n%s", stdout, stderr)
	}
}

func TestVirtualModelsWarnsAboutAmbiguousSave(t *testing.T) {
	repo, base := exportedRoutingRepo(t, "alpha")
	repo.replace("alpha.yaml", "vendor/large", "vendor/small")
	repo.server.failWrites["alpha"] = 502

	expectText(t, repo.run(1, "apply", "--base", base), "It may have been saved anyway")
}

func TestVirtualModelsRedactsRejectedKey(t *testing.T) {
	repo, _ := exportedRoutingRepo(t, "alpha")
	t.Setenv("METORIAL_API_KEY", "metorial_sk_other_key")
	if output := repo.run(1, "check"); strings.Contains(output, "metorial_sk_") {
		t.Fatalf("the output contains the key:\n%s", output)
	}
}

func TestVirtualModelsShowsFailedHostWithoutCredentials(t *testing.T) {
	repo, _ := exportedRoutingRepo(t, "alpha")
	expectText(t, repo.run(1, "check", "--api-host", "http://127.0.0.1:1"), "127.0.0.1:1")
	for _, host := range []string{"http://%s@127.0.0.1:1/v1", "http://%s@127.0.0.1:port", "http://%s@"} {
		for _, secret := range []string{"someone:hunter2", "hunter2"} {
			output := repo.run(1, "check", "--api-host", fmt.Sprintf(host, secret))
			if strings.Contains(output, "hunter2") || strings.Contains(output, "someone") {
				t.Fatalf("the output contains the sign-in from the address:\n%s", output)
			}
		}
	}
}

func TestVirtualModelsRequiresYAMLFiles(t *testing.T) {
	repo := newRoutingRepo(t)
	repo.write("README.md", "Routing rules")
	expectText(t, repo.run(1, "check"), "has no .yaml files")
	repo.write("alpha.yml", "")
	expectText(t, repo.run(1, "check"), "alpha.yml must end in .yaml")
}

func TestVirtualModelsChecksInstanceKeyAgainstSelectedInstance(t *testing.T) {
	repo, base := exportedRoutingRepo(t, "alpha")
	repo.replace("alpha.yaml", "vendor/large", "vendor/small")

	expectText(t, repo.run(1, "apply", "--instance", "ins_staging", "--base", base), "Unknown instance")
	t.Setenv("METORIAL_INSTANCE_ID", "ins_staging")
	expectText(t, repo.run(1, "apply", "--base", base), "Unknown instance")
	repo.expectWrites()

	expectText(t, repo.run(0, "apply", "--instance", routingInstance, "--base", base), "Using "+routingInstance)
	repo.expectWrites("PATCH alpha")
}

func TestVirtualModelsRejectsInvalidFormatBeforeRequest(t *testing.T) {
	for _, command := range []string{"check", "apply", "export"} {
		t.Run(command, func(t *testing.T) {
			repo := newRoutingRepo(t, "alpha")
			repo.write("beta.yaml", "slug: beta\nname: Beta\ndefinition: {rules: [], default: {models: [{model: vendor/small}]}}\n")

			expectText(t, repo.run(1, command, "--format", "jsn"), "invalid format", "jsn")
			if repo.server.requests != 0 {
				t.Fatalf("invalid format sent %d requests", repo.server.requests)
			}
		})
	}
}

func TestVirtualModelsRejectsExplicitlyBlankBase(t *testing.T) {
	repo := newRoutingRepo(t)
	repo.write("alpha.yaml", "slug: alpha\nname: Alpha\ndefinition: {rules: [], default: {models: [{model: vendor/small}]}}\n")

	for _, command := range []string{"check", "apply"} {
		for _, base := range []string{"", " \t"} {
			expectText(t, repo.run(1, command, "--base", base), "--base")
		}
	}
	if repo.server.requests != 0 {
		t.Fatalf("blank base sent %d requests", repo.server.requests)
	}

	repo.run(0, "apply")
	repo.expectWrites("POST alpha")
}

func TestVirtualModelsChecksCreatesAfterFolderRename(t *testing.T) {
	repo, base := exportedRoutingRepo(t, "alpha", "beta")
	renamed := filepath.Join(repo.path, "new-routing")
	if err := os.Rename(repo.folder, renamed); err != nil {
		t.Fatal(err)
	}
	repo.folder = renamed
	delete(repo.server.models, "alpha")

	for _, command := range []string{"check", "apply"} {
		expectText(t, repo.run(3, command, "--base", base), "alpha.yaml: create", "no virtual model files", "--overwrite alpha", "1 unchanged")
	}
	repo.expectWrites()
	repo.run(0, "apply", "--base", base, "--overwrite", "alpha")
	repo.expectWrites("POST alpha")
}

func TestVirtualModelsWarnsWhenCreatingRoutesWithoutScores(t *testing.T) {
	for _, test := range []struct {
		name, rule, fallback, route string
	}{
		{"zero minimum quality", "optimization: {min_quality: 0}", "", "rule short"},
		{"highest quality", "", "optimization: {priority: highest_quality}", "default"},
	} {
		t.Run(test.name, func(t *testing.T) {
			repo := newRoutingRepo(t)
			repo.server.optimization = true
			repo.write("alpha.yaml", fmt.Sprintf(`slug: alpha
name: Alpha
definition:
  rules:
    - id: short
      when: "request.input_tokens < 100"
      models: [{model: vendor/small}]
      %s
  default:
    models: [{model: vendor/large}]
    %s
`, test.rule, test.fallback))

			expectText(t, repo.run(0, "check"), "alpha.yaml: create", "note: "+test.route+":", "no comparison scores",
				"Apply the route without min_quality or highest_quality",
				"Add the quality settings to an unpublished dashboard draft before opening Compare Models",
				"Approve Comparison, then apply the same settings from Git")
			stdout, stderr := repo.runWithStderr(0, "apply")
			expectText(t, stdout, "alpha.yaml: create, saved")
			expectText(t, stderr, "alpha.yaml: note: "+test.route+":", "no comparison scores", "alpha.yaml: saved")
			if strings.Index(stderr, "no comparison scores") > strings.Index(stderr, "alpha.yaml: saved") {
				t.Fatalf("warning came after the save: %s", stderr)
			}
			repo.expectWrites("POST alpha")
			if output := repo.run(0, "check"); strings.Contains(output, "comparison") {
				t.Fatalf("unexpected warning after creation:\n%s", output)
			}
		})
	}
}

func TestVirtualModelsWarnsAboutAlreadyLiveVirtualTarget(t *testing.T) {
	repo := newRoutingRepo(t, "alias", "beta")
	repo.server.put("zeta", "Alias")
	repo.run(0, "export")
	base := repo.commit()
	repo.replace("beta.yaml", "vendor/large", "vendor/small")

	expectText(t, repo.run(0, "apply", "--base", base), "zeta.yaml: unchanged", "note:", "rules.0.models.0.model: alias is a virtual model")
	repo.expectWrites("PATCH beta")

	repo.replace("zeta.yaml", "name: zeta", "name: Edited")
	expectText(t, repo.run(1, "apply", "--base", base), "zeta.yaml: update", "error: rules.0.models.0.model: alias is a virtual model")
	repo.expectWrites("PATCH beta")
}

func TestVirtualModelsShowsPositionOfNewRule(t *testing.T) {
	repo, base := exportedRoutingRepo(t, "alpha")
	original := repo.read("alpha.yaml")
	catchall := "    - id: catchall\n      when: \"true\"\n      models: [{model: vendor/small}]\n"
	for _, test := range []struct{ before, order string }{
		{"    - id: short", "catchall, short"},
		{"  default:", "short, catchall"},
	} {
		repo.write("alpha.yaml", original)
		repo.replace("alpha.yaml", test.before, catchall+test.before)
		expectText(t, repo.run(0, "check", "--base", base), "definition.rules, order: short -> "+test.order)
	}
}

func TestVirtualModelsInvalidActionMatchesJSON(t *testing.T) {
	repo := newRoutingRepo(t)
	repo.write("alpha.yaml", "slug: alpha\n")
	expectText(t, repo.run(1, "check"), "alpha.yaml: invalid")

	stdout, _ := repo.runWithStderr(1, "check", "--format", "json")
	var result struct {
		Models []struct{ Action string }
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Models) != 1 || result.Models[0].Action != "invalid" {
		t.Fatalf("unexpected action in %s", stdout)
	}
}
