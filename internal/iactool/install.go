// Package iactool downloads what `iac` runs: OpenTofu and Metorial's provider for it. Versions and
// checksums are part of the CLI, so nothing else can be installed. `go run ./internal/iactool/pin`
// changes them.
package iactool

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/gofrs/flock"
	"github.com/metorial/cli/internal/config"
)

const (
	downloadTimeout = 15 * time.Minute
	lockTimeout     = 100 * time.Millisecond

	openTofuURL = "https://github.com/opentofu/opentofu/releases/download/v%[1]s/tofu_%[1]s_%[2]s.zip"
	providerURL = "https://github.com/metorial/terraform-provider-metorial/releases/download/v%[1]s/terraform-provider-metorial_%[1]s_%[2]s.zip"
)

//go:embed pins.json
var embeddedPins []byte

// Release is one version with the SHA-256 of its zip for each platform, such as `linux_amd64`.
type Release struct {
	Version string            `json:"version"`
	Files   map[string]string `json:"files"`
}

type Pins struct {
	OpenTofu *Release `json:"opentofu"`
	// Provider is null until its first release. Then OpenTofu and Terraform look for it in their registry.
	Provider *Release `json:"provider"`
}

type Installer struct {
	Pins     Pins
	Platform string
	// Folder has everything that was downloaded. It can be deleted at any time.
	Folder string
	Stderr io.Writer

	openTofuURL string
	providerURL string
}

func New(stderr io.Writer) (*Installer, error) {
	pins := Pins{}
	if err := json.Unmarshal(embeddedPins, &pins); err != nil {
		return nil, fmt.Errorf("metorial: the versions of OpenTofu can't be read: %w", err)
	}
	folder, err := config.DefaultCLIDir()
	if err != nil {
		return nil, err
	}
	return &Installer{
		Pins:        pins,
		Platform:    runtime.GOOS + "_" + runtime.GOARCH,
		Folder:      filepath.Join(folder, "tools"),
		Stderr:      stderr,
		openTofuURL: openTofuURL,
		providerURL: providerURL,
	}, nil
}

func (i *Installer) hasRelease(release *Release) bool {
	return release != nil && release.Files[i.Platform] != ""
}

// CanInstallOpenTofu is false on platforms that OpenTofu has no build for.
func (i *Installer) CanInstallOpenTofu() bool {
	return i.hasRelease(i.Pins.OpenTofu)
}

// HasOpenTofu says whether any version was downloaded before.
func (i *Installer) HasOpenTofu() bool {
	found, _ := filepath.Glob(filepath.Join(i.Folder, "opentofu", "*", i.binaryName()))
	return len(found) > 0
}

func (i *Installer) binaryName() string {
	if runtime.GOOS == "windows" {
		return "tofu.exe"
	}
	return "tofu"
}

// OpenTofu returns the path of the binary and downloads it if it isn't there yet.
func (i *Installer) OpenTofu(ctx context.Context) (string, error) {
	release := i.Pins.OpenTofu
	folder := filepath.Join(i.Folder, "opentofu", release.Version)
	binary := filepath.Join(folder, i.binaryName())

	err := i.once(ctx, binary, func() error {
		archive := filepath.Join(folder, "tofu.zip")
		defer os.Remove(archive)
		if err := i.download(ctx, "OpenTofu", i.openTofuURL, release, archive); err != nil {
			return err
		}
		if err := extract(archive, "LICENSE", filepath.Join(folder, "LICENSE"), 0o644); err != nil {
			return err
		}
		return extract(archive, i.binaryName(), binary, 0o755)
	})
	if err != nil {
		return "", err
	}
	i.removeOthers(folder)
	return binary, nil
}

// once runs `install` unless the file is there. Only one process at a time does it.
func (i *Installer) once(ctx context.Context, file string, install func() error) error {
	if _, err := os.Stat(file); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return fmt.Errorf("metorial: can't create %s: %w", filepath.Dir(file), err)
	}

	lock := flock.New(filepath.Join(i.Folder, ".lock"))
	if _, err := lock.TryLockContext(ctx, lockTimeout); err != nil {
		return fmt.Errorf("metorial: can't lock %s: %w", i.Folder, err)
	}
	defer lock.Unlock()

	if _, err := os.Stat(file); err == nil {
		return nil
	}
	return install()
}

// removeOthers deletes earlier versions. One that still runs on Windows stays until the next time.
func (i *Installer) removeOthers(folder string) {
	entries, _ := os.ReadDir(filepath.Dir(folder))
	for _, entry := range entries {
		if entry.Name() != filepath.Base(folder) {
			_ = os.RemoveAll(filepath.Join(filepath.Dir(folder), entry.Name()))
		}
	}
}

// download saves the zip for this platform, but only if its checksum is the one the CLI knows.
func (i *Installer) download(ctx context.Context, name, address string, release *Release, target string) error {
	address = fmt.Sprintf(address, release.Version, i.Platform)
	fail := func(err error) error {
		return fmt.Errorf("metorial: can't download %s from %s: %w", name, address, err)
	}

	ctx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return fail(err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return fail(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fail(errors.New(response.Status))
	}

	size := ""
	if response.ContentLength > 0 {
		size = fmt.Sprintf(" (%d MB)", max(response.ContentLength/1_000_000, 1))
	}
	_, _ = fmt.Fprintf(i.Stderr, "Downloading %s %s%s...\n", name, release.Version, size)

	partial, err := os.CreateTemp(filepath.Dir(target), ".download-*")
	if err != nil {
		return fail(err)
	}
	defer os.Remove(partial.Name())
	hash := sha256.New()
	_, err = io.Copy(io.MultiWriter(partial, hash), response.Body)
	if err = errors.Join(err, partial.Close()); err != nil {
		return fail(err)
	}
	if found := hex.EncodeToString(hash.Sum(nil)); found != release.Files[i.Platform] {
		return fail(fmt.Errorf("the file has the checksum %s instead of %s, so it isn't used", found, release.Files[i.Platform]))
	}
	return os.Rename(partial.Name(), target)
}

// extract writes one file of a zip. It only gets its name once it is complete.
func extract(archive, name, target string, mode os.FileMode) error {
	reader, err := zip.OpenReader(archive)
	if err != nil {
		return fmt.Errorf("metorial: can't unpack %s: %w", archive, err)
	}
	defer reader.Close()
	source, err := reader.Open(name)
	if err != nil {
		return fmt.Errorf("metorial: can't unpack %s: %w", archive, err)
	}
	defer source.Close()

	partial, err := os.CreateTemp(filepath.Dir(target), ".unpack-*")
	if err != nil {
		return err
	}
	defer os.Remove(partial.Name())
	_, err = io.Copy(partial, source)
	if err = errors.Join(err, partial.Chmod(mode), partial.Close()); err != nil {
		return fmt.Errorf("metorial: can't write %s: %w", target, err)
	}
	return os.Rename(partial.Name(), target)
}
