package iac

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/metorial/cli/internal/commandutil"
	"github.com/metorial/cli/internal/config"
	"github.com/metorial/cli/internal/iac"
	"github.com/metorial/cli/internal/iactool"
	"github.com/metorial/cli/internal/terminal"
	"github.com/spf13/cobra"
)

const (
	envBinary         = "METORIAL_IAC_BIN"
	variablePrefix    = "METORIAL_VAR_"
	tfVariablePrefix  = "TF_VAR_"
	initMarkerName    = "metorial-init.json"
	minTokenLifetime  = 15 * time.Minute
	overridesInEffect = "Provider development overrides are in effect"
	installHint       = `Install OpenTofu 1.11 or newer yourself, see https://opentofu.org/docs/intro/install/
If it isn't in your PATH, set ` + envBinary + ` to where it is.`
)

// Lock files belong into Git, so they aren't listed.
const gitignore = `main.tf.json
.terraform/
*.tfplan
crash.log
`

type runner struct {
	project *project
	result  *iac.Result
	binary  string
	tools   *iactool.Installer
	env     []string
	noColor bool
	stdin   io.Reader
	stdout  io.Writer
	stderr  io.Writer
}

func (p *project) run(ctx context.Context, commandContext commandutil.Context, command *cobra.Command, action string, extra []string) error {
	stderr := command.ErrOrStderr()
	statePath, err := filepath.Rel(p.workFolder, p.statePath)
	if err != nil {
		return err
	}
	result, err := p.translate(ctx, stderr, p.workFolder, statePath)
	if err != nil {
		return err
	}
	variables, err := variableEnv(result.Variables, extra)
	if err != nil {
		return err
	}
	credentials, err := credentialEnv(commandContext)
	if err != nil {
		return err
	}
	tools, err := iactool.New(stderr)
	if err != nil {
		return err
	}
	binary, err := findBinary(ctx, tools)
	if err != nil {
		return err
	}
	if err := p.write(result); err != nil {
		return err
	}

	r := &runner{
		project: p,
		result:  result,
		binary:  binary,
		tools:   tools,
		env:     slices.Concat(os.Environ(), configFileEnv(), variables, credentials),
		noColor: !commandContext.App.StdoutFeatures().HasColor,
		stdin:   commandContext.App.Stdin,
		stdout:  command.OutOrStdout(),
		stderr:  stderr,
	}
	if err := r.init(ctx); err != nil {
		return err
	}

	_, before := os.Stat(p.statePath)
	args := []string{action}
	if r.noColor {
		args = append(args, "-no-color")
	}
	err = r.execute(ctx, append(args, extra...))
	if _, after := os.Stat(p.statePath); result.LocalState && before != nil && after == nil {
		_, _ = fmt.Fprintf(stderr, `
The state is in %s
It says which things this config manages, and it can have secrets in it. Keep it,
but not in Git. To share it with your team or CI, add a backend to the config:

  backend:
    s3: { bucket: my-state, key: metorial.tfstate, region: us-east-1 }
`, p.statePath)
	}
	return err
}

func (p *project) write(result *iac.Result) error {
	if err := os.MkdirAll(p.workFolder, 0o700); err != nil {
		return fmt.Errorf("metorial: can't create %s: %w", p.workFolder, err)
	}
	ignore := filepath.Join(p.folder, ".metorial", ".gitignore")
	if _, err := os.Stat(ignore); errors.Is(err, os.ErrNotExist) {
		if err := os.WriteFile(ignore, []byte(gitignore), 0o644); err != nil {
			return fmt.Errorf("metorial: can't write %s: %w", ignore, err)
		}
	}
	if err := os.WriteFile(filepath.Join(p.workFolder, "main.tf.json"), result.JSON, 0o600); err != nil {
		return fmt.Errorf("metorial: can't write the Terraform config: %w", err)
	}
	return nil
}

func findBinary(ctx context.Context, tools *iactool.Installer) (string, error) {
	if name := strings.TrimSpace(os.Getenv(envBinary)); name != "" {
		path, err := exec.LookPath(name)
		if err != nil {
			return "", fmt.Errorf("metorial: can't run %s from %s: %w", name, envBinary, err)
		}
		return filepath.Abs(path)
	}
	if path, err := exec.LookPath("tofu"); err == nil {
		return filepath.Abs(path)
	}
	// Once it was downloaded it stays in use, even if somebody installs terraform later. Terraform may
	// not be able to read a state that OpenTofu wrote.
	if !tools.HasOpenTofu() {
		if path, err := exec.LookPath("terraform"); err == nil {
			return filepath.Abs(path)
		}
	}
	if !tools.CanInstallOpenTofu() {
		return "", fmt.Errorf("metorial: OpenTofu can't be downloaded for this system. %s", installHint)
	}
	path, err := tools.OpenTofu(ctx)
	if err != nil {
		return "", fmt.Errorf("%w\n%s", err, installHint)
	}
	return path, nil
}

