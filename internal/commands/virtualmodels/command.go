package virtualmodels

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/metorial/cli/internal/commandutil"
	"github.com/metorial/cli/internal/config"
	"github.com/metorial/cli/internal/output"
	"github.com/metorial/cli/internal/terminal"
	"github.com/spf13/cobra"
)

func NewCommand(ctx commandutil.Context) *cobra.Command {
	command := &cobra.Command{
		Use:   "virtual-models",
		Short: "Keep AI gateway routing rules in Git",
		Long: strings.TrimSpace(`
Keep the routing rules of your AI gateway virtual models in Git.

Every virtual model is one YAML file named after its slug, and every instance
has its own folder. Unknown settings in a file are an error. Use the description
of a rule for notes: export drops YAML comments when it rewrites a file.

Exit codes:
  0  Everything is fine
  1  Invalid input or a failed operation
  2  A model comparison is missing
  3  A conflict with the live model or the Git baseline

Examples:
  metorial-admin virtual-models export routing/production
  metorial-admin virtual-models check routing/production --base "$LAST_APPLIED"
  metorial-admin virtual-models apply routing/production --base "$LAST_APPLIED" --dry-run
`),
	}

	command.AddCommand(newExportCommand(ctx), newPlanCommand(ctx, false), newPlanCommand(ctx, true))
	commandutil.ConfigureCommand(command)
	commandutil.SetCommandCategory(command, commandutil.CommandCategoryResource)
	return command
}

func newExportCommand(ctx commandutil.Context) *cobra.Command {
	return &cobra.Command{
		Use:   "export <folder> [slug...]",
		Short: "Write live virtual models to files",
		Long: strings.TrimSpace(`
Write the live version of every virtual model, or of the given ones, to a folder.

A file that already matches the live version is left alone, including its
comments. Other files are replaced. Files are never deleted.
`),
		Args: cobra.MatchAll(cobra.MinimumNArgs(1), validateFlags(ctx)),
		RunE: func(command *cobra.Command, args []string) error {
			api, err := resolveClient(ctx, command)
			if err != nil {
				return err
			}

			result, err := export(api, args[0], args[1:])
			if err != nil {
				return err
			}
			return ctx.Write(command, result, func(writer io.Writer, _ terminal.Features) error {
				return result.render(writer)
			})
		},
	}
}

func newPlanCommand(ctx commandutil.Context, apply bool) *cobra.Command {
	options := planOptions{requiresBase: apply}
	var dryRun bool
	command := &cobra.Command{
		Use:   "check <folder>",
		Short: "Check files and show what apply would change",
		Long: strings.TrimSpace(`
Check every file in a folder and compare it with the live version. Nothing is
changed, and a key that can only read is enough.

With --base, report edits and deletions since the last applied commit. If the
folder contains no virtual model files at that commit, creates are conflicts.
`),
		Args: cobra.MatchAll(cobra.ExactArgs(1), validateFlags(ctx)),
		RunE: func(command *cobra.Command, args []string) error {
			api, err := resolveClient(ctx, command)
			if err != nil {
				return err
			}

			options.folder = args[0]
			result, err := buildPlan(command.Context(), api, options)
			if err != nil {
				return err
			}
			if apply && !dryRun && result.ExitCode == 0 {
				result.renderSaveWarnings(command.ErrOrStderr())
				result.apply(api, func(item *change) {
					_, _ = fmt.Fprintf(command.ErrOrStderr(), "%s: saved\n", item.File)
				})
			}
			return finish(ctx, command, result)
		},
	}

	command.Flags().StringVar(&options.base, "base", "", "Commit that was last applied")
	if apply {
		command.Use = "apply <folder>"
		command.Short = "Make files live"
		command.Long = strings.TrimSpace(`
Check every file before saving. Models are saved one at a time. If a save
fails, earlier saves stay live. Retry with the same files and base commit.

To replace a live model, it must still match its file at --base. If the folder
had no virtual model files at that commit, creates are blocked too. To confirm
a specific change after review, use --overwrite with that slug. Live models
without files are left alone. To delete one, use the dashboard.
`)
		command.Flags().BoolVar(&dryRun, "dry-run", false, "Show the changes without saving them")
		command.Flags().StringArrayVar(&options.overwrite, "overwrite", nil, "Slug to create or replace despite a Git baseline conflict (repeatable)")
	}
	return command
}

// Cobra validates arguments before the root command's pre-run requests.
func validateFlags(ctx commandutil.Context) cobra.PositionalArgs {
	return func(command *cobra.Command, _ []string) error {
		if base := command.Flags().Lookup("base"); base != nil && base.Changed && strings.TrimSpace(base.Value.String()) == "" {
			return errors.New("metorial: --base cannot be empty. Pass the last applied commit.")
		}
		_, err := output.ParseFormat(ctx.Options.Format)
		return err
	}
}

func resolveClient(ctx commandutil.Context, command *cobra.Command) (client, error) {
	runtime, err := ctx.ResolveRuntime()
	if err != nil {
		return client{}, err
	}
	if err := runtime.RequireAPIKey(); err != nil {
		return client{}, err
	}

	api, err := newClient(runtime)
	if err != nil {
		return client{}, err
	}

	instance := "the instance of this key"
	if runtime.InstanceID != "" {
		instance = show(runtime.InstanceID)
	}
	_, _ = fmt.Fprintf(command.ErrOrStderr(), "Using %s at %s\n", instance, show(config.Address(runtime.APIHostURL)))
	return api, nil
}
