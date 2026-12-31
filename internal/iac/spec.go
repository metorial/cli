package iac

import (
	_ "embed"
	"encoding/json"
	"fmt"
)

const specVersion = 1

//go:embed spec/metorial-iac.json
var embeddedSpec []byte

// Spec is the part of the IaC spec that a config is checked against. The provider reads the rest.
type Spec struct {
	SpecVersion int                    `json:"specVersion"`
	Resources   map[string]*Resource   `json:"resources"`
	DataSources map[string]*DataSource `json:"dataSources"`
}

type Resource struct {
	ImportID     []string              `json:"importId"`
	Attributes   map[string]*Attribute `json:"attributes"`
	ExactlyOneOf []struct {
		Groups [][]string `json:"groups"`
	} `json:"exactlyOneOf"`
	OnlyWith []struct {
		Attribute string   `json:"attribute"`
		With      []string `json:"with"`
	} `json:"onlyWith"`
}

type DataSource struct {
	By         []string              `json:"by"`
	Parents    []string              `json:"parents"`
	Attributes map[string]*Attribute `json:"attributes"`
}

// Attribute also describes the elements of lists, sets and maps, which only have a type. A map without
// an element has texts.
type Attribute struct {
	Type       string                `json:"type"`
	Enum       []string              `json:"enum"`
	Element    *Attribute            `json:"element"`
	Attributes map[string]*Attribute `json:"attributes"`
	Tagged     []string              `json:"tagged"`
	Mode       string                `json:"mode"`
	Codec      string                `json:"codec"`
	Ref        string                `json:"ref"`
	WriteOnly  *struct {
		Version string `json:"version"`
	} `json:"writeOnly"`
}

const (
	modeRequired = "required"
	modeComputed = "computed"

	codecSourceDir = "source_dir"
	codecJSON      = "json"
)

// DefaultSpec returns the spec this CLI was built with.
func DefaultSpec() (*Spec, error) {
	return ParseSpec(embeddedSpec)
}

func ParseSpec(data []byte) (*Spec, error) {
	version := struct {
		SpecVersion int `json:"specVersion"`
	}{}
	if err := json.Unmarshal(data, &version); err != nil {
		return nil, fmt.Errorf("metorial: can't read the IaC spec: %w", err)
	}
	if version.SpecVersion != specVersion {
		return nil, fmt.Errorf("metorial: this CLI doesn't know version %d of the IaC spec. Update the CLI with \"metorial-admin upgrade\".", version.SpecVersion)
	}

	spec := &Spec{}
	if err := json.Unmarshal(data, spec); err != nil {
		return nil, fmt.Errorf("metorial: can't read the IaC spec: %w", err)
	}
	return spec, nil
}
