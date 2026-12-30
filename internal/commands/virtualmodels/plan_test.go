package virtualmodels

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRequestCostLimitCapabilitiesRequireAValidDefinition(t *testing.T) {
	limit := 0.05
	for _, tt := range []struct {
		name, response, missing string
	}{
		{"invalid rule", `{"valid":false,"errors":[{"path":"rules.0.id","message":"Invalid rule id Long_Context"}]}`, ""},
		{"missing request limit support", `{"valid":true,"supports_optimization":true}`, "max_estimated_request_cost_usd"},
		{"missing optimization support", `{"valid":true,"supports_request_cost_limit":true}`, "optimization"},
		{"supported", `{"valid":true,"supports_request_cost_limit":true,"supports_optimization":true}`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var result validation
			if err := json.Unmarshal([]byte(tt.response), &result); err != nil {
				t.Fatal(err)
			}
			item := &change{Action: actionCreate, document: &Document{Definition: &Definition{MaxEstimatedRequestCostUSD: &limit}}}
			item.checkCapabilities(result)
			if tt.missing == "" {
				if len(item.Errors) != 0 {
					t.Fatalf("unexpected upgrade errors: %v", item.Errors)
				}
			} else if len(item.Errors) != 1 || !strings.Contains(item.Errors[0], "support for "+tt.missing) {
				t.Fatalf("expected a warning about %s, got %v", tt.missing, item.Errors)
			}
		})
	}
}
