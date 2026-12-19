package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ExtensionParam describes one argument of an extension tool.
type ExtensionParam struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Description string   `json:"description"`
	In          string   `json:"in"`
	Required    bool     `json:"required"`
	Enum        []string `json:"enum"`
}

// ExtensionTool maps one MCP tool to a Gerrit REST endpoint, typically one served by a plugin.
// Path placeholders are {name} (escaped as one path segment) or {name*} (escaped per segment, keeping slashes).
type ExtensionTool struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Method      string           `json:"method"`
	Path        string           `json:"path"`
	Params      []ExtensionParam `json:"params"`
	Body        bool             `json:"body"`
}

var (
	extNameRe        = regexp.MustCompile(`^gerrit_[a-z0-9_]{1,56}$`)
	extParamNameRe   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,40}$`)
	extPlaceholderRe = regexp.MustCompile(`\{([A-Za-z][A-Za-z0-9_]*)(\*?)\}`)
	extMethods       = map[string]bool{"GET": true, "POST": true, "PUT": true, "DELETE": true}
	extTypes         = map[string]bool{"string": true, "integer": true, "boolean": true}
)

// LoadExtensions reads and validates an extensions JSON file: {"tools": [...]}.
func LoadExtensions(path string) ([]ExtensionTool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read extensions: %w", err)
	}
	return ParseExtensions(data)
}

// ParseExtensions validates extension tool definitions.
func ParseExtensions(data []byte) ([]ExtensionTool, error) {
	var doc struct {
		Tools []ExtensionTool `json:"tools"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("parse extensions: %w", err)
	}
	builtin := map[string]bool{}
	for _, d := range registeredTools() {
		builtin[d.spec.Name] = true
	}
	seen := map[string]bool{}
	for i := range doc.Tools {
		t := &doc.Tools[i]
		t.Method = strings.ToUpper(strings.TrimSpace(t.Method))
		if t.Method == "" {
			t.Method = "GET"
		}
		if err := validateExtension(t, builtin, seen); err != nil {
			return nil, fmt.Errorf("extension %q: %w", t.Name, err)
		}
		seen[t.Name] = true
	}
	return doc.Tools, nil
}

func validateExtension(t *ExtensionTool, builtin, seen map[string]bool) error {
	switch {
	case !extNameRe.MatchString(t.Name):
		return errors.New("name must match gerrit_[a-z0-9_]+")
	case builtin[t.Name] || seen[t.Name]:
		return errors.New("name is already in use")
	case strings.TrimSpace(t.Description) == "":
		return errors.New("description is required")
	case !extMethods[t.Method]:
		return fmt.Errorf("method %q must be GET, POST, PUT, or DELETE", t.Method)
	case !strings.HasPrefix(t.Path, "/") || strings.ContainsAny(t.Path, "?#"):
		return errors.New("path must start with / and contain no query or fragment")
	case t.Body && t.Method == "GET":
		return errors.New("body is not allowed for GET")
	}
	for _, seg := range strings.Split(t.Path, "/") {
		if seg == ".." {
			return errors.New("path must not contain '..' segments")
		}
	}
	params := map[string]ExtensionParam{}
	for i := range t.Params {
		p := &t.Params[i]
		if p.Type == "" {
			p.Type = "string"
		}
		if p.In == "" {
			p.In = "query"
		}
		switch {
		case !extParamNameRe.MatchString(p.Name) || p.Name == "work_dir" || p.Name == "profile" || p.Name == "body":
			return fmt.Errorf("param name %q is invalid or reserved", p.Name)
		case !extTypes[p.Type]:
			return fmt.Errorf("param %q type must be string, integer, or boolean", p.Name)
		case p.In != "path" && p.In != "query":
			return fmt.Errorf("param %q in must be path or query", p.Name)
		}
		if _, dup := params[p.Name]; dup {
			return fmt.Errorf("param %q is declared twice", p.Name)
		}
		params[p.Name] = *p
	}
	used := map[string]bool{}
	for _, m := range extPlaceholderRe.FindAllStringSubmatch(t.Path, -1) {
		p, ok := params[m[1]]
		if !ok || p.In != "path" || !p.Required {
			return fmt.Errorf("placeholder {%s} needs a required param with in=path", m[1])
		}
		used[m[1]] = true
	}
	for _, p := range params {
		if p.In == "path" && !used[p.Name] {
			return fmt.Errorf("path param %q has no placeholder", p.Name)
		}
	}
	return nil
}

