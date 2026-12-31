package iactool

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const otherHash = "1111111111111111111111111111111111111111111111111111111111111111"

func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	buffer := &bytes.Buffer{}
	writer := zip.NewWriter(buffer)
	for name, content := range files {
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetMode(0o755)
		file, err := writer.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(file, content)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func releaseOf(platform string, content []byte) *Release {
	hash := sha256.Sum256(content)
	return &Release{Version: "1.0.0", Files: map[string]string{platform: hex.EncodeToString(hash[:]), "plan9_arm": otherHash}}
}

func newInstaller(t *testing.T) (installer *Installer, downloads *atomic.Int32) {
	t.Helper()
	installer, err := New(io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	openTofu := zipOf(t, map[string]string{installer.binaryName(): "binary", "LICENSE": "MPL"})
	provider := zipOf(t, map[string]string{"terraform-provider-metorial_v1.0.0": "#!/bin/sh\n"})

	downloads = &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downloads.Add(1)
		switch r.URL.Path {
		case "/tofu/1.0.0/" + installer.Platform:
			_, _ = w.Write(openTofu)
		case "/provider/1.0.0/" + installer.Platform:
			_, _ = w.Write(provider)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	installer.Folder = filepath.Join(t.TempDir(), "tools")
	installer.openTofuURL = server.URL + "/tofu/%s/%s"
	installer.providerURL = server.URL + "/provider/%s/%s"
	installer.Pins = Pins{OpenTofu: releaseOf(installer.Platform, openTofu), Provider: releaseOf(installer.Platform, provider)}
	return installer, downloads
}

func TestPinsHaveEveryPlatformOfTheCLI(t *testing.T) {
	installer, err := New(io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	for _, platform := range []string{"darwin_amd64", "darwin_arm64", "linux_amd64", "linux_arm64", "windows_amd64", "windows_arm64"} {
		if installer.Platform = platform; !installer.CanInstallOpenTofu() {
			t.Errorf("no OpenTofu for %s", platform)
		}
		if installer.Pins.Provider != nil && !installer.HasProvider() {
			t.Errorf("no provider for %s", platform)
		}
	}
}

func TestOpenTofuIsDownloadedOnce(t *testing.T) {
	installer, downloads := newInstaller(t)
	old := filepath.Join(installer.Folder, "opentofu", "0.9.0")
	if err := os.MkdirAll(old, 0o755); err != nil {
		t.Fatal(err)
	}
	if installer.HasOpenTofu() {
		t.Error("an empty folder counts as installed")
	}

	group := sync.WaitGroup{}
	for range 5 {
		group.Go(func() {
			path, err := installer.OpenTofu(t.Context())
			if err != nil {
				t.Error(err)
				return
			}
			if data, _ := os.ReadFile(path); string(data) != "binary" {
				t.Errorf("%s has %q", path, data)
			}
		})
	}
	group.Wait()

	if downloads.Load() != 1 {
		t.Errorf("downloaded %d times", downloads.Load())
	}
	if !installer.HasOpenTofu() {
		t.Error("it doesn't count as installed")
	}
	if _, err := os.Stat(old); err == nil {
		t.Error("the old version is still there")
	}
	entries, _ := os.ReadDir(filepath.Join(installer.Folder, "opentofu", "1.0.0"))
	if len(entries) != 2 {
		t.Errorf("wanted the binary and its license, got %v", entries)
	}
}

func TestWrongChecksumIsNotUsed(t *testing.T) {
	installer, _ := newInstaller(t)
	installer.Pins.OpenTofu.Files[installer.Platform] = otherHash

	_, err := installer.OpenTofu(t.Context())
	if err == nil || !strings.Contains(err.Error(), "isn't used") {
		t.Errorf("got %v", err)
	}
	if installer.HasOpenTofu() {
		t.Error("it was installed anyway")
	}
}

func TestMissingRelease(t *testing.T) {
	installer, _ := newInstaller(t)
	installer.Pins.OpenTofu.Version = "2.0.0"
	if _, err := installer.OpenTofu(t.Context()); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("got %v", err)
	}
}

func TestLockProvider(t *testing.T) {
	installer, _ := newInstaller(t)
	file := filepath.Join(t.TempDir(), ".terraform.lock.hcl")
	other := "provider \"registry.opentofu.org/hashicorp/null\" {\n  version = \"3.0.0\"\n  hashes = [\n    \"h1:x\",\n  ]\n}\n"
	ours := "provider \"registry.opentofu.org/metorial/metorial\" {\n  version = \"0.9.0\"\n  hashes = [\n    \"h1:old\",\n  ]\n}\n"
	if err := os.WriteFile(file, []byte("# Comment\n\n"+ours+"\n"+other), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := installer.LockProvider(file, true); err != nil {
		t.Fatal(err)
	}
	first, _ := os.ReadFile(file)
	for _, wanted := range []string{"# Comment", other, `version = "1.0.0"`, "zh:" + otherHash, "zh:" + installer.Pins.Provider.Files[installer.Platform]} {
		if !strings.Contains(string(first), wanted) {
			t.Errorf("%q is missing in\n%s", wanted, first)
		}
	}
	if strings.Contains(string(first), "h1:old") {
		t.Errorf("the old version is still there:\n%s", first)
	}

	if err := installer.LockProvider(file, true); err != nil {
		t.Fatal(err)
	}
	if second, _ := os.ReadFile(file); string(second) != string(first) {
		t.Errorf("changed again:\n%s", second)
	}
}

// Runs the real init, because only that shows whether folder and lock file are what it expects.
func TestInitUsesTheProvider(t *testing.T) {
	for name, isOpenTofu := range map[string]bool{"tofu": true, "terraform": false} {
		t.Run(name, func(t *testing.T) {
			binary, err := exec.LookPath(name)
			if err != nil {
				t.Skip(name + " isn't installed")
			}
			installer, _ := newInstaller(t)
			folder, err := installer.Provider(t.Context(), isOpenTofu)
			if err != nil {
				t.Fatal(err)
			}

			project := t.TempDir()
			lock := filepath.Join(project, ".terraform.lock.hcl")
			config := `{"terraform":{"required_providers":{"metorial":{"source":"metorial/metorial","version":"~> 1.0"}}}}`
			if err := os.WriteFile(filepath.Join(project, "main.tf.json"), []byte(config), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := installer.LockProvider(lock, isOpenTofu); err != nil {
				t.Fatal(err)
			}

			for range 2 {
				command := exec.Command(binary, "init", "-input=false", "-no-color", "-plugin-dir="+folder)
				command.Dir = project
				command.Env = append(os.Environ(), "TF_CLI_CONFIG_FILE="+os.DevNull)
				if output, err := command.CombinedOutput(); err != nil {
					t.Fatalf("%v\n%s", err, output)
				}
				// Another platform takes its checksum from the same file.
				if data, _ := os.ReadFile(lock); !strings.Contains(string(data), "zh:"+otherHash) {
					t.Errorf("the other platforms are gone:\n%s", data)
				}
				if err := os.RemoveAll(filepath.Join(project, ".terraform")); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
