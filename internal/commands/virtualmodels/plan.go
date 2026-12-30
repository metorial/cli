package virtualmodels

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"unicode"

	"github.com/metorial/cli/internal/commandutil"
)

type action string

const (
	actionCreate    action = "create"
	actionUpdate    action = "update"
	actionUnchanged action = "unchanged"
	actionInvalid   action = "invalid"
)

const (
	exitFailed            = 1
	exitComparisonMissing = 2
	exitEditedOutsideGit  = 3
)

const updateHint = "This CLI version doesn't know every setting of the live version, so it can't be compared safely. Update the CLI."

type change struct {
	Slug        string   `json:"slug"`
	File        string   `json:"file"`
	Action      action   `json:"action"`
	Changes     []string `json:"changes"`
	Errors      []string `json:"errors"`
	Conflicts   []string `json:"conflicts"`
	Comparisons []string `json:"missing_comparisons"`
	Warnings    []string `json:"warnings"`
	Applied     bool     `json:"applied"`

	document *Document
	live     *Document
	model    virtualModel
}

type plan struct {
	Models   []*change `json:"models"`
	LiveOnly []string  `json:"live_only"`
	Warnings []string  `json:"warnings"`
	ExitCode int       `json:"exit_code"`

	applying bool
}

type planOptions struct {
	folder       string
	base         string
	overwrite    []string
	requiresBase bool
}

func buildPlan(ctx context.Context, api client, options planOptions) (*plan, error) {
	source, err := openFolder(options.folder)
	if err != nil {
		return nil, err
	}
	defer source.Close()

	files, skipped, err := readFolder(source)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("metorial: %s has no %s files. Check the path, or run export first.", show(options.folder), fileExtension)
	}

	var base *baseline
	if options.base != "" {
		if base, err = readBaseline(ctx, options.folder, options.base); err != nil {
			return nil, err
		}
	}
	live, err := api.list()
	if err != nil {
		return nil, err
	}

	result := &plan{Models: []*change{}, LiveOnly: []string{}, Warnings: []string{}}
	if len(skipped) > 0 {
		result.Warnings = append(result.Warnings, fmt.Sprintf("Skipped, because only %s files directly in the folder are read: %s", fileExtension, strings.Join(showNames(skipped), ", ")))
	}
	planned := map[string]bool{}
	for _, file := range files {
		planned[file.slug] = true
	}
	for _, slug := range options.overwrite {
		if !planned[slug] {
			return nil, fmt.Errorf("metorial: --overwrite %s has no file in %s. Use the exact slug.", show(slug), show(options.folder))
		}
	}

	for _, file := range files {
		item := newChange(file.slug)
		result.Models = append(result.Models, item)
		if len(file.problems) > 0 {
			item.Errors = append(item.Errors, file.problems...)
			continue
		}
		item.document = file.document
		if err := planFile(ctx, item, live, base, options); err != nil {
			return nil, err
		}
	}

	for _, slug := range slices.Sorted(maps.Keys(live)) {
		if !planned[slug] {
			result.LiveOnly = append(result.LiveOnly, slug)
		}
	}
	if err := result.checkReferences(live, planned); err != nil {
		return nil, err
	}
	for _, item := range result.Models {
		if err := item.validate(api); err != nil {
			return nil, err
		}
	}

	if base == nil && !options.requiresBase && slices.ContainsFunc(result.Models, func(item *change) bool { return item.Action == actionUpdate }) {
		result.Warnings = append(result.Warnings, "Without --base, changes made in the dashboard are listed as if the file changed them.")
	}
	result.ExitCode = result.exitCode()
	return result, nil
}

// Validation on the server sees only the current instance and one proposed slug.
func (p *plan) checkReferences(live map[string]virtualModel, planned map[string]bool) error {
	creates := map[string]*change{}
	for _, item := range p.Models {
		if item.Action == actionCreate {
			creates[item.Slug] = item
		}
		if item.document == nil {
			continue
		}
		item.document.Definition.eachTarget(func(path, target string) {
			_, exists := live[target]
			if !planned[target] && !exists {
				return
			}
			message := fmt.Sprintf("%s: %s is a virtual model. Choose a catalog or custom model instead.", path, target)
			if exists && item.Action == actionUnchanged {
				item.Warnings = append(item.Warnings, message)
			} else {
				item.Errors = append(item.Errors, message)
			}
		})
	}
	if len(creates) == 0 {
		return nil
	}

	for _, slug := range p.LiveOnly {
		document, err := live[slug].document()
		if err != nil {
			return fmt.Errorf("metorial: can't check whether a new slug would hide a target of %s. %s (%s)", show(slug), updateHint, singleLine(err.Error()))
		}
		document.Definition.eachTarget(func(path, target string) {
			if item := creates[target]; item != nil {
				item.Errors = append(item.Errors, fmt.Sprintf("this slug would hide the target of live virtual model %s at %s. Choose another slug or update that model's target in this folder.", show(slug), path))
			}
		})
	}
	return nil
}