// WithExtensions registers validated extension tools next to the built-in tools.
func WithExtensions(exts []ExtensionTool) Option {
	return func(s *Server) {
		for _, e := range exts {
			d := e.toolDef()
			s.tools = append(s.tools, d)
			s.byName[d.spec.Name] = d
		}
	}
}

func (e ExtensionTool) toolDef() toolDef {
	props := map[string]schemaProp{}
	var required []string
	for _, p := range e.Params {
		sp := schemaProp{Type: p.Type, Description: p.Description, Enum: p.Enum}
		props[p.Name] = sp
		if p.Required {
			required = append(required, p.Name)
		}
	}
	if e.Body {
		props["body"] = schemaProp{Type: "string", Description: "JSON request body"}
	}
	ann := readOnlyAnnotations(e.Name)
	switch e.Method {
	case "POST", "PUT":
		ann = writeNonDestructiveAnnotations(e.Name)
	case "DELETE":
		ann = destructiveAnnotations(e.Name)
	}
	return toolDef{
		spec: toolSpec{
			Name:         e.Name,
			Description:  e.Description,
			InputSchema:  jsonSchema{Type: "object", Properties: withCommonProps(props), Required: required},
			OutputSchema: &jsonSchema{Type: "object", Properties: map[string]schemaProp{"status": {Type: "string", Description: "Result status"}}},
			Annotations:  ann,
		},
		build: func(raw json.RawMessage) ([]string, string, error) { return e.build(raw) },
	}
}

func (e ExtensionTool) build(raw json.RawMessage) ([]string, string, error) {
	var in map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&in); err != nil {
		return nil, "", err
	}
	values := map[string]string{}
	for _, p := range e.Params {
		v, ok := in[p.Name]
		if !ok || v == nil {
			if p.Required {
				return nil, "", fmt.Errorf("%s is required", p.Name)
			}
			continue
		}
		str, err := extensionValue(p, v)
		if err != nil {
			return nil, "", err
		}
		values[p.Name] = str
	}
	var renderErr error
	path := extPlaceholderRe.ReplaceAllStringFunc(e.Path, func(m string) string {
		sub := extPlaceholderRe.FindStringSubmatch(m)
		v := values[sub[1]]
		if sub[2] == "" {
			return url.PathEscape(v)
		}
		segs := strings.Split(v, "/")
		for i, seg := range segs {
			if seg == ".." {
				renderErr = fmt.Errorf("%s must not contain '..' segments", sub[1])
			}
			segs[i] = url.PathEscape(seg)
		}
		return strings.Join(segs, "/")
	})
	if renderErr != nil {
		return nil, "", renderErr
	}
	query := map[string]string{}
	for _, p := range e.Params {
		if v, ok := values[p.Name]; ok && p.In == "query" {
			query[p.Name] = v
		}
	}
	body := ""
	if s, ok := in["body"].(string); ok && e.Body {
		body = s
	}
	return buildAPI(apiArgs{Method: e.Method, Path: path, Query: query, Body: body})
}

func extensionValue(p ExtensionParam, v any) (string, error) {
	switch p.Type {
	case "integer":
		n, ok := v.(json.Number)
		if !ok {
			return "", fmt.Errorf("%s must be an integer", p.Name)
		}
		if _, err := strconv.ParseInt(n.String(), 10, 64); err != nil {
			return "", fmt.Errorf("%s must be an integer", p.Name)
		}
		return n.String(), nil
	case "boolean":
		b, ok := v.(bool)
		if !ok {
			return "", fmt.Errorf("%s must be a boolean", p.Name)
		}
		return strconv.FormatBool(b), nil
	}
	str, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%s must be a string", p.Name)
	}
	if len(p.Enum) > 0 && !slices.Contains(p.Enum, str) {
		return "", fmt.Errorf("%s must be one of %s", p.Name, strings.Join(p.Enum, ", "))
	}
	return str, nil
}
