package virtualmodels

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
)

type exportResult struct {
	Written     []string `json:"written"`
	Unchanged   []string `json:"unchanged"`
	WithoutLive []string `json:"files_without_live_model"`
	Skipped     []string `json:"skipped"`
}

func export(api client, path string, slugs []string) (*exportResult, error) {
	live, err := api.list()
	if err != nil {
		return nil, err
	}
	wanted := slices.Compact(slices.Sorted(slices.Values(slugs)))
	for _, slug := range wanted {
		if _, ok := live[slug]; !ok {
			return nil, fmt.Errorf("metorial: no live virtual model has the slug %s. Use the exact slug.", show(slug))
		}
	}
	if len(wanted) == 0 {
		wanted = slices.Sorted(maps.Keys(live))
	}

	if err := os.MkdirAll(path, 0o755); err != nil {
		return nil, fmt.Errorf("metorial: can't create the folder %s: %w", show(path), err)
	}
	target, err := openFolder(path)
	if err != nil {
		return nil, err
	}
	defer target.Close()
	files, skipped, err := readFolder(target)
	if err != nil {
		return nil, err
	}
	existing := map[string]sourceFile{}
	for _, file := range files {
		existing[file.slug] = file
	}

	// Collected first, so that nothing is written when one of them can't be exported.
	result := &exportResult{Written: []string{}, Unchanged: []string{}, WithoutLive: []string{}, Skipped: showNames(skipped)}
	changed := map[string][]byte{}
	for _, slug := range wanted {
		if !slugPattern.MatchString(slug) {
			return nil, fmt.Errorf("metorial: the slug %s can't be used as a file name", show(slug))
		}
		document, err := live[slug].document()
		if err != nil {
			return nil, fmt.Errorf("metorial: can't export %s. %s (%s)", slug, updateHint, singleLine(err.Error()))
		}
		file, ok := existing[slug]
		if ok && len(file.problems) > 0 {
			return nil, errors.New("metorial: can't replace " + file.name() + ". Fix or delete it first.\n" + strings.Join(file.problems, "\n"))
		}
		if ok && file.document.equal(document) {
			result.Unchanged = append(result.Unchanged, file.name())
			continue
		}
		data, err := document.encode()
		if err != nil {
			return nil, fmt.Errorf("metorial: can't export %s. Nothing was written: %s", slug, singleLine(err.Error()))
		}
		changed[slug+fileExtension] = data
	}

	for _, name := range skipped {
		targetName := strings.ToLower(name)
		if _, ok := changed[targetName]; ok {
			return nil, fmt.Errorf("metorial: can't export %s because it conflicts with %s. Rename the skipped file first. Nothing was written.", targetName, show(name))
		}
	}

	for _, name := range slices.Sorted(maps.Keys(changed)) {
		if err := target.WriteFile(name, changed[name], 0o644); err != nil {
			return nil, fmt.Errorf("metorial: can't write %s: %w", name, err)
		}
		result.Written = append(result.Written, name)
	}
	for _, file := range files {
		if _, ok := live[file.slug]; !ok {
			result.WithoutLive = append(result.WithoutLive, file.name())
		}
	}
	return result, nil
}