func (d *Definition) eachTarget(visit func(path, target string)) {
	visitModels := func(route string, models []Target) {
		for index, target := range models {
			// Match the server's trim().toLowerCase(), including a leading byte order mark.
			name := strings.TrimFunc(target.Model, func(r rune) bool {
				return r == '\uFEFF' || unicode.IsSpace(r) && r != '\u0085'
			})
			visit(fmt.Sprintf("%s.models.%d.model", route, index), strings.ToLower(name))
		}
	}

	for index, rule := range d.Rules {
		visitModels(fmt.Sprintf("rules.%d", index), rule.Models)
	}
	visitModels("default", d.Default.Models)
}

func newChange(slug string) *change {
	return &change{
		Slug: slug, File: slug + fileExtension, Action: actionInvalid,
		Changes: []string{}, Errors: []string{}, Conflicts: []string{}, Comparisons: []string{}, Warnings: []string{},
	}
}

func planFile(ctx context.Context, item *change, live map[string]virtualModel, base *baseline, options planOptions) error {
	overwrite := slices.Contains(options.overwrite, item.Slug)
	inBase := false
	if base != nil {
		_, inBase = base.blobs[item.Slug]
	}

	model, exists := live[item.Slug]
	if !exists {
		item.Action = actionCreate
		item.warnAboutMissingScores()
		switch {
		case overwrite || base == nil:
			return nil
		case !base.hasFiles:
			item.Conflicts = append(item.Conflicts, fmt.Sprintf("there are no virtual model files in this folder at %s. Check the folder and --base, or use --overwrite %s to confirm creation.", base.label(), item.Slug))
		case inBase:
			item.Conflicts = append(item.Conflicts, fmt.Sprintf("it was already in Git at %s but isn't live, so it was deleted in the dashboard or never applied. Delete the file, or use --overwrite %s to create it again.", base.label(), item.Slug))
		}
		return nil
	}

	document, err := model.document()
	if err != nil {
		item.Errors = append(item.Errors, updateHint+" ("+singleLine(err.Error())+")")
		return nil
	}
	item.model, item.live = model, document
	if document.equal(item.document) {
		item.Action = actionUnchanged
		return nil
	}

	item.Action = actionUpdate
	if item.Changes, err = describeChanges(document, item.document); err != nil {
		return err
	}
	if overwrite {
		return nil
	}

	keep := fmt.Sprintf("To keep the live version, run export for %s and merge the result on its own. To replace it, use --overwrite %s.", item.Slug, item.Slug)
	switch {
	case base == nil && options.requiresBase:
		item.Conflicts = append(item.Conflicts, "without --base, there is no way to tell whether the live version was edited outside Git. Pass the last applied commit as --base, or use --overwrite "+item.Slug+".")
	case base != nil && !inBase:
		item.Conflicts = append(item.Conflicts, fmt.Sprintf("it is live, but was not in Git at %s. %s", base.label(), keep))
	case base != nil:
		matches, err := base.matches(ctx, document)
		if err != nil {
			return err
		}
		if !matches {
			item.Conflicts = append(item.Conflicts, fmt.Sprintf("the live version is not the one in Git at %s, so it was edited in the dashboard or an earlier apply didn't finish. %s", base.label(), keep))
		}
	}
	return nil
}

func (c *change) warnAboutMissingScores() {
	warn := func(route string, policy *Optimization) {
		if policy == nil {
			return
		}
		requiresScore := policy.MinQuality != nil || policy.Priority != nil && *policy.Priority == "highest_quality"
		if !requiresScore {
			return
		}
		c.Warnings = append(c.Warnings, route+": a new virtual model has no comparison scores. Requests on this route will fail. Apply the route without min_quality or highest_quality. Add the quality settings to an unpublished dashboard draft before opening Compare Models. Choose Approve Comparison, then apply the same settings from Git.")
	}

	for _, rule := range c.document.Definition.Rules {
		warn("rule "+show(rule.ID), rule.Optimization)
	}
	warn("default", c.document.Definition.Default.Optimization)
}

func (c *change) changesDefinition() bool {
	return c.Action == actionCreate ||
		c.Action == actionUpdate && !reflect.DeepEqual(c.live.Definition, c.document.Definition)
}

