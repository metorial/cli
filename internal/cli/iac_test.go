package cli

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/metorial/cli/internal/app"
	"github.com/metorial/cli/internal/iactool"
	"github.com/metorial/cli/internal/terminal"
)

const portalConfig = `version: 1
variables:
  token: { secret: true }
  name: { default: Acme }
resources:
  portal:
    main: { name: 'Portal ${var.name}' }
  provider_auth_credentials:
    github:
      provider_id: github
      auth_method: oauth
      client_id: a
      client_secret: ${var.token}
      scopes: []
`

// The fake writes down how it was called and creates what the real one would.
const fakeTerraform = `#!/bin/sh
if [ "$1" = version ]; then exit 0; fi
echo "$(basename "$0") $*" >> "$FAKE_LOG"
echo "key=$METORIAL_API_KEY host=$METORIAL_API_HOST instance=$METORIAL_INSTANCE_ID token=$TF_VAR_token name=$TF_VAR_name config=$TF_CLI_CONFIG_FILE" >> "$FAKE_LOG.env"
case "$1" in
init)
  mkdir -p .terraform
  if [ -n "$FAKE_INIT_OUTPUT" ]; then echo "$FAKE_INIT_OUTPUT" >&2; exit 1; fi
  echo "init output" ;;
apply)
  echo "Enter a value: "
  echo '{}' > ../metorial.tfstate ;;
esac
if [ -n "$FAKE_ERROR" ] && [ "$1" != init ]; then printf '%s' "$FAKE_ERROR" >&2; exit 3; fi
exit 0
`

type iacProject struct {
	t      *testing.T
	folder string
	bin    string
	log    string
}

func newIacProject(t *testing.T, binaries ...string) *iacProject {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake is a shell script")
	}
	folder, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := &iacProject{t: t, folder: folder, bin: t.TempDir(), log: filepath.Join(t.TempDir(), "log")}
	for _, name := range binaries {
		p.install(name, fakeTerraform)
	}

	for _, name := range []string{"METORIAL_TOKEN", "METORIAL_INSTANCE_ID", "METORIAL_API_HOST", "METORIAL_IAC_BIN", "TF_CLI_CONFIG_FILE", "TF_DATA_DIR", "TF_VAR_token", "TF_VAR_name", "FAKE_INIT_OUTPUT", "FAKE_ERROR"} {
		t.Setenv(name, "")
		_ = os.Unsetenv(name)
	}
	t.Setenv("METORIAL_SKIP_UPDATE_CHECK", "1")
	t.Setenv("HOME", t.TempDir())
	// A file where the provider's folder would be, so that no test downloads it.
	tools := filepath.Join(os.Getenv("HOME"), ".metorial", "cli", "tools")
	if err := errors.Join(os.MkdirAll(tools, 0o755), os.WriteFile(filepath.Join(tools, "provider"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("METORIAL_API_KEY", "metorial_sk_test")
	t.Setenv("METORIAL_VAR_token", "s3cret-value")
	t.Setenv("FAKE_LOG", p.log)
	t.Setenv("PATH", p.bin+":/usr/bin:/bin")
	t.Chdir(folder)
	p.write("metorial.yaml", portalConfig)
	return p
}

func (p *iacProject) install(name, script string) string {
	p.t.Helper()
	path := filepath.Join(p.bin, name)
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		p.t.Fatal(err)
	}
	return path
}

func (p *iacProject) write(name, content string) {
	p.t.Helper()
	if err := os.WriteFile(filepath.Join(p.folder, name), []byte(content), 0o644); err != nil {
		p.t.Fatal(err)
	}
}

func (p *iacProject) read(path string) string {
	p.t.Helper()
	if !filepath.IsAbs(path) {
		path = filepath.Join(p.folder, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		p.t.Fatal(err)
	}
	return string(data)
}

func (p *iacProject) run(code int, args ...string) (string, string) {
	p.t.Helper()
	var stdout, stderr bytes.Buffer
	application := app.NewWithIO(strings.NewReader(""), &stdout, &stderr, terminal.Features{}, terminal.Features{})
	if got := RunAdminArgs(application, append([]string{"iac"}, args...)); got != code {
		p.t.Fatalf("iac %v: exit code %d, want %d\n%s%s", args, got, code, stdout.String(), stderr.String())
	}
	return stdout.String(), stderr.String()
}

func (p *iacProject) calls() string {
	p.t.Helper()
	calls := p.read(p.log)
	if err := os.Remove(p.log); err != nil {
		p.t.Fatal(err)
	}
	return calls
}

func wantText(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("%q is missing in:\n%s", part, text)
		}
	}
}

