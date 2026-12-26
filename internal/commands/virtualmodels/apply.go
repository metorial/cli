package virtualmodels

import (
	"net/http"
	"reflect"

	"github.com/metorial/cli/internal/apiclient"
)

func (p *plan) pending() []*change {
	// Move live routes off any aliases before a new slug can shadow them.
	var updates, creates []*change
	for _, item := range p.Models {
		switch item.Action {
		case actionUpdate:
			updates = append(updates, item)
		case actionCreate:
			creates = append(creates, item)
		}
	}
	return append(updates, creates...)
}

func (p *plan) apply(api client, progress func(*change)) {
	p.applying = true
	for _, item := range p.pending() {
		if p.ExitCode = item.apply(api); p.ExitCode != 0 {
			return
		}
		item.Applied = true
		progress(item)
	}
}

func (c *change) apply(api client) int {
	if c.Action == actionCreate {
		return c.recordSaveResult(api.create(c.document))
	}

	if err := c.recheckLive(api); err != nil {
		c.Errors = append(c.Errors, singleLine(err.Error()))
		return exitFailed
	}
	if len(c.Conflicts) > 0 {
		return exitEditedOutsideGit
	}
	return c.recordSaveResult(api.update(c.model.ID, c.updateBody()))
}

func (c *change) recheckLive(api client) error {
	current, err := api.get(c.model.ID)
	if apiclient.IsStatus(err, http.StatusNotFound) {
		c.Conflicts = append(c.Conflicts, "it was deleted while this ran. Run this again.")
		return nil
	}
	if err != nil {
		return err
	}
	if current.ID != c.model.ID || current.versionID() != c.model.versionID() ||
		current.Name != c.model.Name || !reflect.DeepEqual(current.Description, c.model.Description) {
		c.Conflicts = append(c.Conflicts, "it was edited while this ran, so it was not saved. Run this again.")
	}
	return nil
}

func (c *change) updateBody() map[string]any {
	body := map[string]any{
		"expected_metadata": map[string]any{"name": c.model.Name, "description": c.model.Description},
	}
	if versionID := c.model.versionID(); versionID != "" {
		body["expected_version_id"] = versionID
	}
	if c.document.Name != c.live.Name {
		body["name"] = c.document.Name
	}
	if c.document.Description != c.live.Description {
		body["description"] = c.document.Description
		if c.document.Description == "" {
			body["description"] = nil
		}
	}

	if c.changesDefinition() {
		body["definition"] = c.document.Definition
	}
	return body
}

func (c *change) recordSaveResult(err error) int {
	switch {
	case err == nil:
		return 0
	case apiclient.HasErrorCode(err, comparisonRequiredCode):
		c.Comparisons = append(c.Comparisons, singleLine(err.Error()))
		return exitComparisonMissing
	case c.Action == actionUpdate && apiclient.IsStatus(err, http.StatusNotFound):
		c.Conflicts = append(c.Conflicts, "it was deleted while this ran. Run this again.")
		return exitEditedOutsideGit
	case apiclient.IsStatus(err, http.StatusConflict):
		c.Conflicts = append(c.Conflicts, "it was edited or created while this ran, so it was not saved. Run this again. ("+singleLine(err.Error())+")")
		return exitEditedOutsideGit
	}

	message := singleLine(err.Error())
	if !apiclient.IsAPIError(err) || apiclient.IsStatus(err, http.StatusBadGateway) || apiclient.IsStatus(err, http.StatusGatewayTimeout) {
		message += ". It may have been saved anyway, so run check before trying again."
	}
	c.Errors = append(c.Errors, message)
	return exitFailed
}
