package virtualmodels

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/metorial/cli/internal/config"
)

func TestInstancePathOnEveryOperation(t *testing.T) {
	for _, tt := range []struct {
		name, instanceID, path string
	}{
		{"key only", "", "/ai-gateway/virtual-models"},
		{"instance ID", "ins_stage", "/instances/ins_stage/ai-gateway/virtual-models"},
		{"slug", "qa-team", "/instances/qa-team/ai-gateway/virtual-models"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != tt.path && !strings.HasPrefix(r.URL.Path, tt.path+"/") {
					t.Errorf("unexpected instance path for %s: %s", r.Method, r.URL.Path)
				}
				if id := r.Header.Get("Metorial-Instance-Id"); id != tt.instanceID {
					t.Errorf("instance header = %q, want %q", id, tt.instanceID)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte("{}"))
			}))
			defer server.Close()

			host, err := url.Parse(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			api, err := newClient(config.Runtime{
				APIHost: server.URL, APIHostURL: host, APIKey: "metorial_sk_test", InstanceID: tt.instanceID,
			})
			if err != nil {
				t.Fatal(err)
			}

			doc := &Document{Slug: "qa"}
			if _, err := api.list(); err != nil {
				t.Fatal(err)
			}
			if _, err := api.validate(doc); err != nil {
				t.Fatal(err)
			}
			if err := api.create(doc); err != nil {
				t.Fatal(err)
			}
			if _, err := api.get("agvm_test"); err != nil {
				t.Fatal(err)
			}
			if err := api.update("agvm_test", map[string]any{"name": "QA"}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRejectInvalidInstancePathSegment(t *testing.T) {
	for _, value := range []string{" ", ".", "..", "one/two", "one\\two"} {
		if _, err := newClient(config.Runtime{InstanceID: value}); err == nil {
			t.Errorf("expected an error for instance %q", value)
		}
	}
}
