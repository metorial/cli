package iac

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/metorial/cli/internal/iac"
)

const defaultStem = "metorial"

var defaultFiles = []string{"metorial.yaml", "metorial.yml", "metorial.json", "metorial.config.ts"}

// project is one config and the places that belong to it. Each config next to it has its own.
type project struct {
	name   string
	file   string
	folder string
	// workFolder is where Terraform runs. It can be deleted at any time, so the state isn't in it.
	workFolder string
	statePath  string
}

func openProject(name string) (*project, error) {
	if name == "" {
		var err error
		if name, err = findConfig(); err != nil {
			return nil, err
		}
	}

	info, err := os.Stat(name)
	if err != nil {
		return nil, fmt.Errorf("metorial: can't open the config: %w", err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("metorial: %s is a folder. Name the config in it.", name)
	}
	stem := filepath.Base(name)
	switch extension := strings.ToLower(filepath.Ext(name)); {
	case strings.HasSuffix(strings.ToLower(name), ".tf.json"):
		return nil, fmt.Errorf("metorial: %s is a Terraform file, not a Metorial config.", name)
	case extension == ".yaml" || extension == ".yml" || extension == ".json" || extension == ".ts":
		stem = stem[:len(stem)-len(extension)]
	default:
		return nil, fmt.Errorf("metorial: %s must be a .yaml, .yml, .json or .ts file.", name)
	}
	stem = strings.TrimSuffix(stem, ".config")
	if strings.Trim(stem, ".") == "" || strings.ContainsAny(stem, "${}%") {
		return nil, fmt.Errorf("metorial: %s can't be used as a name for a config. Rename the file.", name)
	}

	file, err := filepath.Abs(name)
	if err != nil {
		return nil, err
	}
	folder := filepath.Dir(file)
	workFolder := filepath.Join(folder, ".metorial")
	if stem != defaultStem {
		workFolder = filepath.Join(workFolder, stem)
	}
	return &project{
		name:       name,
		file:       file,
		folder:     folder,
		workFolder: workFolder,
		statePath:  filepath.Join(folder, stem+".tfstate"),
	}, nil
}

func findConfig() (string, error) {
	var found []string
	for _, name := range defaultFiles {
		if _, err := os.Stat(name); err == nil {
			found = append(found, name)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("metorial: can't open the config: %w", err)
		}
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("metorial: there is no %s in this folder.\nCreate one or name it with --file.", strings.Join(defaultFiles, ", "))
	case 1:
		return found[0], nil
	}
	return "", fmt.Errorf("metorial: this folder has %s. Choose one with --file.", strings.Join(found, " and "))
}

func (p *project) translate(ctx context.Context, stderr io.Writer, outputFolder, statePath string) (*iac.Result, error) {
	document, err := p.read(ctx, stderr)
	if err != nil {
		return nil, describeProblems(err)
	}
	spec, err := iac.DefaultSpec()
	if err != nil {
		return nil, err
	}
	result, err := iac.Translate(document, spec, iac.Options{ConfigDir: p.folder, OutputDir: outputFolder, StatePath: statePath})
	return result, describeProblems(err)
}

func (p *project) read(ctx context.Context, stderr io.Writer) (*iac.Document, error) {
	if strings.EqualFold(filepath.Ext(p.file), ".ts") {
		data, err := p.runTypeScript(ctx, stderr)
		if err != nil {
			return nil, err
		}
		return iac.ParseGenerated(p.name, data)
	}

	data, err := os.ReadFile(p.file)
	if err != nil {
		return nil, fmt.Errorf("metorial: can't read the config: %w", err)
	}
	return iac.Parse(p.name, data)
}

func (p *project) runTypeScript(ctx context.Context, stderr io.Writer) ([]byte, error) {
	npx, err := exec.LookPath("npx")
	if err != nil {
		return nil, errors.New("metorial: a TypeScript config needs Node.js with npx. Install it from https://nodejs.org.")
	}

	// --no keeps npx from downloading the package if it isn't installed.
	command := exec.CommandContext(ctx, npx, "--no", "@metorial/iac", "synth", p.file)
	command.Dir = p.folder
	command.Stderr = stderr
	output, err := command.Output()
	if err != nil {
		return nil, fmt.Errorf("metorial: can't run %s: %w\nIf @metorial/iac isn't installed, run \"npm install --save-dev @metorial/iac\".", p.name, err)
	}
	return output, nil
}

func describeProblems(err error) error {
	problems := iac.Problems{}
	if !errors.As(err, &problems) {
		return err
	}
	if len(problems) == 1 {
		return fmt.Errorf("metorial: the config has a problem.\n%w", err)
	}
	return fmt.Errorf("metorial: the config has %d problems.\n%w", len(problems), err)
}
