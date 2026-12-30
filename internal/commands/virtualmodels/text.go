package virtualmodels

import (
	"strconv"
	"strings"
	"unicode"
)

// CI systems read commands from the output, and some start with this mark anywhere in a line.
func withoutCommands(text string) string {
	return strings.ReplaceAll(text, "##", `#\x23`)
}

// show keeps a value on one line and makes invisible characters visible.
func show(text string) string {
	if text == "" || strings.Contains(text, "##") || strings.TrimSpace(text) != text || strings.ContainsFunc(text, func(char rune) bool { return !unicode.IsPrint(char) }) {
		return withoutCommands(strconv.Quote(text))
	}
	return text
}

func showNames(names []string) []string {
	shown := make([]string, len(names))
	for i, name := range names {
		shown[i] = show(name)
	}
	return shown
}

func singleLine(text string) string {
	return withoutCommands(strings.Join(strings.FieldsFunc(text, func(char rune) bool { return unicode.IsSpace(char) || !unicode.IsPrint(char) }), " "))
}
