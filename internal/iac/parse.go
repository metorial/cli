package iac

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// Document is a config that was read but not checked yet.
type Document struct {
	name      string
	root      *yaml.Node
	positions bool
}

// Parse reads a YAML or JSON config, depending on the extension of name. Problems use name for the file.
func Parse(name string, data []byte) (*Document, error) {
	if strings.EqualFold(filepath.Ext(name), ".json") {
		return parseJSON(name, data)
	}
	return parseYAML(name, data)
}

// ParseGenerated reads the JSON config that a program printed. Problems name the program's file without
// a line, because the lines of the JSON mean nothing to its author.
func ParseGenerated(name string, data []byte) (*Document, error) {
	document, err := parseJSON(name, data)
	if err != nil {
		return nil, Problems{{File: name, Message: "its output is not a config in JSON. If it uses console.log, use console.error instead."}}
	}
	document.positions = false
	return document, nil
}

var (
	yamlLinePattern = regexp.MustCompile(`^line (\d+): `)
	// The YAML library counts the lines of these errors from 0, and leaves line 0 out.
	yamlParserErrorPattern = regexp.MustCompile(`did not find expected (key|node content|'-' indicator|',' or '[\]}]'|<document start>)`)
)

func parseYAML(name string, data []byte) (*Document, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	document := &yaml.Node{}
	err := decoder.Decode(document)
	if errors.Is(err, io.EOF) {
		return nil, Problems{{File: name, Message: "the file is empty."}}
	}
	if err != nil {
		return nil, Problems{describeYAMLError(name, err)}
	}

	next := &yaml.Node{}
	if err := decoder.Decode(next); err == nil {
		return nil, Problems{{File: name, Line: next.Line, Column: next.Column, Message: "a second YAML document starts here. Use one document per file."}}
	} else if !errors.Is(err, io.EOF) {
		return nil, Problems{describeYAMLError(name, err)}
	}

	result := &Document{name: name, root: document.Content[0], positions: true}
	if problems := findAliases(name, result.root); len(problems) > 0 {
		return nil, problems
	}
	return result, nil
}

func describeYAMLError(name string, err error) Problem {
	problem := Problem{File: name, Message: strings.TrimPrefix(err.Error(), "yaml: ")}
	if match := yamlLinePattern.FindStringSubmatch(problem.Message); match != nil {
		problem.Line, _ = strconv.Atoi(match[1])
		problem.Message = strings.TrimPrefix(problem.Message, match[0])
	}
	if yamlParserErrorPattern.MatchString(problem.Message) {
		problem.Line++
	}
	problem.Message += "."
	if strings.Contains(problem.Message, "did not find expected ',' or") || strings.Contains(problem.Message, "did not find expected node content") {
		problem.Message += " Inside of [ ] and { }, a reference needs quotes: '${portal.main.id}'."
	}
	return problem
}

func findAliases(name string, node *yaml.Node) Problems {
	if node.Kind == yaml.AliasNode {
		return Problems{{File: name, Line: node.Line, Column: node.Column, Message: "YAML aliases don't work here. Write the value out."}}
	}
	var problems Problems
	for _, child := range node.Content {
		problems = append(problems, findAliases(name, child)...)
	}
	return problems
}

// parseJSON exists because the YAML parser refuses valid JSON, such as tabs and surrogate pairs.
func parseJSON(name string, data []byte) (*Document, error) {
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	reader := &jsonReader{data: data, decoder: json.NewDecoder(bytes.NewReader(data)), line: 1, column: 1}
	reader.decoder.UseNumber()

	root, err := reader.value()
	end := reader.decoder.InputOffset()
	if err == nil {
		if _, extra := reader.decoder.Token(); !errors.Is(extra, io.EOF) {
			rest := data[end:]
			reader.moveTo(int(end) + len(rest) - len(bytes.TrimLeft(rest, " \t\r\n")))
			return nil, Problems{{File: name, Line: reader.line, Column: reader.column, Message: "there is something after the end of the config."}}
		}
	}
	if err != nil {
		if len(bytes.TrimSpace(data)) == 0 {
			return nil, Problems{{File: name, Message: "the file is empty."}}
		}

		offset := reader.decoder.InputOffset()
		syntax := &json.SyntaxError{}
		if errors.As(err, &syntax) {
			// The offset of a syntax error counts the character it complains about.
			offset = max(offset, min(syntax.Offset-1, int64(len(data))))
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || offset == int64(len(data)) {
			offset, err = int64(len(data)), errors.New("the JSON ends too early")
		}
		reader.moveTo(int(offset))

		// What Go says it was looking for depends on the Go version.
		message, _, _ := strings.Cut(err.Error(), " looking for beginning of ")
		return nil, Problems{{File: name, Line: reader.line, Column: reader.column, Message: message + "."}}
	}
	return &Document{name: name, root: root, positions: true}, nil
}

type jsonReader struct {
	data    []byte
	decoder *json.Decoder
	offset  int
	line    int
	column  int
}

func (r *jsonReader) moveTo(offset int) {
	for r.offset < offset {
		char, size := utf8.DecodeRune(r.data[r.offset:])
		r.offset += size
		r.column++
		if char == '\n' {
			r.line++
			r.column = 1
		}
	}
}

// token returns the next token, with the reader's position at its start.
func (r *jsonReader) token() (json.Token, error) {
	start := int(r.decoder.InputOffset())
	for start < len(r.data) && strings.IndexByte(" \t\r\n,:", r.data[start]) >= 0 {
		start++
	}
	token, err := r.decoder.Token()
	if err != nil {
		return nil, err
	}
	r.moveTo(start)
	return token, nil
}

func (r *jsonReader) value() (*yaml.Node, error) {
	token, err := r.token()
	if err != nil {
		return nil, err
	}

	node := &yaml.Node{Kind: yaml.ScalarNode, Line: r.line, Column: r.column}
	switch value := token.(type) {
	case nil:
		node.Tag, node.Value = "!!null", "null"
	case bool:
		node.Tag, node.Value = "!!bool", strconv.FormatBool(value)
	case string:
		node.Tag, node.Value, node.Style = "!!str", value, yaml.DoubleQuotedStyle
	case json.Number:
		node.Tag, node.Value = "!!int", value.String()
		if strings.ContainsAny(node.Value, ".eE") {
			node.Tag = "!!float"
		}
	case json.Delim:
		node.Kind, node.Tag = yaml.SequenceNode, "!!seq"
		if value == '{' {
			node.Kind, node.Tag = yaml.MappingNode, "!!map"
		}
		for r.decoder.More() {
			child, err := r.value()
			if err != nil {
				return nil, err
			}
			node.Content = append(node.Content, child)
			if node.Kind == yaml.MappingNode {
				child, err := r.value()
				if err != nil {
					return nil, err
				}
				node.Content = append(node.Content, child)
			}
		}
		if _, err := r.token(); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unexpected %v", token)
	}
	return node, nil
}
