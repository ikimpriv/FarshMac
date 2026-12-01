package yamldata

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Target holds byte offsets in one immutable editor snapshot. Only that span
// is replaced; unrelated fields, comments and document formatting stay intact.
type Target struct {
	Start, End int
	Label      string
	payload    string
	node       *yaml.Node
	key        *yaml.Node
	root       *yaml.Node
	flow       bool
	selection  bool
	indentless bool // A block sequence at the same indent as its mapping key.
}

type source struct {
	text      string
	lines     []int
	lineEnds  []int
	lineRunes []int
	runes     []int
	ends      map[*yaml.Node]int
}

func newSource(text string) *source {
	s := &source{text: text, lines: []int{0}, lineRunes: []int{0}, ends: map[*yaml.Node]int{}}
	for i, c := range text {
		s.runes = append(s.runes, i)
		if c == '\n' {
			s.lines = append(s.lines, i+1)
			s.lineEnds = append(s.lineEnds, i)
			s.lineRunes = append(s.lineRunes, len(s.runes))
		}
	}
	s.runes = append(s.runes, len(text))
	s.lineEnds = append(s.lineEnds, len(text))
	return s
}

func (s *source) at(n *yaml.Node) int {
	if n.Line < 1 || n.Line > len(s.lines) {
		return len(s.text)
	}
	return s.runes[min(len(s.runes)-1, s.lineRunes[n.Line-1]+n.Column-1)]
}

func lineEnd(text string, start int) int {
	if i := strings.IndexByte(text[start:], '\n'); i >= 0 {
		return start + i
	}
	return len(text)
}

func lineStart(text string, at int) int { return strings.LastIndexByte(text[:at], '\n') + 1 }

func indent(text string, at int) int {
	i := lineStart(text, at)
	start := i
	for i < len(text) && text[i] == ' ' {
		i++
	}
	return i - start
}

func (s *source) valueIndent(n *yaml.Node) int {
	prefix := s.text[s.lines[n.Line-1]:s.at(n)]
	trimmed := strings.TrimLeft(prefix, " ")
	base := len(prefix) - len(trimmed)
	prefix = trimmed
	if strings.HasPrefix(prefix, "- ") && strings.Contains(prefix, ":") {
		base += 2
	}
	return base
}

// quotedEnd also handles doubled quotes and physical line continuations.
func quotedEnd(text string, at int) int {
	quote := text[at]
	for i := at + 1; i < len(text); i++ {
		if quote == '"' && text[i] == '\\' {
			i++
			continue
		}
		if text[i] == quote {
			if quote == '\'' && i+1 < len(text) && text[i+1] == '\'' {
				i++
				continue
			}
			return i + 1
		}
	}
	return len(text)
}

func (s *source) end(n *yaml.Node, bound int, flow bool) int {
	start := s.at(n)
	end := start
	if n.Kind == yaml.MappingNode || n.Kind == yaml.SequenceNode {
		for i, c := range n.Content {
			limit := bound
			if i+1 < len(n.Content) {
				limit = s.at(n.Content[i+1])
			}
			end = s.end(c, limit, flow || n.Style&yaml.FlowStyle != 0)
		}
	}
	if start >= len(s.text) {
		s.ends[n] = start
		return start
	}
	t := s.text
	switch {
	case n.Style&yaml.FlowStyle != 0:
		depth := 0
		for i := start; i < bound; i++ {
			switch t[i] {
			case '"', '\'':
				i = quotedEnd(t, i) - 1
			case '#':
				i = lineEnd(t, i) - 1
			case '[', '{':
				depth++
			case ']', '}':
				depth--
				if depth == 0 {
					end = i + 1
					s.ends[n] = end
					return end
				}
			}
		}
	case n.Kind != yaml.ScalarNode:
		// Block collections end with their last child; suffix comments belong
		// to the surrounding document and are not consumed.
	case n.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle) != 0:
		end = quotedEnd(t, start)
	case n.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0:
		end = min(len(t), lineEnd(t, start)+1)
		base := s.valueIndent(n)
		for end < bound {
			stop := lineEnd(t, end)
			line := t[end:stop]
			if strings.TrimSpace(line) != "" && len(line)-len(strings.TrimLeft(line, " ")) <= base {
				break
			}
			end = min(len(t), stop+1)
		}
	default:
		// Plain scalars can span indented lines. The next AST node bounds
		// them even for indentless sequences and flow mappings.
		end = start
		base := s.valueIndent(n)
		for i := start; i < bound; {
			eol := s.lineEnds[n.Line-1]
			if i != start {
				eol = lineEnd(t, i)
			}
			stop := min(bound, eol)
			if i != start && (strings.TrimSpace(t[i:stop]) == "" || indent(t, i) <= base) {
				break
			}
			for j := i; j < stop; j++ {
				if flow && strings.ContainsRune(",]}", rune(t[j])) {
					stop = j
					break
				}
				if t[j] == '#' && (j == i || t[j-1] == ' ' || t[j-1] == '\t') {
					stop = j
					break
				}
			}
			end = i + len(strings.TrimRight(t[i:stop], " \t\r"))
			if stop < eol {
				break
			}
			i = stop + 1
		}
	}
	s.ends[n] = end
	return end
}

