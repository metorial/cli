package iactool

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	openTofuRegistry  = "registry.opentofu.org"
	terraformRegistry = "registry.terraform.io"
	providerName      = "metorial/metorial"
)

// HasProvider says whether this CLI comes with a version of the provider.
func (i *Installer) HasProvider() bool {
	return i.hasRelease(i.Pins.Provider)
}

// ProviderVersion is empty if the registry decides.
func (i *Installer) ProviderVersion() string {
	if !i.HasProvider() {
		return ""
	}
	return i.Pins.Provider.Version
}

// Provider downloads the provider if it isn't there yet, and returns the folder for `init -plugin-dir`.
func (i *Installer) Provider(ctx context.Context, isOpenTofu bool) (string, error) {
	release := i.Pins.Provider
	folder := filepath.Join(i.Folder, "provider", release.Version)
	name := fmt.Sprintf("terraform-provider-metorial_%s_%s.zip", release.Version, i.Platform)
	archive := filepath.Join(folder, filepath.FromSlash(address(isOpenTofu)), name)

	err := i.once(ctx, archive, func() error {
		return i.download(ctx, "the Metorial provider", i.providerURL, release, archive)
	})
	if err != nil {
		return "", err
	}
	i.removeOthers(folder)
	return folder, nil
}

func address(isOpenTofu bool) string {
	if isOpenTofu {
		return openTofuRegistry + "/" + providerName
	}
	return terraformRegistry + "/" + providerName
}

var (
	lockBlock   = regexp.MustCompile(`(?ms)^provider "([^"]+)" \{\n.*?^\}\n?`)
	lockVersion = regexp.MustCompile(`(?m)^\s*version\s*=\s*"([^"]+)"`)
)

// LockProvider writes the provider into the lock file with the checksums for all platforms. From a
// folder, init would only add the one it runs on, and the file couldn't be shared.
func (i *Installer) LockProvider(file string, isOpenTofu bool) error {
	data, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("metorial: can't read %s: %w", file, err)
	}
	text, release := string(data), i.Pins.Provider

	for _, block := range lockBlock.FindAllStringSubmatch(text, -1) {
		if block[1] != address(isOpenTofu) {
			continue
		}
		version := lockVersion.FindStringSubmatch(block[0])
		if version != nil && version[1] == release.Version && strings.Contains(block[0], `"zh:`+release.Files[i.Platform]+`"`) {
			return nil
		}
		text = strings.Replace(text, block[0], "", 1)
	}

	hashes := make([]string, 0, len(release.Files))
	for _, hash := range release.Files {
		hashes = append(hashes, fmt.Sprintf("    %q,\n", "zh:"+hash))
	}
	slices.Sort(hashes)
	if text = strings.TrimRight(text, "\n"); text != "" {
		text += "\n\n"
	}
	text += fmt.Sprintf("provider %q {\n  version = %q\n  hashes = [\n%s  ]\n}\n",
		address(isOpenTofu), release.Version, strings.Join(hashes, ""))

	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		return fmt.Errorf("metorial: can't write %s: %w", file, err)
	}
	return nil
}
