package virtualmodels

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// baseline is the folder as it was at the last applied commit.
type baseline struct {
	root     string
	commit   string
	blobs    map[string]string
	hasFiles bool
}

func readBaseline(ctx context.Context, folder, ref string) (*baseline, error) {
	root, prefix, err := workTree(folder)
	if err != nil {
		return nil, err
	}

	commit, err := git(ctx, root, "rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}")
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 || len(commit) != 0 || len(exit.Stderr) != 0 {
			return nil, err
		}
		return nil, fmt.Errorf("metorial: can't find the commit %s for --base in the repository of %s.\nIn CI, check out the full history. For a first deployment to an empty instance, omit --base. Use apply --overwrite <slug> only after reviewing the live model.", show(ref), show(folder))
	}
	result := &baseline{root: root, commit: strings.TrimSpace(string(commit)), blobs: map[string]string{}}

	tree, err := git(ctx, root, "ls-tree", "-z", "-l", result.commit, "--", "./"+prefix)
	if err != nil {
		return nil, err
	}
	for _, entry := range strings.Split(string(tree), "\x00") {
		details, name, ok := strings.Cut(entry, "\t")
		parts := strings.Fields(details)
		name, inFolder := strings.CutPrefix(name, prefix)
		slug, isFile := strings.CutSuffix(name, fileExtension)
		if !ok || !inFolder || !isFile || len(parts) != 4 || !slugPattern.MatchString(slug) {
			continue
		}

		// Links, directories and oversized files count as present but cannot match a live model.
		blob := ""
		size, err := strconv.ParseUint(parts[3], 10, 64)
		if (parts[0] == "100644" || parts[0] == "100755") && err == nil && size <= maxFileBytes {
			blob = parts[2]
			result.hasFiles = true
		}
		result.blobs[slug] = blob
	}
	return result, nil
}

func (b *baseline) matches(ctx context.Context, live *Document) (bool, error) {
	blob := b.blobs[live.Slug]
	if blob == "" {
		return false, nil
	}
	data, err := git(ctx, b.root, "cat-file", "blob", blob)
	if err != nil {
		return false, err
	}
	previous, _ := parseDocument(live.Slug, data)
	return previous != nil && previous.equal(live), nil
}

func (b *baseline) label() string {
	return b.commit[:10]
}

// Discover the checkout before invoking Git. Older Git versions ignore safe.bareRepository
// and can treat files in a pull request as a bare repository's configuration.
func workTree(folder string) (string, string, error) {
	path, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return "", "", err
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return "", "", err
	}

	prefix := ""
	for {
		has := func(name string) bool {
			_, err := os.Lstat(filepath.Join(path, name))
			return !errors.Is(err, os.ErrNotExist)
		}
		if has("HEAD") && has("objects") && has("refs") {
			return "", "", fmt.Errorf("metorial: refusing --base because %s looks like a bare Git repository", show(path))
		}
		if has(".git") {
			return path, prefix, nil
		}

		parent := filepath.Dir(path)
		if path == parent {
			return "", "", fmt.Errorf("metorial: %s is not in a Git working tree", show(folder))
		}
		prefix = filepath.Base(path) + "/" + prefix
		path = parent
	}
}

func gitEnvironment() []string {
	return slices.DeleteFunc(os.Environ(), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "METORIAL_API_KEY", "METORIAL_TOKEN",
			"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_PREFIX",
			"GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES":
			return true
		}
		return false
	})
}

func git(ctx context.Context, root string, args ...string) ([]byte, error) {
	options := []string{"-c", "safe.bareRepository=explicit", "--literal-pathspecs"}
	command := exec.CommandContext(ctx, "git", append(options, args...)...)
	command.Dir = root
	command.Env = gitEnvironment()

	output, err := command.Output()
	if err != nil {
		var exit *exec.ExitError
		detail := ""
		if errors.As(err, &exit) && len(exit.Stderr) != 0 {
			detail = ": " + singleLine(string(exit.Stderr))
		}
		return output, fmt.Errorf("metorial: git %s failed: %w%s", args[0], err, detail)
	}
	return output, nil
}
