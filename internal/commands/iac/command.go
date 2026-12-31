package iac

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/metorial/cli/internal/commandutil"
	"github.com/spf13/cobra"
)

const configExample = `
  version: 1
  resources:
    portal:
      main: { name: Acme }
`

func NewCommand(ctx commandutil.Context) *cobra.Command {
	command := &cobra.Command{
		Use:   "iac",
		Short: "Manage Metorial with a config file",
		Long: strings.TrimSpace(`
Describe your Metorial setup in metorial.yaml, metorial.yml, metorial.json or
metorial.config.ts, and make it real.

A small metorial.yaml:
` + configExample + `
This runs OpenTofu or Terraform, 1.11 or newer. If neither is installed, the CLI
downloads OpenTofu to ~/.metorial. METORIAL_IAC_BIN names another one. It runs in
.metorial next to the config, so paths in options behind -- count from there.

Variables of the config are read from METORIAL_VAR_<name>.

Examples:
  metorial-admin iac plan
  metorial-admin iac apply
  metorial-admin iac apply --file production.yaml -- -auto-approve
  metorial-admin iac synth --out main.tf.json
`),
	}

	command.AddCommand(
		newRunCommand(ctx, "plan", "Show what apply would change"),
		newRunCommand(ctx, "apply", "Make the config real"),
		newRunCommand(ctx, "destroy", "Delete everything the config manages"),
		newSynthCommand(),
	)
	commandutil.ConfigureCommand(command)
	commandutil.SetCommandCategory(command, commandutil.CommandCategoryResource)
	return command
}

func addFileFlag(command *cobra.Command, file *string) {
	command.Flags().StringVarP(file, "file", "f", "", "Config to use (default: metorial.yaml, metorial.yml, metorial.json or metorial.config.ts in this folder)")
}

func newRunCommand(ctx commandutil.Context, action, short string) *cobra.Command {
	var file string
	command := &cobra.Command{
		Use:   action + " [-- options for tofu or terraform]",
		Short: short,
		Args: func(command *cobra.Command, args []string) error {
			if dash := command.ArgsLenAtDash(); dash > 0 || (dash < 0 && len(args) > 0) {
				return fmt.Errorf("metorial: unexpected %q. Name the config with --file, and put options for OpenTofu or Terraform behind --.", args[0])
			}
			return nil
		},
		RunE: func(command *cobra.Command, args []string) error {
			project, err := openProject(file)
			if err != nil {
				return err
			}
			return project.run(command.Context(), ctx, command, action, args)
		},
	}
	addFileFlag(command, &file)
	return command
}

func newSynthCommand() *cobra.Command {
	var file, out string
	command := &cobra.Command{
		Use:   "synth",
		Short: "Only translate the config to Terraform's JSON syntax",
		Long: strings.TrimSpace(`
Translate the config to a .tf.json file for your own Terraform or OpenTofu
pipeline. Without --out it is printed. Paths such as source_dir then count from
the current folder, otherwise from the folder of the written file.

The file has no backend unless the config has one. It never has the values of
variables: pass them on as TF_VAR_<name>.
`),
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			project, err := openProject(file)
			if err != nil {
				return err
			}
			return project.synth(command, out)
		},
	}
	addFileFlag(command, &file)
	command.Flags().StringVarP(&out, "out", "o", "", "File to write, such as main.tf.json")
	return command
}

func (p *project) synth(command *cobra.Command, out string) error {
	if command.Flags().Changed("out") && !strings.HasSuffix(out, ".tf.json") {
		return errors.New("metorial: --out must end in .tf.json, because Terraform ignores other JSON files.")
	}

	folder, err := filepath.Abs(filepath.Dir(out))
	if err != nil {
		return err
	}
	result, err := p.translate(command.Context(), command.ErrOrStderr(), folder, "")
	if err != nil {
		return err
	}
	if out == "" {
		_, err = command.OutOrStdout().Write(result.JSON)
		return err
	}
	if err := os.WriteFile(out, result.JSON, 0o644); err != nil {
		return fmt.Errorf("metorial: can't write %s: %w", out, err)
	}
	_, err = io.WriteString(command.ErrOrStderr(), "Wrote "+out+"\n")
	return err
}
