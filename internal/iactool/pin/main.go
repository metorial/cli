// Command pin changes the versions that the CLI downloads. It needs gpg, and checks the signature of
// the checksums before it takes them over.
//
//	go run ./internal/iactool/pin -opentofu 1.13.14
//	go run ./internal/iactool/pin -provider 1.0.0 -provider-key key.asc -provider-fingerprint <fingerprint>
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/metorial/cli/internal/iactool"
)

const (
	pinsFile            = "internal/iactool/pins.json"
	openTofuKey         = "https://get.opentofu.org/opentofu.asc"
	openTofuFingerprint = "E3E6E43D84CB852EADB0051D0C0AF313E5FD9F80"
	openTofuSums        = "https://github.com/opentofu/opentofu/releases/download/v%[1]s/tofu_%[1]s_SHA256SUMS"
	providerSums        = "https://github.com/metorial/terraform-provider-metorial/releases/download/v%[1]s/terraform-provider-metorial_%[1]s_SHA256SUMS"
)

func main() {
	openTofu := flag.String("opentofu", "", "version of OpenTofu")
	provider := flag.String("provider", "", "version of the provider")
	providerKey := flag.String("provider-key", "", "file with the public key of the provider's releases")
	providerFingerprint := flag.String("provider-fingerprint", "", "fingerprint of that key")
	flag.Parse()

	if err := run(*openTofu, *provider, *providerKey, *providerFingerprint); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(openTofu, provider, providerKey, providerFingerprint string) error {
	data, err := os.ReadFile(pinsFile)
	if err != nil {
		return fmt.Errorf("run it in the folder of the CLI: %w", err)
	}
	pins := iactool.Pins{}
	if err := json.Unmarshal(data, &pins); err != nil {
		return err
	}

	if openTofu != "" {
		key, err := fetch(openTofuKey)
		if err != nil {
			return err
		}
		if pins.OpenTofu, err = release(openTofu, openTofuSums, ".gpgsig", key, openTofuFingerprint); err != nil {
			return err
		}
	}
	if provider != "" {
		if providerKey == "" || providerFingerprint == "" {
			return errors.New("-provider needs -provider-key and -provider-fingerprint")
		}
		key, err := os.ReadFile(providerKey)
		if err != nil {
			return err
		}
		if pins.Provider, err = release(provider, providerSums, ".sig", key, providerFingerprint); err != nil {
			return err
		}
	}

	if data, err = json.MarshalIndent(pins, "", "  "); err != nil {
		return err
	}
	return os.WriteFile(pinsFile, append(data, '\n'), 0o644)
}

var zipLine = regexp.MustCompile(`(?m)^([0-9a-f]{64})\s+\*?\S+?_([a-z]+_[a-z0-9]+)\.zip$`)

func release(version, address, signatureSuffix string, key []byte, fingerprint string) (*iactool.Release, error) {
	address = fmt.Sprintf(address, version)
	sums, err := fetch(address)
	if err != nil {
		return nil, err
	}
	signature, err := fetch(address + signatureSuffix)
	if err != nil {
		return nil, err
	}
	if err := verify(sums, signature, key, fingerprint); err != nil {
		return nil, fmt.Errorf("the signature of %s is wrong: %w", address, err)
	}

	result := &iactool.Release{Version: version, Files: map[string]string{}}
	for _, line := range zipLine.FindAllStringSubmatch(string(sums), -1) {
		result.Files[line[2]] = line[1]
	}
	if len(result.Files) == 0 {
		return nil, fmt.Errorf("%s has no zip files", address)
	}
	return result, nil
}

func verify(content, signature, key []byte, fingerprint string) error {
	folder, err := os.MkdirTemp("", "pin")
	if err != nil {
		return err
	}
	defer os.RemoveAll(folder)

	path := func(name string) string { return filepath.Join(folder, name) }
	for name, data := range map[string][]byte{"content": content, "signature": signature, "key": key} {
		if err := os.WriteFile(path(name), data, 0o600); err != nil {
			return err
		}
	}
	gpg := func(args ...string) (string, error) {
		command := exec.Command("gpg", append([]string{"--homedir", folder, "--batch", "--status-fd", "1"}, args...)...)
		output, err := command.Output()
		return string(output), err
	}
	if _, err := gpg("--import", path("key")); err != nil {
		return fmt.Errorf("the key can't be read: %w", err)
	}
	output, err := gpg("--verify", path("signature"), path("content"))
	if err != nil {
		return err
	}
	// The last value of VALIDSIG is the fingerprint of the primary key.
	for line := range strings.Lines(output) {
		fields := strings.Fields(line)
		if len(fields) > 2 && fields[1] == "VALIDSIG" && fields[len(fields)-1] == strings.ReplaceAll(fingerprint, " ", "") {
			return nil
		}
	}
	return errors.New("it was made with another key")
}

func fetch(address string) ([]byte, error) {
	response, err := http.Get(address)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", address, response.Status)
	}
	return io.ReadAll(response.Body)
}