func TestIacRuns(t *testing.T) {
	p := newIacProject(t, "tofu", "terraform")

	stdout, stderr := p.run(0, "plan", "--", "-out=a.tfplan", "-lock=false")
	if got := p.calls(); got != "tofu init -input=false -no-color\ntofu plan -no-color -out=a.tfplan -lock=false\n" {
		t.Fatalf("got calls:\n%s", got)
	}
	if strings.Contains(stdout+stderr, "init output") {
		t.Error("the output of a working init was shown")
	}
	wantText(t, p.read(".metorial/main.tf.json"), `"metorial_portal"`, `"path": "../metorial.tfstate"`)
	wantText(t, p.read(".metorial/.gitignore"), "main.tf.json\n", ".terraform/\n")
	wantText(t, p.read(p.log+".env"), "key=metorial_sk_test host= instance= token=s3cret-value name= ")

	stdout, stderr = p.run(0, "apply")
	if got := p.calls(); got != "tofu apply -no-color\n" {
		t.Fatalf("init ran again:\n%s", got)
	}
	wantText(t, stdout, "Enter a value: ")
	wantText(t, stderr, "The state is in "+filepath.Join(p.folder, "metorial.tfstate"), "backend:")

	if _, stderr = p.run(0, "apply"); strings.Contains(stderr, "The state is in") {
		t.Error("only the first apply explains the state")
	}
	p.calls()
	p.run(0, "destroy")
	if got := p.calls(); got != "tofu destroy -no-color\n" {
		t.Fatalf("got calls:\n%s", got)
	}
}

