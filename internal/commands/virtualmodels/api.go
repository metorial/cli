package virtualmodels

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/metorial/cli/internal/apiclient"
	"github.com/metorial/cli/internal/config"
)

const (
	apiPath                = "/ai-gateway/virtual-models"
	apiVersion             = "mt_2026_01_01_magnetar"
	comparisonRequiredCode = "model_comparison_required"
	pageSize               = 100
)

type virtualModel struct {
	ID             string  `json:"id"`
	Slug           string  `json:"slug"`
	Name           string  `json:"name"`
	Description    *string `json:"description"`
	CurrentVersion *struct {
		ID         string          `json:"id"`
		Definition json.RawMessage `json:"definition"`
	} `json:"current_version"`
}

func (v virtualModel) versionID() string {
	if v.CurrentVersion == nil {
		return ""
	}
	return v.CurrentVersion.ID
}

func (v virtualModel) document() (*Document, error) {
	document := &Document{Slug: v.Slug, Name: text(v.Name), Definition: &Definition{}}
	if v.Description != nil {
		document.Description = text(*v.Description)
	}
	if v.CurrentVersion == nil {
		document.Definition.normalize()
		return document, nil
	}

	definition, err := decodeDefinition(v.CurrentVersion.Definition)
	document.Definition = definition
	return document, err
}

type validation struct {
	Valid                        *bool `json:"valid"`
	SupportsOptimization         bool  `json:"supports_optimization"`
	SupportsRequestCostLimit     bool  `json:"supports_request_cost_limit"`
	SupportsMetadataPrecondition bool  `json:"supports_metadata_precondition"`
	Errors                       []struct {
		Path    string `json:"path"`
		Message string `json:"message"`
	} `json:"errors"`
	Warnings []struct {
		Path    *string `json:"path"`
		Message string  `json:"message"`
	} `json:"warnings"`
	// Missing on servers that don't report it, null when no comparison is needed.
	ModelChanges json.RawMessage `json:"model_changes"`
	// Servers that report it also accept expected_version_id on an update.
	CurrentVersionID json.RawMessage `json:"current_version_id"`
}

type modelChanges struct {
	Required bool `json:"required"`
	Routes   []struct {
		RuleID        *string `json:"rule_id"`
		LeavesRule    bool    `json:"leaves_rule"`
		BaselineModel string  `json:"baseline_model"`
		Models        []struct {
			Model   string `json:"model"`
			Status  string `json:"status"`
			Message string `json:"message"`
		} `json:"models"`
	} `json:"routes"`
	TrafficChanges []struct {
		RuleID  *string `json:"rule_id"`
		Message string  `json:"message"`
	} `json:"traffic_changes"`
}

type client struct {
	api  apiclient.Client
	path string
}

func newClient(runtime config.Runtime) (client, error) {
	path := apiPath
	if runtime.InstanceID != "" {
		id := strings.TrimSpace(runtime.InstanceID)
		if id == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\") {
			return client{}, errors.New("metorial: invalid instance ID. Use an instance ID or slug")
		}
		// Instance-scoped keys check the instance in the path and ignore the header.
		path = "/instances/" + apiclient.PathSegment(id) + apiPath
	}

	return client{
		path: path,
		api: apiclient.Client{
			Runtime: runtime,
			Headers: map[string]string{"Metorial-Version": apiVersion},
		},
	}, nil
}

func (c client) list() (map[string]virtualModel, error) {
	models := map[string]virtualModel{}
	options := apiclient.ListOptions{Limit: pageSize}
	for {
		page := apiclient.Page[virtualModel]{}
		if err := c.api.Do(http.MethodGet, c.path+apiclient.ListQuery(options, nil), nil, &page); err != nil {
			return nil, err
		}
		for _, model := range page.Items {
			models[model.Slug] = model
		}

		after, err := page.NextAfter(options.After, func(model virtualModel) string { return model.ID })
		if err != nil {
			return nil, err
		}
		if after == "" {
			return models, nil
		}
		options.After = after
	}
}

func (c client) get(id string) (virtualModel, error) {
	model := virtualModel{}
	return model, c.api.Do(http.MethodGet, c.path+"/"+apiclient.PathSegment(id), nil, &model)
}

func (c client) validate(document *Document) (validation, error) {
	result := validation{}
	body := map[string]any{"slug": document.Slug, "definition": document.Definition}
	return result, c.api.Do(http.MethodPost, c.path+"/validate", body, &result)
}

func (c client) create(document *Document) error {
	body := map[string]any{"slug": document.Slug, "name": document.Name, "definition": document.Definition}
	if document.Description != "" {
		body["description"] = document.Description
	}
	return c.api.Do(http.MethodPost, c.path, body, nil)
}

func (c client) update(id string, body map[string]any) error {
	return c.api.Do(http.MethodPatch, c.path+"/"+apiclient.PathSegment(id), body, nil)
}
