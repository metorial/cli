package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNormalizeBaseURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "bare host", input: "api.metorial.com", want: "https://api.metorial.com"},
		{name: "full url", input: "https://api.metorial.com", want: "https://api.metorial.com"},
		{name: "drop query", input: "https://api.metorial.com/?x=1", want: "https://api.metorial.com"},
		{name: "keep a base path", input: "https://metorial.acme.com/v1/?x=1#y", want: "https://metorial.acme.com/v1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := NormalizeBaseURL(tt.input)
			if err != nil {
				t.Fatalf("NormalizeBaseURL() error = %v", err)
			}

			if got.String() != tt.want {
				t.Fatalf("NormalizeBaseURL() = %q, want %q", got.String(), tt.want)
			}
		})
	}

	for _, invalid := range []string{
		" ",
		"https://private:secret@",
		"https://private:secret@:443",
		"https://private:secret@api.example.com:port",
		"https://private:secret@api.example.com/%zz",
	} {
		got, err := NormalizeBaseURL(invalid)
		if err == nil || got != nil || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "secret") {
			t.Fatalf("NormalizeBaseURL() = %v, %v, want a redacted error", got, err)
		}
	}
}

func TestAPIHostErrorIdentifiesSource(t *testing.T) {
	invalid := "https://private:secret@api.example.com:port"
	profile := &Profile{APIHost: invalid}

	for _, tt := range []struct {
		flag    string
		env     string
		profile *Profile
		source  string
	}{
		{invalid, invalid, profile, "--api-host"},
		{"", invalid, profile, EnvAPIHost},
		{"", "", profile, "profile"},
		{"", "", nil, "settings.default_api_host in config.json"},
	} {
		t.Run(tt.source, func(t *testing.T) {
			t.Setenv(EnvAPIHost, tt.env)
			_, err := ResolveAPIHostWithProfile(tt.flag, tt.profile, invalid)
			if err == nil || !strings.Contains(err.Error(), tt.source) || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "secret") {
				t.Fatalf("got %v, want only the setting name %q", err, tt.source)
			}
		})
	}
}

func TestSameServer(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		a    string
		b    string
		want bool
	}{
		{name: "same host", a: "https://metorial.acme.com", b: "https://metorial.acme.com", want: true},
		{name: "same host with a base path", a: "https://metorial.acme.com", b: "https://metorial.acme.com/v1", want: true},
		{name: "different port", a: "https://metorial.acme.com", b: "https://metorial.acme.com:8443", want: false},
		{name: "different scheme", a: "https://metorial.acme.com", b: "http://metorial.acme.com", want: false},
		{name: "different host", a: "https://metorial.acme.com", b: "https://api.metorial.com", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			a, err := NormalizeBaseURL(tt.a)
			if err != nil {
				t.Fatalf("NormalizeBaseURL(%q) error = %v", tt.a, err)
			}
			b, err := NormalizeBaseURL(tt.b)
			if err != nil {
				t.Fatalf("NormalizeBaseURL(%q) error = %v", tt.b, err)
			}

			if got := SameServer(a, b); got != tt.want {
				t.Fatalf("SameServer(%q, %q) = %v, want %v", tt.a, tt.b, got, tt.want)
			}
		})
	}
}

func TestStoreRoundTrip(t *testing.T) {
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)

	store, err := OpenStore()
	if err != nil {
		t.Fatalf("OpenStore() error = %v", err)
	}

	profile := Profile{
		ID:           ProfileID("org_123", "usr_456"),
		Name:         "demo-org",
		APIHost:      "https://api.metorial.com",
		ClientID:     "client_123",
		AccessToken:  "access_123",
		RefreshToken: "refresh_123",
		ExpiresAt:    time.Now().UTC().Add(time.Hour),
		OrgID:        "org_123",
		OrgName:      "Demo Org",
		UserID:       "usr_456",
		UserEmail:    "demo@example.com",
	}

	if err := store.UpsertProfile(profile, true); err != nil {
		t.Fatalf("UpsertProfile() error = %v", err)
	}

	reloaded, err := OpenStore()
	if err != nil {
		t.Fatalf("OpenStore() reload error = %v", err)
	}

	current, ok := reloaded.CurrentProfile()
	if !ok {
		t.Fatalf("CurrentProfile() = missing, want present")
	}

	if current.ID != profile.ID {
		t.Fatalf("CurrentProfile().ID = %q, want %q", current.ID, profile.ID)
	}

	if current.AccessToken != profile.AccessToken {
		t.Fatalf("CurrentProfile().AccessToken = %q, want %q", current.AccessToken, profile.AccessToken)
	}

	if len(reloaded.SortedProfiles()) != 1 {
		t.Fatalf("SortedProfiles() len = %d, want 1", len(reloaded.SortedProfiles()))
	}

	if err := reloaded.UpdateSettings(func(settings *Settings) {
		settings.DefaultAPIHost = "https://api.example.com"
		settings.DefaultFormat = "json"
	}); err != nil {
		t.Fatalf("UpdateSettings() error = %v", err)
	}

	reloadedAfterSettings, err := OpenStore()
	if err != nil {
		t.Fatalf("OpenStore() after settings error = %v", err)
	}

	if reloadedAfterSettings.Settings().DefaultAPIHost != "https://api.example.com" {
		t.Fatalf("Settings().DefaultAPIHost = %q, want %q", reloadedAfterSettings.Settings().DefaultAPIHost, "https://api.example.com")
	}
	if reloadedAfterSettings.Settings().DefaultFormat != "json" {
		t.Fatalf("Settings().DefaultFormat = %q, want %q", reloadedAfterSettings.Settings().DefaultFormat, "json")
	}
}

