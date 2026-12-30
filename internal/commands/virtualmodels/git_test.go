package virtualmodels

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func newGitCheckout(t *testing.T) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("LC_ALL", "C")
	root := t.TempDir()
	if _, err := git(t.Context(), root, "init", "--quiet"); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestBaselineRejectsBareRepositoryBeforeStartingGit(t *testing.T) {
	for _, at := range []string{"routes/production", "routes", "."} {
		t.Run(at, func(t *testing.T) {
			root := newGitCheckout(t)
			folder := filepath.Join(root, "routes", "production")
			bare := filepath.Join(root, at)
			for _, dir := range []string{folder, filepath.Join(bare, "objects"), filepath.Join(bare, "refs")} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(bare, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(bare, "config"), []byte("[core]\n\tbare = true\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			t.Setenv("PATH", t.TempDir())
			_, err := readBaseline(t.Context(), folder, "HEAD")
			if err == nil || !strings.Contains(err.Error(), "bare Git repository") || strings.Contains(err.Error(), "--overwrite") {
				t.Fatalf("expected a refusal before Git was invoked, got %v", err)
			}
		})
	}
}

func TestGitEnvironment(t *testing.T) {
	keys := []string{"METORIAL_API_KEY", "METORIAL_TOKEN", "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_PREFIX",
		"GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES"}
	for _, key := range keys {
		t.Setenv(key, "fixture")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)

	env := gitEnvironment()
	for _, key := range keys {
		if slices.Contains(env, key+"=fixture") {
			t.Errorf("passed %s to Git", key)
		}
	}
	if !slices.Contains(env, "GIT_CONFIG_GLOBAL="+os.DevNull) {
		t.Error("discarded an unrelated Git setting")
	}
}

func TestBaselineReportsGitFailures(t *testing.T) {
	root := newGitCheckout(t)
	check := func(want string, missing bool) {
		t.Helper()
		_, err := readBaseline(t.Context(), root, "unknown")
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "--overwrite") != missing {
			t.Fatalf("expected %q and missing=%v, got %v", want, missing, err)
		}
	}
	check("can't find the commit", true)

	if err := os.WriteFile(filepath.Join(root, ".git", "config"), []byte("[invalid\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	check("bad config line", false)

	t.Setenv("PATH", t.TempDir())
	check("git rev-parse failed", false)
}

func TestBaselineUsesLiteralCheckoutPathAndRegularFiles(t *testing.T) {
	root := newGitCheckout(t)
	folder := filepath.Join(root, "routing [test]", "production")
	empty := filepath.Join(root, "other")
	for _, path := range []string{"root.yaml", "routing [test]/production/smart.yaml", "routing t/production/other.yaml", "other/directory.yaml/child.yaml"} {
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(fullFile), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := git(t.Context(), root, "add", "--all"); err != nil {
		t.Fatal(err)
	}
	if _, err := git(t.Context(), root, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-qm", "routing files"); err != nil {
		t.Fatal(err)
	}

	for _, key := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_PREFIX"} {
		t.Setenv(key, t.TempDir())
	}
	for dir, slug := range map[string]string{folder: "smart", root: "root", empty: "directory"} {
		base, err := readBaseline(t.Context(), dir, "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		blob, ok := base.blobs[slug]
		wantFile := dir != empty
		if len(base.blobs) != 1 || !ok || (blob != "") != wantFile || base.hasFiles != wantFile {
			t.Fatalf("unexpected baseline for %s: %+v", dir, base)
		}
	}
}
