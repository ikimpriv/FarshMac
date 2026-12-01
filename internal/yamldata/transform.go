// Package yamldata implements bounded, lossless-in-the-surrounding-document
// transformations of embedded YAML values. It never evaluates templates.
package yamldata

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

const MaxBytes = 512 << 10

type Action string

const (
	JSONToYAML  Action = "JSON to YAML"
	YAMLToJSON  Action = "YAML to JSON"
	Encode64    Action = "Base64 encode"
	Decode64    Action = "Base64 decode"
	CompactJSON Action = "Compact JSON"
	FormatJSON  Action = "Format JSON"
	RepairYAML  Action = "Expand escaped YAML lines"
	BlockArray  Action = "String array to YAML list (-)"
	FlowArray   Action = "String array to JSON array ([...])"
)

type checkedReader struct {
	ctx context.Context
	*strings.Reader
}

func (r checkedReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

func parse(ctx context.Context, s string) (*yaml.Node, error) {
	if len(s) > MaxBytes {
		return nil, fmt.Errorf("YAML transformation limit is 512 KiB; select a smaller value")
	}
	d := yaml.NewDecoder(checkedReader{ctx, strings.NewReader(s)})
	var root, extra yaml.Node
	if err := d.Decode(&root); err != nil {
		return nil, err
	}
	if err := d.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("select a value in a single YAML document")
	}
	if len(root.Content) != 1 {
		return nil, fmt.Errorf("no YAML value here")
	}
	count := 0
	var check func(*yaml.Node, int) error
	check = func(n *yaml.Node, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		count++
		if depth > 128 || count > 50000 {
			return fmt.Errorf("YAML value is too complex to transform")
		}
		// Do not expand aliases: they can be cyclic or amplify small input.
		for _, c := range n.Content {
			if err := check(c, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	return root.Content[0], check(root.Content[0], 0)
}

func marshalYAML(n *yaml.Node) (string, error) {
	var b bytes.Buffer
	e := yaml.NewEncoder(&b)
	e.SetIndent(2)
	if err := e.Encode(n); err != nil {
		return "", err
	}
	if err := e.Close(); err != nil {
		return "", err
	}
	return strings.TrimSuffix(b.String(), "\n"), nil
}

func jsonValue(n *yaml.Node) (any, error) {
	if n.Anchor != "" || n.Kind == yaml.AliasNode {
		return nil, fmt.Errorf("anchors and aliases cannot be converted to JSON")
	}
	switch n.Kind {
	case yaml.MappingNode:
		m := map[string]any{}
		for i := 0; i < len(n.Content); i += 2 {
			k := n.Content[i]
			if k.Kind != yaml.ScalarNode || k.Tag != "!!str" {
				return nil, fmt.Errorf("JSON object keys must be strings")
			}
			if _, exists := m[k.Value]; exists {
				return nil, fmt.Errorf("duplicate key %q", k.Value)
			}
			v, err := jsonValue(n.Content[i+1])
			if err != nil {
				return nil, err
			}
			m[k.Value] = v
		}
		return m, nil
	case yaml.SequenceNode:
		v := make([]any, len(n.Content))
		for i, c := range n.Content {
			var err error
			v[i], err = jsonValue(c)
			if err != nil {
				return nil, err
			}
		}
		return v, nil
	case yaml.ScalarNode:
		if n.Tag == "!!str" {
			return n.Value, nil
		}
		if n.Tag != "!!int" && n.Tag != "!!float" && n.Tag != "!!bool" && n.Tag != "!!null" {
			return nil, fmt.Errorf("YAML tag %s has no JSON equivalent", n.Tag)
		}
		var v any
		if err := n.Decode(&v); err != nil {
			return nil, err
		}
		return v, nil
	}
	return nil, fmt.Errorf("unsupported YAML value")
}

func stringArray(n *yaml.Node) bool {
	if n == nil || n.Kind != yaml.SequenceNode || n.Anchor != "" {
		return false
	}
	for _, c := range n.Content {
		if c.Kind != yaml.ScalarNode || c.Tag != "!!str" || c.Anchor != "" {
			return false
		}
	}
	return true
}

func decode64(s string) (string, error) {
	s = strings.Join(strings.Fields(s), "")
	for _, enc := range []*base64.Encoding{base64.StdEncoding.Strict(), base64.RawStdEncoding.Strict(), base64.URLEncoding.Strict(), base64.RawURLEncoding.Strict()} {
		if b, err := enc.DecodeString(s); err == nil {
			if !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 || bytes.ContainsAny(b, "\r") {
				return "", fmt.Errorf("decoded value is binary or contains CR line endings; cannot insert it losslessly into the text editor")
			}
			return string(b), nil
		}
	}
	return "", fmt.Errorf("invalid Base64 text")
}

// Expand only explicit line/tab escapes. Do not interpret unrelated backslash
// escapes (paths, regexes, Go templates), or recursively decode them.
func expandLines(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			switch s[i+1] {
			case '\\':
				b.WriteString(`\\`)
				i++
				continue
			case 'n':
				b.WriteByte('\n')
				i++
				continue
			case 't':
				b.WriteByte('\t')
				i++
				continue
			case 'r':
				if strings.HasPrefix(s[i:], `\r\n`) {
					b.WriteByte('\n')
					i += 3
					continue
				}
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func transform(ctx context.Context, s string, action Action) (result string, resultErr error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(s) > MaxBytes {
		return "", fmt.Errorf("transformation limit is 512 KiB")
	}
	if action == JSONToYAML || action == YAMLToJSON {
		var restore func(string) string
		s, restore = protectTemplates(s)
		defer func() {
			if resultErr == nil {
				result = restore(result)
			}
		}()
	}
	switch action {
	case Encode64:
		return base64.StdEncoding.EncodeToString([]byte(s)), nil
	case Decode64:
		return decode64(s)
	case CompactJSON, FormatJSON:
		var b bytes.Buffer
		var err error
		if action == CompactJSON {
			err = json.Compact(&b, []byte(s))
		} else {
			err = json.Indent(&b, []byte(s), "", "  ")
		}
		return b.String(), err
	case RepairYAML:
		s = expandLines(s)
		n, err := parse(ctx, s)
		if err != nil {
			return "", err
		}
		if n.Kind != yaml.MappingNode && n.Kind != yaml.SequenceNode {
			return "", fmt.Errorf("expanded text is not a YAML object or list")
		}
		return s, nil
	}
	if action == JSONToYAML && !json.Valid([]byte(s)) {
		return "", fmt.Errorf("not valid JSON (template expressions are not evaluated)")
	}
	n, err := parse(ctx, s)
	if err != nil {
		return "", err
	}
	switch action {
	case JSONToYAML:
		var block func(*yaml.Node)
		block = func(n *yaml.Node) {
			n.Style = 0 // The encoder still quotes strings resembling numbers/bools.
			for _, c := range n.Content {
				block(c)
			}
		}
		block(n)
		return marshalYAML(n)
	case YAMLToJSON, FlowArray:
		if action == FlowArray && !stringArray(n) {
			return "", fmt.Errorf("select an array containing only strings")
		}
		v, err := jsonValue(n)
		if err != nil {
			return "", err
		}
		var b []byte
		if action == FlowArray {
			b, err = json.Marshal(v)
		} else {
			b, err = json.MarshalIndent(v, "", "  ")
		}
		return string(b), err
	case BlockArray:
		if !stringArray(n) {
			return "", fmt.Errorf("select an array containing only strings")
		}
		n.Style = 0
		for _, c := range n.Content {
			c.Style = yaml.DoubleQuotedStyle
		}
		return marshalYAML(n)
	}
	return "", fmt.Errorf("unknown transformation")
}