func TestIacSecretsStayOutOfFiles(t *testing.T) {
	p := newIacProject(t, "tofu")
	p.run(0, "plan")
	p.run(0, "apply")
	p.run(0, "synth", "--out", "main.tf.json")
	err := filepath.WalkDir(p.folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		if content := p.read(path); strings.Contains(content, "s3cret-value") || strings.Contains(content, "metorial_sk_test") {
			t.Errorf("%s has a secret:\n%s", path, content)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestIacVariables(t *testing.T) {
	p := newIacProject(t, "tofu")
	t.Setenv("METORIAL_VAR_name", "Other")
	p.run(0, "plan")
	wantText(t, p.read(p.log+".env"), "name=Other")
	p.calls()

	t.Setenv("METORIAL_VAR_token", "")
	_, stderr := p.run(1, "plan")
	wantText(t, stderr, "have no value", "METORIAL_VAR_token")
	if _, err := os.Stat(p.log); err == nil {
		t.Error("it ran without the variable")
	}
	p.run(0, "plan", "--", "-var-file=../a.tfvars")
	t.Setenv("TF_VAR_token", "from Terraform")
	p.run(0, "plan")
}

func TestIacBinary(t *testing.T) {
	p := newIacProject(t)
	tools := filepath.Join(os.Getenv("HOME"), ".metorial", "cli", "tools")
	openTofu := filepath.Join(tools, "opentofu")
	if err := os.WriteFile(openTofu, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, stderr := p.run(1, "plan")
	wantText(t, stderr, "can't create "+openTofu, "Install OpenTofu", "METORIAL_IAC_BIN")

	p.install("terraform", fakeTerraform)
	p.run(0, "plan")
	wantText(t, p.calls(), "terraform init", "terraform plan")

	installer, err := iactool.New(io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	downloaded := filepath.Join(openTofu, installer.Pins.OpenTofu.Version, "tofu")
	if err := errors.Join(
		os.Remove(openTofu),
		os.MkdirAll(filepath.Dir(downloaded), 0o755),
		os.WriteFile(downloaded, []byte(fakeTerraform), 0o755),
	); err != nil {
		t.Fatal(err)
	}
	p.run(0, "plan")
	wantText(t, p.calls(), "tofu init", "tofu plan")
	if err := os.RemoveAll(openTofu); err != nil {
		t.Fatal(err)
	}

	p.install("tofu", fakeTerraform)
	p.run(0, "plan")
	wantText(t, p.calls(), "tofu init", "tofu plan")

	t.Setenv("METORIAL_IAC_BIN", p.install("custom", fakeTerraform))
	p.run(0, "plan")
	wantText(t, p.calls(), "custom init", "custom plan")

	t.Setenv("METORIAL_IAC_BIN", "nothing-here")
	_, stderr = p.run(1, "plan")
	wantText(t, stderr, "can't run nothing-here from METORIAL_IAC_BIN")
}

func TestIacInit(t *testing.T) {
	p := newIacProject(t, "tofu")
	p.run(0, "plan")
	p.calls()

	p.write("metorial.yaml", portalConfig+"backend:\n  s3: { bucket: a, key: b }\n")
	_, stderr := p.run(0, "plan")
	wantText(t, stderr, "The backend has changed.")
	wantText(t, p.calls(), "tofu init -migrate-state -no-color\n")

	if err := os.RemoveAll(filepath.Join(p.folder, ".metorial")); err != nil {
		t.Fatal(err)
	}
	p.write("metorial.tfstate", "{}")
	_, stderr = p.run(0, "plan")
	wantText(t, stderr, "metorial.tfstate isn't used", "state push")
	wantText(t, p.calls(), "tofu init -input=false")

	p.write(".metorial/.terraform.lock.hcl", "changed")
	p.run(0, "plan")
	wantText(t, p.calls(), "tofu init -input=false")

	p.write(".metorial/.terraform.lock.hcl", "again")
	t.Setenv("FAKE_INIT_OUTPUT", "Error: no network")
	_, stderr = p.run(1, "plan")
	wantText(t, stderr, "Error: no network")
	if got := p.calls(); strings.Contains(got, "plan") {
		t.Fatalf("it went on after a failed init:\n%s", got)
	}

	t.Setenv("TF_CLI_CONFIG_FILE", "dev.tfrc")
	t.Setenv("FAKE_INIT_OUTPUT", "Warning: Provider development overrides are in effect\n - metorial/metorial in /tmp/x\nError: Failed to query available provider packages")
	p.run(0, "plan")
	wantText(t, p.calls(), "tofu init", "tofu plan")
	wantText(t, p.read(p.log+".env"), "config="+filepath.Join(p.folder, "dev.tfrc"))
}

func TestIacErrorsUseTheNamesOfTheConfig(t *testing.T) {
	p := newIacProject(t, "tofu")
	t.Setenv("FAKE_ERROR", "Error: exists\n\n  with metorial_portal.main,\n  on main.tf.json line 3, in resource.metorial_portal.main:\n\n  terraform import metorial_portal.<name> por_1\n\nor with OpenTofu:\n\n  tofu import metorial_portal.<name> por_1")
	_, stderr := p.run(3, "plan")
	wantText(t, stderr, "with portal.main,", "in portal.main:", "imports: { portal.<name>: por_1 }")
	if strings.Contains(stderr, "metorial_") || strings.Contains(stderr, "ofu import") {
		t.Errorf("Terraform's names are left in:\n%s", stderr)
	}
}

func TestIacCredentials(t *testing.T) {
	p := newIacProject(t, "tofu")
	p.run(0, "--api-key", "metorial_sk_flag", "--api-host", "https://metorial.acme.com/v1", "--instance", "ins_1", "plan")
	wantText(t, p.read(p.log+".env"), "key=metorial_sk_flag host=https://metorial.acme.com/v1 instance=ins_1")

	t.Setenv("METORIAL_API_KEY", "")
	_, stderr := p.run(1, "plan")
	wantText(t, stderr, "Authentication Required")
	p.run(0, "synth")
}

func TestIacConfigFiles(t *testing.T) {
	p := newIacProject(t, "tofu")
	_, stderr := p.run(1, "plan", "metorial.yaml")
	wantText(t, stderr, "--file")

	p.write("metorial.json", `{"version":1}`)
	_, stderr = p.run(1, "plan")
	wantText(t, stderr, "metorial.yaml and metorial.json", "--file")

	p.write("production.yaml", "version: 1\n")
	p.run(0, "plan", "--file", "production.yaml")
	wantText(t, p.read(".metorial/production/main.tf.json"), `"path": "../../production.tfstate"`)

	p.write("broken.yaml", "version: 1\nresources:\n  portal:\n    main: { nam: a }\n")
	p.calls()
	_, stderr = p.run(1, "plan", "-f", "broken.yaml")
	wantText(t, stderr, "2 problems", "broken.yaml:4:13: portal.main: unknown attribute nam. Did you mean name?")
	if _, err := os.Stat(p.log); err == nil {
		t.Error("it ran with a broken config")
	}

	_, stderr = p.run(1, "plan", "-f", "missing.yaml")
	wantText(t, stderr, "can't open the config")
	_, stderr = p.run(1, "plan", "-f", ".metorial/production/main.tf.json")
	wantText(t, stderr, "not a Metorial config")

	for _, name := range []string{"metorial.yaml", "metorial.json"} {
		if err := os.Remove(filepath.Join(p.folder, name)); err != nil {
			t.Fatal(err)
		}
	}
	_, stderr = p.run(1, "plan")
	wantText(t, stderr, "there is no metorial.yaml")
}

func TestIacSynth(t *testing.T) {
	p := newIacProject(t)
	p.write("metorial.yaml", "version: 1\nresources:\n  custom_provider:\n    a:\n      name: a\n      function: { runtime: { identifier: nodejs, version: 24.x }, env: {}, source_dir: ./fn }\n")
	stdout, _ := p.run(0, "synth")
	wantText(t, stdout, `"source_dir": "fn"`)
	if strings.Contains(stdout, "backend") {
		t.Error("synth added a backend")
	}

	if err := os.Mkdir(filepath.Join(p.folder, "infra"), 0o755); err != nil {
		t.Fatal(err)
	}
	p.run(0, "synth", "--out", "infra/main.tf.json")
	wantText(t, p.read("infra/main.tf.json"), `"source_dir": "../fn"`)
	_, stderr := p.run(1, "synth", "--out", "metorial.json")
	wantText(t, stderr, "must end in .tf.json")
}

func TestIacTypeScript(t *testing.T) {
	p := newIacProject(t, "tofu")
	if err := os.Rename(filepath.Join(p.folder, "metorial.yaml"), filepath.Join(p.folder, "metorial.config.ts")); err != nil {
		t.Fatal(err)
	}
	_, stderr := p.run(1, "plan")
	wantText(t, stderr, "Node.js")

	p.install("npx", "#!/bin/sh\necho \"npx $*\" >> \"$FAKE_LOG\"\n"+`echo '{"version":1,"resources":{"portal":{"main":{"name":"From TypeScript"}}}}'`)
	p.run(0, "plan")
	wantText(t, p.calls(), "npx --no @metorial/iac synth "+filepath.Join(p.folder, "metorial.config.ts"), "tofu plan")
	wantText(t, p.read(".metorial/main.tf.json"), "From TypeScript", "../metorial.tfstate")

	p.install("npx", "#!/bin/sh\necho oops\n")
	_, stderr = p.run(1, "plan")
	wantText(t, stderr, "metorial.config.ts: its output is not a config")
	p.install("npx", "#!/bin/sh\necho 'type error' >&2\nexit 1\n")
	_, stderr = p.run(1, "plan")
	wantText(t, stderr, "type error", "@metorial/iac")
}

// Changes of the generated spec have to keep a real config working up to the missing provider.
func TestIacWithRealBinaries(t *testing.T) {
	for _, name := range []string{"tofu", "terraform"} {
		t.Run(name, func(t *testing.T) {
			path, err := exec.LookPath(name)
			if err != nil {
				t.Skip(name + " is not installed")
			}
			p := newIacProject(t)
			t.Setenv("CHECKPOINT_DISABLE", "1")
			p.run(0, "synth", "--out", "main.tf.json")
			command := exec.Command(path, "validate", "-json")
			command.Dir = p.folder
			output, _ := command.Output()
			wantText(t, string(output), `"error_count": 1`, "Missing required provider")
		})
	}
}
