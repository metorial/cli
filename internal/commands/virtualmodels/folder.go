package virtualmodels

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

type sourceFile struct {
	slug     string
	document *Document
	problems []string
}

func (f sourceFile) name() string {
	return f.slug + fileExtension
}

func openFolder(path string) (*os.Root, error) {
	if info, err := os.Lstat(filepath.Clean(path)); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		return nil, fmt.Errorf("metorial: %s is a link. Use the folder it points to.", show(path))
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, fmt.Errorf("metorial: can't open the folder %s: %w", show(path), err)
	}
	return root, nil
}

// Invalid names stop the scan. Content problems stay with each file.
func readFolder(root *os.Root) ([]sourceFile, []string, error) {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, nil, fmt.Errorf("metorial: can't read the folder %s: %w", show(root.Name()), err)
	}

	files := []sourceFile{}
	skipped := []string{}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if strings.EqualFold(filepath.Ext(name), ".yml") {
			return nil, nil, fmt.Errorf("metorial: %s must end in %s. Rename it.", show(name), fileExtension)
		}
		slug, ok := strings.CutSuffix(name, fileExtension)
		if !ok {
			if entry.IsDir() || strings.EqualFold(filepath.Ext(name), fileExtension) {
				skipped = append(skipped, show(name))
			}
			continue
		}

		file := sourceFile{slug: slug}
		if !slugPattern.MatchString(slug) {
			return nil, nil, fmt.Errorf("metorial: %s is not named after a virtual model. Use its slug, such as smart%s.", show(name), fileExtension)
		}
		if !entry.Type().IsRegular() {
			file.problems = []string{"it is a link or a folder. Replace it with a regular file."}
		} else if data, err := readFile(root, name); err != nil {
			file.problems = []string{singleLine(err.Error())}
		} else {
			file.document, file.problems = parseDocument(slug, data)
		}
		files = append(files, file)
	}
	return files, skipped, nil
}

func readFile(root *os.Root, name string) ([]byte, error) {
	handle, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer handle.Close()

	data, err := io.ReadAll(io.LimitReader(handle, maxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxFileBytes {
		return nil, errors.New("the file is larger than 1 MB, which is too large for a virtual model")
	}
	return data, nil
}
