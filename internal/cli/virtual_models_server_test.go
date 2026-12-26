package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

const (
	routingKey      = "metorial_sk_routing_test"
	routingInstance = "ins_production"
)

type routingServer struct {
	*httptest.Server
	requests int
	models   map[string]map[string]any
	writes   []string
	bodies   []map[string]any

	token                  string
	version                int
	legacy                 bool
	versionOnly            bool
	optimization           bool
	requestCostLimit       bool
	failWrites             map[string]int
	missing                map[string]bool
	invalid                map[string]string
	editBeforeCheck        string
	deleteBeforeCheck      string
	editBeforeRead         string
	editBeforeSave         string
	deleteBeforeSave       string
	metadataEditBeforeSave string
}

func newRoutingServer(t *testing.T) *routingServer {
	server := &routingServer{
		token:      routingKey,
		models:     map[string]map[string]any{},
		failWrites: map[string]int{},
		missing:    map[string]bool{},
		invalid:    map[string]string{},
	}
	server.Server = httptest.NewServer(http.HandlerFunc(server.handle))
	t.Cleanup(server.Close)
	return server
}

func (s *routingServer) put(slug, model string) {
	s.version++
	s.models[slug] = map[string]any{
		"id": "agvm_" + slug, "slug": slug, "name": slug, "description": nil,
		"current_version": map[string]any{"id": fmt.Sprintf("agvv_%d", s.version), "definition": routingDefinition(model)},
	}
}

func routingDefinition(model string) map[string]any {
	return map[string]any{
		"decision": nil, "signals": nil, "stickiness": nil, "max_estimated_request_cost_usd": nil,
		"rules":   []any{map[string]any{"id": "short", "description": nil, "when": "request.input_tokens < 100", "models": []any{map[string]any{"model": model, "weight": nil}}, "overrides": nil}},
		"default": map[string]any{"models": []any{map[string]any{"model": "vendor/large", "weight": nil}}, "overrides": nil},
	}
}

func (s *routingServer) versionID(slug string) string {
	return s.models[slug]["current_version"].(map[string]any)["id"].(string)
}

func (s *routingServer) handle(writer http.ResponseWriter, request *http.Request) {
	s.requests++
	reply := func(status int, body any) {
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(status)
		_ = json.NewEncoder(writer).Encode(body)
	}
	if request.Header.Get("Authorization") != "Bearer "+s.token || request.Header.Get("Metorial-Version") == "" {
		reply(401, map[string]any{"message": "Unauthorized", "code": "unauthorized"})
		return
	}
	// An instance key ignores the instance header. Only a scoped path checks the requested instance.
	path, scoped := strings.CutPrefix(request.URL.Path, "/instances/"+routingInstance)
	if s.token != routingKey && (!scoped || request.Header.Get("Metorial-Instance-Id") != routingInstance) {
		reply(403, map[string]any{"message": "Wrong instance", "code": "forbidden"})
		return
	}

	suffix, ok := strings.CutPrefix(path, "/ai-gateway/virtual-models")
	if !ok {
		reply(404, map[string]any{"message": "Unknown instance", "code": "not_found"})
		return
	}

	body := map[string]any{}
	_ = json.NewDecoder(request.Body).Decode(&body)
	id := strings.TrimPrefix(suffix, "/")
	slug := strings.TrimPrefix(id, "agvm_")

	if request.Method == http.MethodGet && id == "" {
		s.list(request, reply)
		return
	}
	if id == "validate" {
		if s.editBeforeCheck == body["slug"] {
			s.put(s.editBeforeCheck, "vendor/edited")
		}
		if s.deleteBeforeCheck == body["slug"] {
			delete(s.models, s.deleteBeforeCheck)
		}
		reply(200, s.validation(body))
		return
	}
	if request.Method == http.MethodGet {
		if s.editBeforeRead == slug {
			s.put(slug, "vendor/edited")
		}
		if s.models[slug] == nil {
			reply(404, map[string]any{"message": "Not found", "code": "not_found"})
			return
		}
		reply(200, s.models[slug])
		if s.editBeforeSave == slug {
			s.put(slug, "vendor/edited")
		}
		if s.deleteBeforeSave == slug {
			delete(s.models, slug)
		}
		if s.metadataEditBeforeSave != "" {
			s.models[slug][s.metadataEditBeforeSave] = "Dashboard edit"
		}
		return
	}

	if request.Method == http.MethodPost {
		slug = body["slug"].(string)
	}
	s.writes = append(s.writes, request.Method+" "+slug)
	s.bodies = append(s.bodies, body)
	if status := s.failWrites[slug]; status != 0 {
		code := map[int]string{409: "conflict", 412: "model_comparison_required"}[status]
		reply(status, map[string]any{"message": "Refused", "code": code})
		return
	}

	switch request.Method {
	case http.MethodPost:
		s.put(slug, "")
		s.save(slug, body)
	case http.MethodPatch:
		if s.models[slug] == nil {
			reply(404, map[string]any{"message": "Not found", "code": "not_found"})
			return
		}
		if expected := body["expected_version_id"]; !s.legacy && expected != s.versionID(slug) {
			reply(409, map[string]any{"message": "The live version changed", "code": "conflict"})
			return
		}
		if !s.legacy && !s.versionOnly {
			expected, _ := body["expected_metadata"].(map[string]any)
			if _, ok := expected["description"]; !ok || expected["name"] == nil {
				reply(400, map[string]any{"message": "Missing expected metadata", "code": "bad_request"})
				return
			}
			if expected["name"] != s.models[slug]["name"] || expected["description"] != s.models[slug]["description"] {
				reply(409, map[string]any{"message": "The name or description changed", "code": "conflict"})
				return
			}
		}
		s.save(slug, body)
	}
	reply(200, map[string]any{})
}