func (c *change) validate(api client) error {
	if len(c.Errors) > 0 {
		return nil
	}

	result, err := api.validate(c.document)
	if err != nil {
		return fmt.Errorf("metorial: can't check %s: %w", c.File, err)
	}
	if result.Valid == nil || !*result.Valid && len(result.Errors) == 0 {
		c.Errors = append(c.Errors, "the server did not confirm that the definition is valid. Check the server version and try again.")
		return nil
	}

	c.checkCapabilities(result)

	// A parse failure can return null before the server looks up the version.
	if c.Action == actionUnchanged && len(result.Errors) > 0 && (result.CurrentVersionID == nil || string(result.CurrentVersionID) == "null") {
		if err := c.recheckLive(api); err != nil {
			return fmt.Errorf("metorial: can't check the live version of %s: %w", c.File, err)
		}
	} else if c.Action == actionUnchanged || len(result.Errors) == 0 {
		c.checkVersion(result.CurrentVersionID)
	}

	for _, problem := range result.Errors {
		message := at(problem.Path) + singleLine(problem.Message)
		if c.Action == actionUnchanged && len(c.Conflicts) == 0 {
			c.Warnings = append(c.Warnings, "the live version has the same problem: "+message)
		} else if c.Action == actionUnchanged {
			c.Warnings = append(c.Warnings, message)
		} else {
			c.Errors = append(c.Errors, message)
		}
	}
	for _, warning := range result.Warnings {
		c.Warnings = append(c.Warnings, at(commandutil.OptionalString(warning.Path))+singleLine(warning.Message))
	}
	if !c.changesDefinition() {
		return nil
	}
	return c.checkComparisons(result.ModelChanges)
}

func (c *change) checkCapabilities(result validation) {
	// A definition error can arrive before the server sets any support flags.
	if len(result.Errors) > 0 {
		return
	}

	hasRequestCostLimit := c.document.Definition.MaxEstimatedRequestCostUSD != nil ||
		c.live != nil && c.live.Definition.MaxEstimatedRequestCostUSD != nil
	if !result.SupportsOptimization &&
		(hasRequestCostLimit || c.document.Definition.hasOptimization() || c.live != nil && c.live.Definition.hasOptimization()) {
		c.Errors = append(c.Errors, "this server does not report support for optimization. Upgrade the gateway and API before applying these rules.")
	}
	if hasRequestCostLimit && !result.SupportsRequestCostLimit {
		c.Errors = append(c.Errors, "this server does not report support for max_estimated_request_cost_usd. Upgrade the gateway and API before applying these rules.")
	}
	if c.Action == actionUpdate && !result.SupportsMetadataPrecondition &&
		(c.document.Name != c.live.Name || c.document.Description != c.live.Description) {
		c.Errors = append(c.Errors, "this server cannot protect concurrent name or description edits. Upgrade the gateway and API before applying metadata changes.")
	}
}

func (c *change) checkVersion(raw json.RawMessage) {
	if raw == nil {
		if c.Action == actionUpdate {
			c.Warnings = append(c.Warnings, "this server can't refuse a save when someone edits the virtual model at the same moment. apply reads it again right before saving, which leaves a very short gap.")
		}
		return
	}

	var current string
	if err := json.Unmarshal(raw, &current); err != nil {
		c.Errors = append(c.Errors, "the server returned an invalid current_version_id.")
	} else if current != c.model.versionID() {
		c.Conflicts = append(c.Conflicts, "it was edited while this check ran. Run this again.")
	}
}

func (c *change) checkComparisons(raw json.RawMessage) error {
	if raw == nil {
		c.Warnings = append(c.Warnings, "this server doesn't report missing model comparisons. If one is needed, apply stops at this file.")
		return nil
	}

	var changes *modelChanges
	if err := json.Unmarshal(raw, &changes); err != nil {
		return fmt.Errorf("metorial: can't read the comparison status of %s: %w", c.File, err)
	}
	if changes == nil {
		return nil
	}
	for _, traffic := range changes.TrafficChanges {
		c.Warnings = append(c.Warnings, routeLabel(traffic.RuleID)+singleLine(traffic.Message))
	}
	if !changes.Required {
		return nil
	}
	for _, route := range changes.Routes {
		for _, model := range route.Models {
			if model.Status == "passed" {
				continue
			}
			label := "default: "
			switch {
			case route.LeavesRule:
				label = "requests that leave " + routeLabel(route.RuleID)
			case route.RuleID != nil:
				label = routeLabel(route.RuleID)
			}
			c.Comparisons = append(c.Comparisons, fmt.Sprintf("%s%s has no passing comparison with %s (%s). %s", label, show(model.Model), show(route.BaselineModel), show(model.Status), singleLine(model.Message)))
		}
	}
	return nil
}

func routeLabel(ruleID *string) string {
	if ruleID == nil {
		return ""
	}
	return "rule " + show(*ruleID) + ": "
}

func at(path string) string {
	if path == "" {
		return ""
	}
	return show(path) + ": "
}

func (p *plan) exitCode() int {
	code := 0
	for _, item := range p.Models {
		switch {
		case len(item.Errors) > 0:
			return exitFailed
		case len(item.Conflicts) > 0:
			code = exitEditedOutsideGit
		case len(item.Comparisons) > 0 && code == 0:
			code = exitComparisonMissing
		}
	}
	return code
}
