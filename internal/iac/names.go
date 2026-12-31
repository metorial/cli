package iac

import (
	"regexp"
	"strings"
)

var terraformNamePattern = regexp.MustCompile(`(?:resource\.)?(data\.)?` + providerPrefix + `([a-z0-9_]+)\.([\p{L}_][\p{L}\p{Nd}_-]*)`)

// ConfigNames replaces the Terraform names of everything in the config, such as metorial_portal.main,
// with the names that its author wrote.
func (r *Result) ConfigNames(text string) string {
	return terraformNamePattern.ReplaceAllStringFunc(text, func(found string) string {
		name := strings.Replace(strings.TrimPrefix(found, "resource."), providerPrefix, "", 1)
		if !r.addresses[name] {
			return found
		}
		return name
	})
}