func (s *routingServer) list(request *http.Request, reply func(int, any)) {
	slugs := []string{}
	for slug := range s.models {
		slugs = append(slugs, slug)
	}
	slices.Sort(slugs)

	start := 0
	if after := request.URL.Query().Get("after"); after != "" {
		start = slices.Index(slugs, strings.TrimPrefix(after, "agvm_")) + 1
	}
	end := min(start+2, len(slugs))
	items := []any{}
	for _, slug := range slugs[start:end] {
		items = append(items, s.models[slug])
	}
	reply(200, map[string]any{"items": items, "pagination": map[string]any{"has_more_after": end < len(slugs)}})
}

func (s *routingServer) save(slug string, body map[string]any) {
	model := s.models[slug]
	for _, key := range []string{"name", "description"} {
		if value, ok := body[key]; ok {
			model[key] = value
		}
	}
	if definition, ok := body["definition"]; ok {
		s.version++
		model["current_version"] = map[string]any{"id": fmt.Sprintf("agvv_%d", s.version), "definition": definition}
	}
}

func (s *routingServer) validation(body map[string]any) map[string]any {
	slug := body["slug"].(string)
	result := map[string]any{"valid": true, "errors": []any{}, "warnings": []any{}}
	if message := s.invalid[slug]; message != "" {
		result["valid"] = false
		result["errors"] = []any{map[string]any{"path": "rules.0.when", "message": message}}
	}
	if s.optimization {
		result["supports_optimization"] = true
	}
	if s.requestCostLimit {
		result["supports_request_cost_limit"] = true
	}
	if s.legacy {
		return result
	}

	if !s.versionOnly {
		result["supports_metadata_precondition"] = true
	}
	result["current_version_id"], result["model_changes"] = nil, nil
	if s.models[slug] == nil && !s.missing[slug] {
		return result
	}
	if s.models[slug] != nil {
		result["current_version_id"] = s.versionID(slug)
	}
	status := "passed"
	if s.missing[slug] {
		status = "missing"
	}
	result["model_changes"] = map[string]any{
		"required":        true,
		"routes":          []any{map[string]any{"rule_id": "short", "baseline_model": "vendor/large", "models": []any{map[string]any{"model": "vendor/small", "status": status, "message": "Never compared.", "comparison_id": nil}}}},
		"traffic_changes": []any{},
	}
	return result
}
