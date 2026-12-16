package mcp

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// GenerateTypeScriptDefs renders tool specs as a `declare namespace gerrit` block, sorted by tool name.
func GenerateTypeScriptDefs(specs []toolSpec) string {
	sorted := slices.Clone(specs)
	slices.SortFunc(sorted, func(a, b toolSpec) int { return strings.Compare(a.Name, b.Name) })

	var b strings.Builder
	b.WriteString("declare namespace gerrit {\n")
	for _, sp := range sorted {
		base := pascalCase(sp.Name)
		argsName := base + "Args"
		writeInterface(&b, argsName, sp.InputSchema.Properties, sp.InputSchema.Required)

		resultType := "unknown"
		if out := sp.OutputSchema; out != nil {
			resultType = base + "Result"
			writeInterface(&b, resultType, out.Properties, out.Required)
		}

		optional := "?"
		if len(sp.InputSchema.Required) > 0 {
			optional = ""
		}
		fmt.Fprintf(&b, "\n  /** %s */\n", sanitizeJSDoc(sp.Description))
		fmt.Fprintf(&b, "  function %s(args%s: %s): Promise<%s>;\n", sp.Name, optional, argsName, resultType)
	}
	b.WriteString("}\n")
	return b.String()
}

// GenerateToolCatalogJSON renders tool specs and optional event types as an indented JSON catalog for progressive discovery.
func GenerateToolCatalogJSON(specs []toolSpec, eventTypes ...eventTypeSpec) string {
	tools := append(make([]toolSpec, 0, len(specs)), specs...)
	b, _ := json.MarshalIndent(struct {
		Tools      []toolSpec      `json:"tools"`
		EventTypes []eventTypeSpec `json:"eventTypes,omitempty"`
	}{Tools: tools, EventTypes: eventTypes}, "", "  ")
	return string(b) + "\n"
}

func writeInterface(b *strings.Builder, name string, props map[string]schemaProp, required []string) {
	fmt.Fprintf(b, "  interface %s %s\n", name, tsObject(props, required, "  "))
}

func tsObject(props map[string]schemaProp, required []string, indent string) string {
	var b strings.Builder
	b.WriteString("{\n")
	for _, k := range sortedKeys(props) {
		p := props[k]
		if p.Description != "" {
			fmt.Fprintf(&b, "%s  /** %s */\n", indent, sanitizeJSDoc(p.Description))
		}
		opt := "?"
		if slices.Contains(required, k) {
			opt = ""
		}
		fmt.Fprintf(&b, "%s  %s%s: %s;\n", indent, tsPropKey(k), opt, tsType(p, indent+"  "))
	}
	b.WriteString(indent + "}")
	return b.String()
}

func tsType(p schemaProp, indent string) string {
	if len(p.Enum) > 0 {
		lits := make([]string, len(p.Enum))
		for i, e := range p.Enum {
			lits[i] = strconv.Quote(e)
		}
		return strings.Join(lits, " | ")
	}
	switch p.Type {
	case "string":
		return "string"
	case "integer", "number":
		return "number"
	case "boolean":
		return "boolean"
	case "array":
		if p.Items == nil {
			return "unknown[]"
		}
		return "(" + tsType(*p.Items, indent) + ")[]"
	case "object":
		if len(p.Properties) > 0 {
			return tsObject(p.Properties, p.Required, indent)
		}
		if p.AdditionalProperties != nil {
			return "Record<string, " + tsType(*p.AdditionalProperties, indent) + ">"
		}
		return "Record<string, unknown>"
	default:
		return "unknown"
	}
}

func sanitizeJSDoc(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.ReplaceAll(s, "*/", `*\/`)
}

func tsPropKey(k string) string {
	if isTSIdentifier(k) {
		return k
	}
	return strconv.Quote(k)
}

func isTSIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		letter := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_' || c == '$'
		digit := c >= '0' && c <= '9'
		if (i == 0 && !letter) || (i > 0 && !letter && !digit) {
			return false
		}
	}
	return true
}

func pascalCase(name string) string {
	var b strings.Builder
	for _, part := range strings.Split(name, "_") {
		if part == "" {
			continue
		}
		b.WriteString(strings.ToUpper(part[:1]) + part[1:])
	}
	return b.String()
}
