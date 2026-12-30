package virtualmodels

import (
	"fmt"
	"io"
	"strings"

	"github.com/metorial/cli/internal/commandutil"
	"github.com/metorial/cli/internal/terminal"
	"github.com/spf13/cobra"
)

func finish(ctx commandutil.Context, command *cobra.Command, result *plan) error {
	err := ctx.Write(command, result, func(writer io.Writer, _ terminal.Features) error {
		result.render(writer)
		return nil
	})
	if err == nil && result.ExitCode != 0 {
		err = &commandutil.ExitCodeError{Code: result.ExitCode}
	}
	return err
}

func (p *plan) renderSaveWarnings(writer io.Writer) {
	for _, item := range p.Models {
		if item.Action != actionUnchanged {
			renderLines(writer, item.File+": note: ", item.Warnings)
		}
	}
}

func (p *plan) render(writer io.Writer) {
	applied, left := []string{}, []string{}
	for _, item := range p.Models {
		if item.Action == actionUnchanged && len(item.Warnings) == 0 && len(item.Errors) == 0 && len(item.Conflicts) == 0 {
			continue
		}

		title := string(item.Action)
		switch {
		case item.Applied:
			title += ", saved"
			applied = append(applied, item.Slug)
		case p.applying && item.Action != actionUnchanged:
			title += ", not saved"
			left = append(left, item.Slug)
		}
		_, _ = fmt.Fprintf(writer, "%s: %s\n", item.File, title)
		renderLines(writer, "", item.Changes)
		renderLines(writer, "error: ", item.Errors)
		renderLines(writer, "not safe to replace: ", item.Conflicts)
		renderLines(writer, "comparison missing: ", item.Comparisons)
		if len(item.Comparisons) > 0 {
			_, _ = fmt.Fprintf(writer, "  %s\n", item.comparisonAdvice())
		}
		if !p.applying || item.Action == actionUnchanged {
			renderLines(writer, "note: ", item.Warnings)
		}
	}

	if len(p.LiveOnly) > 0 {
		_, _ = fmt.Fprintf(writer, "Live without a file, left alone: %s\n", strings.Join(p.LiveOnly, ", "))
	}
	for _, warning := range p.Warnings {
		_, _ = fmt.Fprintln(writer, warning)
	}
	_, _ = fmt.Fprintf(writer, "%d to create, %d to update, %d unchanged.\n", p.count(actionCreate), p.count(actionUpdate), p.count(actionUnchanged))

	switch p.ExitCode {
	case exitFailed:
		_, _ = fmt.Fprintln(writer, "Fix the errors above.")
	case exitComparisonMissing:
		_, _ = fmt.Fprintln(writer, "A model comparison is missing.")
	case exitEditedOutsideGit:
		_, _ = fmt.Fprintln(writer, "There is a conflict with the live model or the Git baseline.")
	}
	switch {
	case !p.applying:
		_, _ = fmt.Fprintln(writer, "Nothing was changed.")
	case len(left) == 0:
		_, _ = fmt.Fprintf(writer, "Done. %d applied.\n", len(applied))
	default:
		_, _ = fmt.Fprintf(writer, "Stopped. Applied: %s. Not applied: %s.\n", listOrNone(applied), strings.Join(left, ", "))
	}
}

func (c *change) comparisonAdvice() string {
	if c.Action == actionCreate {
		return "This slug belonged to a deleted virtual model, whose requests would go to the new one. Choose another slug, or restore the original targets without quality settings. Put the intended changes in an unpublished dashboard draft before opening Compare Models."
	}
	return "Make the same changes to " + show(c.Slug) + " in an unpublished dashboard draft, including any quality settings. Open Compare Models, run and grade the cases, then choose Approve Comparison. Leave the draft unpublished and retry from Git."
}

func (p *plan) count(wanted action) int {
	count := 0
	for _, item := range p.Models {
		if item.Action == wanted {
			count++
		}
	}
	return count
}

func listOrNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return strings.Join(items, ", ")
}

func renderLines(writer io.Writer, prefix string, lines []string) {
	for _, line := range lines {
		_, _ = fmt.Fprintf(writer, "  %s%s\n", prefix, line)
	}
}

func (r *exportResult) render(writer io.Writer) error {
	for _, name := range r.Written {
		_, _ = fmt.Fprintf(writer, "%s: written\n", name)
	}
	if len(r.WithoutLive) > 0 {
		_, _ = fmt.Fprintf(writer, "Files without a live virtual model, left alone: %s\n", strings.Join(r.WithoutLive, ", "))
	}
	if len(r.Skipped) > 0 {
		_, _ = fmt.Fprintf(writer, "Skipped, because only %s files directly in the folder are read: %s\n", fileExtension, strings.Join(r.Skipped, ", "))
	}
	_, err := fmt.Fprintf(writer, "%d written, %d unchanged.\n", len(r.Written), len(r.Unchanged))
	return err
}