func variableEnv(variables []iac.Variable, extra []string) ([]string, error) {
	fromOptions := slices.ContainsFunc(extra, func(arg string) bool {
		return strings.HasPrefix(arg, "-var") || strings.HasPrefix(arg, "--var")
	})

	var env, missing []string
	for _, variable := range variables {
		value, ok := os.LookupEnv(variablePrefix + variable.Name)
		// CI systems set a secret that doesn't exist to an empty text.
		if ok && (value != "" || !variable.Secret) {
			env = append(env, tfVariablePrefix+variable.Name+"="+value)
			continue
		}
		if _, ok := os.LookupEnv(tfVariablePrefix + variable.Name); !ok && !variable.HasDefault && !fromOptions {
			missing = append(missing, variablePrefix+variable.Name)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("metorial: these variables of the config have no value. Set them in the environment:\n%s", strings.Join(missing, "\n"))
	}
	return env, nil
}

func credentialEnv(ctx commandutil.Context) ([]string, error) {
	runtime, err := ctx.ResolveRuntime()
	if err != nil {
		return nil, err
	}
	if err := runtime.RequireAPIKey(); err != nil {
		return nil, err
	}
	// The provider can't refresh the token of a profile, so it gets one that lasts for a while.
	if runtime.Refresh != nil && runtime.Profile != nil && runtime.Profile.Expired(time.Now().Add(minTokenLifetime)) {
		if runtime, err = runtime.Refresh(true); err != nil {
			return nil, err
		}
	}

	env := []string{config.EnvAPIKey + "=" + runtime.APIKey}
	// Nobody chose the default host. Left out, the provider takes the one that is part of the key.
	isDefault := ctx.Options.APIHost == "" && config.Address(runtime.APIHostURL) == config.DefaultScheme+"://"+config.DefaultAPIHost
	if !isDefault || runtime.Refresh != nil {
		env = append(env, config.EnvAPIHost+"="+runtime.APIHost)
	}
	if runtime.InstanceID != "" {
		env = append(env, config.EnvInstanceID+"="+runtime.InstanceID)
	}
	return env, nil
}

// configFileEnv keeps a relative path valid in the folder that Terraform runs in.
func configFileEnv() []string {
	name := "TF_CLI_CONFIG_FILE"
	path := os.Getenv(name)
	if path == "" || filepath.IsAbs(path) {
		return nil
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil
	}
	return []string{name + "=" + absolute}
}

// initMarker remembers what the last init was for. It is in Terraform's own data folder, so
// deleting that folder leads to a new init.
type initMarker struct {
	Binary    string `json:"binary"`
	Terraform string `json:"terraform"`
	Backend   string `json:"backend"`
	Lock      string `json:"lock"`
	Provider  string `json:"provider,omitempty"`
}

func (r *runner) marker() initMarker {
	lock, _ := os.ReadFile(filepath.Join(r.project.workFolder, ".terraform.lock.hcl"))
	return initMarker{
		Binary:    r.binary,
		Terraform: string(r.result.Terraform),
		Backend:   string(r.result.Backend),
		Lock:      string(lock),
		Provider:  r.tools.ProviderVersion(),
	}
}

func (r *runner) markerPath() string {
	folder := os.Getenv("TF_DATA_DIR")
	if folder == "" {
		folder = ".terraform"
	}
	if !filepath.IsAbs(folder) {
		folder = filepath.Join(r.project.workFolder, folder)
	}
	return filepath.Join(folder, initMarkerName)
}

func (r *runner) init(ctx context.Context) error {
	var last *initMarker
	if data, err := os.ReadFile(r.markerPath()); err == nil {
		last = &initMarker{}
		if json.Unmarshal(data, last) != nil {
			last = nil
		}
	}
	if last != nil && *last == r.marker() {
		return nil
	}

	fromFolder := r.prepareProvider(ctx)
	if last != nil && last.Backend != string(r.result.Backend) {
		// Terraform asks before it copies the state, so this one talks to the user.
		_, _ = fmt.Fprintln(r.stderr, "The backend has changed.")
		args := append([]string{"init", "-migrate-state"}, fromFolder...)
		if r.noColor {
			args = append(args, "-no-color")
		}
		if err := r.execute(ctx, args); err != nil {
			return err
		}
	} else {
		if _, err := os.Stat(r.project.statePath); err == nil && last == nil && !r.result.LocalState {
			_, _ = fmt.Fprintf(r.stderr, "%s isn't used, because the config has a backend. If the backend is new, run this in %s:\n  %s init && %s state push %s\n",
				r.project.statePath, r.project.workFolder, r.binary, r.binary, r.project.statePath)
		}
		_, _ = fmt.Fprintf(r.stderr, "Preparing %s...\n", filepath.Base(r.binary))

		var output bytes.Buffer
		command := r.command(ctx, append([]string{"init", "-input=false", "-no-color"}, fromFolder...))
		command.Stdout, command.Stderr = &output, &output
		err := r.wait(command)
		// The provider under development may not be in the registry. By then the backend is ready, and
		// the installed providers aren't used, so nothing is missing.
		overridden := strings.Contains(output.String(), overridesInEffect) && strings.Contains(output.String(), "- metorial/metorial in ")
		if overridden && (err == nil || strings.Contains(output.String(), "Failed to query available provider packages")) {
			return nil
		}
		if err != nil {
			_, _ = io.WriteString(r.stderr, r.translateNames(output.String()))
			return exitError(err)
		}
	}

	data, err := json.Marshal(r.marker())
	if err != nil {
		return err
	}
	if err := os.WriteFile(r.markerPath(), data, 0o600); err != nil {
		return fmt.Errorf("metorial: can't write %s: %w", r.markerPath(), err)
	}
	return nil
}

// prepareProvider returns the options for an init with the provider this CLI comes with. Without one,
// or if it can't be downloaded, init looks in the registry, or where the user's own settings say.
func (r *runner) prepareProvider(ctx context.Context) []string {
	if !r.tools.HasProvider() {
		return nil
	}
	version, err := r.command(ctx, []string{"version"}).Output()
	if err != nil {
		return nil
	}
	isOpenTofu := bytes.HasPrefix(version, []byte("OpenTofu"))
	folder, err := r.tools.Provider(ctx, isOpenTofu)
	if err == nil {
		err = r.tools.LockProvider(filepath.Join(r.project.workFolder, ".terraform.lock.hcl"), isOpenTofu)
	}
	if err != nil {
		_, _ = fmt.Fprintf(r.stderr, "%v\nTrying the registry instead.\n", err)
		return nil
	}
	return []string{"-plugin-dir=" + folder}
}

func (r *runner) command(ctx context.Context, args []string) *exec.Cmd {
	command := exec.CommandContext(ctx, r.binary, args...)
	command.Dir = r.project.workFolder
	command.Env = r.env
	return command
}

// execute leaves stdin and stdout alone, so plans and questions look like always.
func (r *runner) execute(ctx context.Context, args []string) error {
	errorOutput := &lineWriter{writer: r.stderr, translate: r.translateNames}
	command := r.command(ctx, args)
	command.Stdin, command.Stdout, command.Stderr = r.stdin, r.stdout, errorOutput
	err := r.wait(command)
	errorOutput.flush()
	return exitError(err)
}

// wait lets the command finish after a Ctrl-C, so that it can save its state. In a terminal it got
// the signal already, and a second one would make it stop at once.
func (r *runner) wait(command *exec.Cmd) error {
	stdin, isFile := r.stdin.(*os.File)
	inTerminal := isFile && terminal.Detect(stdin).IsTTY

	signals := make(chan os.Signal, 4)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)

	if err := command.Start(); err != nil {
		return err
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case received := <-signals:
				if received != os.Interrupt || !inTerminal {
					_ = command.Process.Signal(received)
				}
			case <-done:
				return
			}
		}
	}()
	return command.Wait()
}