func (s *source) find(n *yaml.Node, cursor int, flow bool, label string) *Target {
	start, end := s.at(n), s.ends[n]
	if cursor < start || cursor > end {
		return nil
	}
	if n.Kind == yaml.MappingNode {
		for i := 0; i < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			if cursor >= s.at(k) && cursor < s.at(v) {
				t := s.target(v, flow || n.Style&yaml.FlowStyle != 0, k.Value)
				t.key = k
				t.indentless = v.Line > k.Line && v.Column <= k.Column
				return t
			}
			if t := s.find(v, cursor, flow || n.Style&yaml.FlowStyle != 0, k.Value); t != nil {
				if t.node == v {
					t.key = k
					t.indentless = v.Line > k.Line && v.Column <= k.Column
				}
				return t
			}
		}
	}
	if n.Kind == yaml.SequenceNode && !stringArray(n) {
		for _, c := range n.Content {
			if t := s.find(c, cursor, flow || n.Style&yaml.FlowStyle != 0, label); t != nil {
				return t
			}
		}
	}
	return s.target(n, flow, label)
}

func (s *source) target(n *yaml.Node, flow bool, label string) *Target {
	t := &Target{Start: s.at(n), End: s.ends[n], node: n, flow: flow, Label: label}
	if n.Kind == yaml.ScalarNode && n.Tag == "!!str" {
		t.payload = n.Value
	} else {
		t.payload = s.text[t.Start:t.End]
		if (n.Kind == yaml.SequenceNode || n.Kind == yaml.MappingNode) && n.Style&yaml.FlowStyle == 0 {
			t.payload = strings.ReplaceAll(t.payload, "\n"+strings.Repeat(" ", n.Column-1), "\n")
		}
	}
	return t
}

// Locate resolves a mapping key to its value, a cursor inside a string to the
// whole string, and a string-list item to its list. An explicit selection wins.
func Locate(ctx context.Context, text string, cursor, lo, hi int) (*Target, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if lo < 0 || hi < lo || hi > len(text) || cursor < 0 || cursor > len(text) {
		return nil, fmt.Errorf("invalid selection")
	}
	if hi-lo > MaxBytes {
		return nil, fmt.Errorf("select at most 512 KiB")
	}
	var selected *Target
	if lo != hi {
		selected = &Target{Start: lo, End: hi, Label: "selection", payload: text[lo:hi], selection: true}
	}
	if len(text) > MaxBytes && selected != nil {
		return selected, nil
	}
	root, err := parse(ctx, text)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if selected != nil {
			return selected, nil
		}
		return nil, fmt.Errorf("cannot locate YAML value: %w", err)
	}
	s := newSource(text)
	s.end(root, len(text), false)
	if selected != nil {
		cursor = lo
	}
	t := s.find(root, cursor, false, "value")
	if selected != nil {
		if t == nil || t.Start < lo || t.End > hi || strings.TrimSpace(text[lo:t.Start]) != "" || strings.TrimSpace(text[t.End:hi]) != "" {
			selected.root = root
			return selected, nil
		}
	}
	if t == nil {
		return nil, fmt.Errorf("place the cursor on a YAML field or select text")
	}
	// Rewriting an anchored value could silently change other fields.
	var anchored func(*yaml.Node) bool
	anchored = func(n *yaml.Node) bool {
		if n.Anchor != "" || n.Kind == yaml.AliasNode {
			return true
		}
		for _, c := range n.Content {
			if anchored(c) {
				return true
			}
		}
		return false
	}
	if anchored(t.node) {
		return nil, fmt.Errorf("select a value without YAML anchors or aliases")
	}
	if t.node.Style&yaml.TaggedStyle != 0 {
		return nil, fmt.Errorf("select a value without an explicit YAML tag")
	}
	t.root = root
	return t, nil
}

// Ensure a span calculation cannot accidentally consume a sibling or change
// the structure around a value. Styles/comments may change only in the span.
func sameNodes(a, b, replaced, expected *yaml.Node) bool {
	if a == replaced {
		a = expected
	}
	if a.Kind != b.Kind || a.Tag != b.Tag || a.Value != b.Value || a.Anchor != b.Anchor || len(a.Content) != len(b.Content) {
		return false
	}
	for i := range a.Content {
		if !sameNodes(a.Content[i], b.Content[i], replaced, expected) {
			return false
		}
	}
	return true
}

func (t *Target) Actions(ctx context.Context) []Action {
	a := []Action{}
	canBlock := !t.flow || t.node == nil || t.node.Kind == yaml.ScalarNode
	protected, _ := protectTemplates(t.payload)
	if canBlock && json.Valid([]byte(protected)) {
		a = append(a, JSONToYAML)
	}
	if json.Valid([]byte(t.payload)) {
		a = append(a, CompactJSON, FormatJSON)
	}
	n, err := parse(ctx, protected)
	if err == nil {
		if v, err := jsonValue(n); err == nil {
			if _, err = json.Marshal(v); err == nil {
				a = append(a, YAMLToJSON)
			}
		}
		if protected == t.payload && stringArray(n) {
			if canBlock {
				a = append(a, BlockArray)
			}
			a = append(a, FlowArray)
		}
	}
	if t.selection || t.node.Kind == yaml.ScalarNode && t.node.Tag == "!!str" {
		a = append(a, Encode64, Decode64)
		if strings.Contains(t.payload, `\n`) || strings.Contains(t.payload, "\n") {
			a = append(a, RepairYAML)
		}
	}
	return a
}

