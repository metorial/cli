package virtualmodels

import (
	"fmt"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	excerptLength  = 100
	excerptContext = 30
)

type setting struct {
	path  string
	value string
}

func describeChanges(live, file *Document) ([]string, error) {
	before, err := live.settings()
	if err != nil {
		return nil, err
	}
	after, err := file.settings()
	if err != nil {
		return nil, err
	}

	old, next := map[string]string{}, map[string]string{}
	paths := []string{}
	for _, item := range before {
		old[item.path] = item.value
		paths = append(paths, item.path)
	}
	for _, item := range after {
		if _, ok := old[item.path]; !ok {
			paths = append(paths, item.path)
		}
		next[item.path] = item.value
	}

	changes := []string{}
	for _, path := range paths {
		was, wasSet := old[path]
		is, isSet := next[path]
		if was != is || wasSet != isSet {
			from, to := excerpts(was, is)
			changes = append(changes, fmt.Sprintf("%s: %s -> %s", path, from, to))
		}
	}

	from, to := ruleOrder(live), ruleOrder(file)
	if from != to {
		changes = append(changes, fmt.Sprintf("definition.rules, order: %s -> %s", from, to))
	}
	return changes, nil
}

func (d *Document) settings() ([]setting, error) {
	root := &yaml.Node{}
	if err := root.Encode(d); err != nil {
		return nil, err
	}
	return flatten(root, ""), nil
}

// flatten names the rules by their id, so that a new rule doesn't change the path of the others.
func flatten(node *yaml.Node, path string) []setting {
	settings := []setting{}
	switch node.Kind {
	case yaml.MappingNode:
		if len(node.Content) == 0 {
			return []setting{{path, "{}"}}
		}
		for index := 0; index+1 < len(node.Content); index += 2 {
			key := node.Content[index].Value
			settings = append(settings, flatten(node.Content[index+1], join(path, key))...)
		}
	case yaml.SequenceNode:
		for index, item := range node.Content {
			key := strconv.Itoa(index)
			if path == "definition.rules" {
				for i := 0; i+1 < len(item.Content); i += 2 {
					if item.Content[i].Value == "id" {
						key = item.Content[i+1].Value
						break
					}
				}
			}
			settings = append(settings, flatten(item, join(path, key))...)
		}
	default:
		settings = append(settings, setting{path, node.Value})
	}
	return settings
}

func join(path, key string) string {
	if strings.Contains(key, ".") {
		key = strconv.Quote(key)
	}
	if path == "" {
		return show(key)
	}
	return path + "." + show(key)
}

func ruleOrder(document *Document) string {
	if len(document.Definition.Rules) == 0 {
		return "(none)"
	}
	ids := []string{}
	for _, rule := range document.Definition.Rules {
		ids = append(ids, show(rule.ID))
	}
	return strings.Join(ids, ", ")
}

// excerpts cuts long texts around their first difference, so that the difference is visible.
func excerpts(before, after string) (string, string) {
	old, next := []rune(before), []rune(after)
	if len(old) <= excerptLength && len(next) <= excerptLength {
		return cut(old, 0), cut(next, 0)
	}

	same := 0
	for same < len(old) && same < len(next) && old[same] == next[same] {
		same++
	}
	start := max(0, same-excerptContext)
	return cut(old, start), cut(next, start)
}

func cut(text []rune, start int) string {
	if len(text) == 0 {
		return "(none)"
	}

	end := min(len(text), start+excerptLength)
	result := show(string(text[start:end]))
	if start > 0 {
		result = "..." + result
	}
	if end < len(text) {
		result += "..."
	}
	return result
}
