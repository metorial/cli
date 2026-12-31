package iac

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Problem is one mistake in a config. Line and Column are 0 when they aren't known.
type Problem struct {
	File    string
	Line    int
	Column  int
	Path    string
	Message string
}

func (p Problem) String() string {
	text := p.File
	if p.Line > 0 {
		text += fmt.Sprintf(":%d", p.Line)
		if p.Column > 0 {
			text += fmt.Sprintf(":%d", p.Column)
		}
	}
	if p.Path != "" {
		text += ": " + p.Path
	}
	return text + ": " + p.Message
}

// Problems is the error for a config that can't be translated. It has every mistake, in the order of the file.
type Problems []Problem

func (p Problems) Error() string {
	lines := make([]string, len(p))
	for i, problem := range p {
		lines[i] = problem.String()
	}
	return strings.Join(lines, "\n")
}

func (t *translator) problem(node *yaml.Node, path, format string, args ...any) {
	problem := Problem{File: t.document.name, Path: path, Message: fmt.Sprintf(format, args...)}
	if t.document.positions {
		problem.Line, problem.Column = node.Line, node.Column
	}
	t.problems = append(t.problems, problem)
}

func sortProblems(problems Problems) {
	slices.SortStableFunc(problems, func(a, b Problem) int {
		return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(a.Column, b.Column))
	})
}

// didYouMean returns a sentence with the nearest name, or nothing if none is close.
func didYouMean(name string, known []string) string {
	plain := func(text string) string {
		return strings.ToLower(strings.NewReplacer("_", "", "-", "").Replace(strings.TrimPrefix(text, providerPrefix)))
	}

	best, bestDistance := "", max(2, len(name)/3)+1
	for _, candidate := range slices.Sorted(slices.Values(known)) {
		if distance := editDistance(plain(name), plain(candidate)); distance < bestDistance && distance < len(candidate) {
			best, bestDistance = candidate, distance
		}
	}
	if best == "" {
		return ""
	}
	return " Did you mean " + best + "?"
}

func editDistance(a, b string) int {
	from, to := []rune(a), []rune(b)
	row := make([]int, len(to)+1)
	for j := range row {
		row[j] = j
	}
	for i, left := range from {
		diagonal := row[0]
		row[0] = i + 1
		for j, right := range to {
			cost := 1
			if left == right {
				cost = 0
			}
			diagonal, row[j+1] = row[j+1], min(row[j+1]+1, row[j]+1, diagonal+cost)
		}
	}
	return row[len(to)]
}