func exitError(err error) error {
	exit := &exec.ExitError{}
	if errors.As(err, &exit) {
		// A command that was stopped by a signal has no code of its own.
		return &commandutil.ExitCodeError{Code: max(exit.ExitCode(), 1)}
	}
	if err != nil {
		return fmt.Errorf("metorial: can't run OpenTofu or Terraform: %w", err)
	}
	return nil
}

var (
	importPattern     = regexp.MustCompile(`terraform import (?:metorial_)?(\S+) (\S+)`)
	tofuImportPattern = regexp.MustCompile(`or with OpenTofu:|tofu import \S+ \S+`)
)

// translateNames shows Terraform's names the way the config has them. The import commands of the
// provider become the setting in the config, as the commands don't know its names.
func (r *runner) translateNames(text string) string {
	text = r.result.ConfigNames(text)
	text = importPattern.ReplaceAllString(text, "imports: { $1: $2 }")
	return tofuImportPattern.ReplaceAllString(text, "")
}

// lineWriter waits for whole lines, because a name can be split between two writes.
type lineWriter struct {
	writer    io.Writer
	translate func(string) string
	rest      []byte
}

func (w *lineWriter) Write(data []byte) (int, error) {
	w.rest = append(w.rest, data...)
	end := bytes.LastIndexByte(w.rest, '\n') + 1
	if end == 0 {
		return len(data), nil
	}
	_, err := io.WriteString(w.writer, w.translate(string(w.rest[:end])))
	w.rest = append([]byte(nil), w.rest[end:]...)
	return len(data), err
}

func (w *lineWriter) flush() {
	if len(w.rest) > 0 {
		_, _ = io.WriteString(w.writer, w.translate(string(w.rest)))
		w.rest = nil
	}
}