func TestResolveAPIHostWithDefault(t *testing.T) {
	t.Parallel()

	got, err := ResolveAPIHostWithDefault("", "https://api.example.com")
	if err != nil {
		t.Fatalf("ResolveAPIHostWithDefault() error = %v", err)
	}

	if got.String() != "https://api.example.com" {
		t.Fatalf("ResolveAPIHostWithDefault() = %q, want %q", got.String(), "https://api.example.com")
	}
}

func TestProjectStoreRoundTrip(t *testing.T) {
	t.Parallel()

	projectDir := t.TempDir()

	store, err := OpenProjectStore(projectDir)
	if err != nil {
		t.Fatalf("OpenProjectStore() error = %v", err)
	}

	if err := store.SetSelectedInstance("profile:https://api.metorial.com:org:user", "inst_123"); err != nil {
		t.Fatalf("SetSelectedInstance() error = %v", err)
	}

	reloaded, err := OpenProjectStore(projectDir)
	if err != nil {
		t.Fatalf("OpenProjectStore() reload error = %v", err)
	}

	instanceID, ok := reloaded.SelectedInstance("profile:https://api.metorial.com:org:user")
	if !ok {
		t.Fatalf("SelectedInstance() = missing, want present")
	}

	if instanceID != "inst_123" {
		t.Fatalf("SelectedInstance() = %q, want %q", instanceID, "inst_123")
	}
}

func TestLegacyProfilesDefaultToOrganizationMember(t *testing.T) {
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)

	path, err := DefaultConfigPath()
	if err != nil {
		t.Fatalf("DefaultConfigPath() error = %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	legacy := `{"version":1,"current_profile_id":"org_1:usr_1","profiles":{"org_1:usr_1":{"id":"org_1:usr_1","name":"legacy","org_id":"org_1","user_id":"usr_1"}}}`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	store, err := OpenStore()
	if err != nil {
		t.Fatalf("OpenStore() error = %v", err)
	}

	current, ok := store.CurrentProfile()
	if !ok || current.Name != "legacy" {
		t.Fatalf("CurrentProfile() = %+v, %v, want legacy", current, ok)
	}
	if current.Subject() != SubjectTypeOrganizationMember {
		t.Fatalf("Subject() = %q, want %q", current.Subject(), SubjectTypeOrganizationMember)
	}
	if _, ok := store.CurrentProfileFor(SubjectTypeConsumer); ok {
		t.Fatalf("CurrentProfileFor(consumer) should be empty for a legacy config")
	}
	if got := len(store.SortedProfilesFor(SubjectTypeConsumer)); got != 0 {
		t.Fatalf("SortedProfilesFor(consumer) = %d profiles, want 0", got)
	}
}

func TestProfilesAreSeparatedBySubject(t *testing.T) {
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)

	store, err := OpenStore()
	if err != nil {
		t.Fatalf("OpenStore() error = %v", err)
	}

	member := Profile{Name: "member", OrgID: "org_1", UserID: "usr_1"}
	consumer := Profile{Name: "consumer", SubjectType: SubjectTypeConsumer, InstanceID: "ins_1", ConsumerProfileID: "cpr_1"}
	if err := store.UpsertProfile(member, true); err != nil {
		t.Fatalf("UpsertProfile(member) error = %v", err)
	}
	if err := store.UpsertProfile(consumer, true); err != nil {
		t.Fatalf("UpsertProfile(consumer) error = %v", err)
	}

	currentMember, ok := store.CurrentProfileFor(SubjectTypeOrganizationMember)
	if !ok || currentMember.ID != ProfileID("org_1", "usr_1") {
		t.Fatalf("CurrentProfileFor(member) = %+v, %v", currentMember, ok)
	}
	currentConsumer, ok := store.CurrentProfileFor(SubjectTypeConsumer)
	if !ok || currentConsumer.ID != ProfileID("ins_1", "cpr_1") {
		t.Fatalf("CurrentProfileFor(consumer) = %+v, %v", currentConsumer, ok)
	}

	if _, err := store.RemoveProfile(currentConsumer.ID); err != nil {
		t.Fatalf("RemoveProfile() error = %v", err)
	}
	if _, ok := store.CurrentProfileFor(SubjectTypeConsumer); ok {
		t.Fatalf("CurrentProfileFor(consumer) should be empty after removing the only consumer profile")
	}
	if _, ok := store.CurrentProfile(); !ok {
		t.Fatalf("removing a consumer profile should not reset the member profile")
	}
}