// Apply returns one replacement. The caller commits it as one undoable edit
// only if the snapshot is still current and the operation was not cancelled.
func (t *Target) Apply(ctx context.Context, text string, action Action) (int, int, string, error) {
	out, err := transform(ctx, t.payload, action)
	if err != nil {
		return 0, 0, "", err
	}
	start, end := t.Start, t.End
	var expected *yaml.Node
	if !t.selection {
		if t.node.Kind == yaml.ScalarNode && t.node.Tag == "!!str" {
			n := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: out, Style: yaml.DoubleQuotedStyle}
			expected = n
			if strings.Contains(out, "\n") && !t.flow {
				n.Style = yaml.LiteralStyle
			}
			out, err = marshalYAML(n)
			if err != nil {
				return 0, 0, "", err
			}
		} else {
			expected, err = parse(ctx, out)
			if err != nil {
				return 0, 0, "", err
			}
			if t.flow && (expected.Kind == yaml.MappingNode || expected.Kind == yaml.SequenceNode) && expected.Style&yaml.FlowStyle == 0 {
				return 0, 0, "", fmt.Errorf("a block value cannot be inserted inside a flow collection; convert the enclosing collection first")
			}
			// YAML permits comments before a flow list. Keep comments from
			// inside the replaced list instead of silently dropping them.
			if action == FlowArray && !t.flow {
				if original, e := parse(ctx, t.payload); e == nil {
					var comments []string
					for _, item := range original.Content {
						for _, c := range []string{item.HeadComment, item.LineComment, item.FootComment} {
							if c != "" {
								comments = append(comments, c)
							}
						}
					}
					if len(comments) > 0 {
						out = strings.Join(comments, "\n") + "\n" + out
					}
				}
			}
		}
		// Inline comments move to the block header, never into the payload.
		comment := t.node.LineComment
		if strings.Contains(out, "\n") && end > start && text[end-1] != '\n' {
			stop := lineEnd(text, end)
			if tail := strings.TrimSpace(text[end:stop]); strings.HasPrefix(tail, "#") {
				comment = tail
				end = stop
			}
		}
		if comment != "" && t.node.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 || comment != "" && end != t.End {
			if i := strings.IndexByte(out, '\n'); i >= 0 {
				out = out[:i] + " " + comment + out[i:]
			} else {
				out += " " + comment
			}
		}
		base := indent(text, start)
		prefix := text[lineStart(text, start):start]
		if t.node.Kind != yaml.ScalarNode && (strings.Contains(out, "\n") || strings.HasPrefix(out, "- ")) {
			if strings.TrimSpace(prefix) != "" {
				out = "\n" + strings.Repeat(" ", base+2) + strings.ReplaceAll(out, "\n", "\n"+strings.Repeat(" ", base+2))
			} else {
				out = strings.ReplaceAll(out, "\n", "\n"+strings.Repeat(" ", base))
			}
		} else if strings.Contains(out, "\n") {
			// Values of '- key: value' need the mapping's indentation, too.
			if strings.HasPrefix(strings.TrimLeft(prefix, " "), "- ") {
				base += 2
			}
			out = strings.ReplaceAll(out, "\n", "\n"+strings.Repeat(" ", base))
		}
		if t.indentless && !strings.HasPrefix(out, "-") {
			out = "  " + strings.ReplaceAll(out, "\n", "\n  ")
		}
		if action == FlowArray && t.node.Kind == yaml.SequenceNode && t.key != nil && t.node.Line == t.key.Line+1 && !strings.Contains(out, "\n") {
			previousEnd := lineStart(text, start) - 1
			previous := strings.TrimRight(text[lineStart(text, previousEnd):previousEnd], " \t")
			if strings.HasSuffix(previous, ":") {
				start = lineStart(text, previousEnd) + len(previous)
				out = " " + strings.TrimLeft(out, " ")
			}
		}
		if end > start && text[end-1] == '\n' {
			out += "\n"
		}
	}
	if len(out) > MaxBytes*4 {
		return 0, 0, "", fmt.Errorf("transformed value exceeds the 2 MiB output limit")
	}
	if t.root != nil {
		candidate, err := parse(ctx, text[:start]+out+text[end:])
		if err != nil {
			return 0, 0, "", fmt.Errorf("transformation would invalidate the surrounding YAML: %w", err)
		}
		if !t.selection && !sameNodes(t.root, candidate, t.node, expected) {
			return 0, 0, "", fmt.Errorf("cannot replace this value without changing the surrounding YAML; select the embedded text instead")
		}
	}
	if err := ctx.Err(); err != nil {
		return 0, 0, "", err
	}
	return start, end, out, nil
}
