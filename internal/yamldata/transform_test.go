package yamldata

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func applyAt(t *testing.T, text, cursor string, action Action) string {
	t.Helper()
	at := strings.Index(text, cursor)
	if at < 0 {
		t.Fatal("missing cursor", cursor)
	}
	target, err := Locate(context.Background(), text, at, at, at)
	if err != nil {
		t.Fatal(err, text)
	}
	lo, hi, out, err := target.Apply(context.Background(), text, action)
	if err != nil {
		t.Fatal(err, text)
	}
	return text[:lo] + out + text[hi:]
}

func object(t *testing.T, text string) map[string]any {
	t.Helper()
	var v map[string]any
	if err := yaml.Unmarshal([]byte(text), &v); err != nil {
		t.Fatal(err, text)
	}
	return v
}

func TestEmbeddedJSONPreservesStringAndSurroundings(t *testing.T) {
	for _, input := range []string{
		`template: '{"spec":{"names":["a:b","#c","я"],"id":9007199254740993}}' # keep`,
		"template: |- # keep\n  {\"spec\":{\"names\":[\"a:b\",\"#c\",\"я\"],\"id\":9007199254740993}}",
	} {
		text := "# untouched\nkind: Demo\n" + input + "\nafter: true # also untouched\n"
		out := applyAt(t, text, "template", JSONToYAML)
		if !strings.HasPrefix(out, "# untouched\nkind: Demo\n") || !strings.HasSuffix(out, "after: true # also untouched\n") || !strings.Contains(out, "# keep") {
			t.Fatal(out)
		}
		payload, ok := object(t, out)["template"].(string)
		if !ok || !strings.Contains(payload, "9007199254740993") || !strings.Contains(payload, "spec:") {
			t.Fatal(payload, out)
		}
		back := applyAt(t, out, "template", YAMLToJSON)
		var a, b any
		decoder := json.NewDecoder(strings.NewReader(object(t, text)["template"].(string)))
		decoder.UseNumber()
		decoder.Decode(&a)
		decoder = json.NewDecoder(strings.NewReader(object(t, back)["template"].(string)))
		decoder.UseNumber()
		decoder.Decode(&b)
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("%#v != %#v\n%s", a, b, back)
		}
	}
}

func TestStringArraysBothLayouts(t *testing.T) {
	for _, text := range []string{
		"names: [\"a:b\", \"#c\", \"true\", \"01\", \"\", \"я🙂\", \"a'b\"]\nafter: yes\n",
		"outer:\n  names: [\"a\", \"b\"]\n  after: keep\n",
		"names:\n- a\n- b\nafter: keep\n",
		"names: []\nafter: keep\n",
		"names: [\"one\"]\nafter: keep\n",
		"names:\n- one\nafter: keep\n",
		"names:\n  - \"a\\nb\"\n  - \"a\\\"b\"\nafter: keep\n",
	} {
		out := applyAt(t, text, "names", BlockArray)
		back := applyAt(t, out, "names", FlowArray)
		if !reflect.DeepEqual(object(t, text), object(t, out)) || !reflect.DeepEqual(object(t, text), object(t, back)) {
			t.Fatalf("%s\n%s\n%s", text, out, back)
		}
		if !strings.Contains(back, "[") {
			t.Fatal(back)
		}
	}
}

func TestArrayInsideStringRemainsString(t *testing.T) {
	text := "template: '[\"one\",\"two\"]'\nnext: keep\n"
	out := applyAt(t, text, "template", BlockArray)
	if got := object(t, out)["template"]; got != "- \"one\"\n- \"two\"" {
		t.Fatalf("%q\n%s", got, out)
	}
	out = applyAt(t, out, "template", FlowArray)
	if object(t, out)["template"] != `["one","two"]` {
		t.Fatal(out)
	}
}

func TestBase64AndEscapedLines(t *testing.T) {
	text := "data:\n  message: \"Привет 🙂\\nline two\\n\" # keep\n  other: value\n"
	out := applyAt(t, text, "message", Encode64)
	out = applyAt(t, out, "message", Decode64)
	if !reflect.DeepEqual(object(t, text), object(t, out)) || strings.Count(out, "# keep") != 1 {
		t.Fatal(out)
	}
	text = `template: 'spec:\n  names:\n    - "one"\n    - "two"'` + "\nother: keep\n"
	out = applyAt(t, text, "template", RepairYAML)
	payload := object(t, out)["template"].(string)
	if strings.Contains(payload, `\n`) || !strings.Contains(out, "template: |-") {
		t.Fatal(out)
	}
	if got := object(t, payload)["spec"]; got == nil {
		t.Fatal(payload)
	}
}

func TestFormattingAndFolding(t *testing.T) {
	for _, text := range []string{
		"template: '{\"hello\":\n  \"world\",\"n\":123}'\nnext: unchanged\n",
		"template: >-\n  {\"hello\": \"world\",\n  \"n\":123}\nnext: unchanged\n",
		"objects:\n  - template: '{\"hello\":\"world\"}'\n    other: yes\nnext: unchanged\n",
		"ключ: '{\"hello\":\"world\"}'\nnext: unchanged\n",
	} {
		cursor := "template"
		if strings.HasPrefix(text, "ключ") {
			cursor = "ключ"
		}
		out := applyAt(t, text, cursor, FormatJSON)
		out = applyAt(t, out, cursor, CompactJSON)
		if !strings.HasSuffix(out, "next: unchanged\n") {
			t.Fatal(out)
		}
	}
}

func TestContextSafetyAndInvalidData(t *testing.T) {
	ctx := context.Background()
	for _, text := range []string{"a: &value 'hi'\nb: *value\n", "a: *unknown\n"} {
		if _, err := Locate(ctx, text, 0, 0, 0); err == nil {
			t.Fatal("anchor/alias accepted")
		}
	}
	for _, tc := range []struct {
		s      string
		action Action
	}{
		{`{"value":{{toJSON .Params.value}}`, JSONToYAML},
		{"[one, 2]", BlockArray},
		{"not base64!", Decode64},
		{"AP8=", Decode64},
		{"a: 1\na: 2", YAMLToJSON},
		{"? [a,b]\n: value", YAMLToJSON},
		{"x: .nan", YAMLToJSON},
	} {
		if _, err := transform(ctx, tc.s, tc.action); err == nil {
			t.Fatal("unsafe transform accepted", tc)
		}
	}
	text := "a: '[\"x\",2]'\n"
	target, err := Locate(ctx, text, 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range target.Actions(ctx) {
		if a == BlockArray || a == FlowArray {
			t.Fatal("string array action offered for mixed types")
		}
	}
}

func TestEmbeddedGoTemplateExpressionsArePreserved(t *testing.T) {
	payload := `{"spec":{"env":{{toJSON .Params.env}},"memory":{{ printf "%s" .Params.memory }},"literal":"{{.Params.name}}","id":9007199254740993}}`
	text := "template: '" + payload + "'\nother: keep\n"
	out := applyAt(t, text, "template", JSONToYAML)
	converted := object(t, out)["template"].(string)
	if !strings.Contains(converted, "env: {{toJSON .Params.env}}") {
		t.Fatal(converted)
	}
	out = applyAt(t, out, "template", YAMLToJSON)
	converted = object(t, out)["template"].(string)
	for _, expression := range []string{`{{toJSON .Params.env}}`, `{{ printf "%s" .Params.memory }}`, `{{.Params.name}}`} {
		if !strings.Contains(converted, expression) {
			t.Fatal(converted)
		}
	}
	// Substitute fixture values only in the test: the two templates must
	// produce equivalent data, including the string-vs-array distinction.
	replace := strings.NewReplacer(`{{toJSON .Params.env}}`, `[{"name":"A","value":"B"}]`, `{{ printf "%s" .Params.memory }}`, `123`, `{{.Params.name}}`, "demo")
	var before, after any
	if err := json.Unmarshal([]byte(replace.Replace(payload)), &before); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(replace.Replace(converted)), &after); err != nil {
		t.Fatal(err, converted)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatal(before, after)
	}
}

func TestSelectionLimitsAndCancellation(t *testing.T) {
	ctx := context.Background()
	text := "broken YAML: [\n{\"a\":1}"
	lo := strings.Index(text, "{")
	target, err := Locate(ctx, text, len(text), lo, len(text))
	if err != nil {
		t.Fatal(err)
	}
	start, end, out, err := target.Apply(ctx, text, FormatJSON)
	if err != nil || start != lo || end != len(text) || out != "{\n  \"a\": 1\n}" {
		t.Fatal(start, end, out, err)
	}
	if _, err := Locate(ctx, strings.Repeat("a", MaxBytes+1), 0, 0, 0); err == nil {
		t.Fatal("unbounded document")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Locate(cancelled, "a: b", 0, 0, 0); err == nil {
		t.Fatal("cancelled read succeeded")
	}
	if _, _, _, err := target.Apply(cancelled, text, FormatJSON); err == nil {
		t.Fatal("cancelled edit succeeded")
	}
}

func TestCursorAndCollectionEdgeCases(t *testing.T) {
	for _, text := range []string{
		"names: [one, two]\nnext: keep\n",
		"names: [\"a:b\"] # list\nnext: keep\n",
		"objects:\n  - names: [\"a\",\"b\"]\n    next: keep\n",
		"names:\n  - a # comment A\n  # comment B\n  - b # comment C\nnext: keep\n",
	} {
		out := applyAt(t, text, "names", FlowArray)
		back := applyAt(t, out, "names", BlockArray)
		if !reflect.DeepEqual(object(t, text), object(t, back)) {
			t.Fatal(text, back)
		}
		for _, comment := range []string{"# list", "# comment A", "# comment B", "# comment C"} {
			if strings.Contains(text, comment) && !strings.Contains(out, comment) {
				t.Fatal("comment lost", out)
			}
		}
	}
	text := "data: {embedded: '{\"x\":1}', other: keep}\n"
	out := applyAt(t, text, "embedded", FormatJSON)
	if !strings.Contains(object(t, out)["data"].(map[string]any)["embedded"].(string), "\n") {
		t.Fatal(out)
	}
	text = "template: |-\n  {\"x\":1}\n# outside\nother: keep\n"
	out = applyAt(t, text, "template", FormatJSON)
	if !strings.HasSuffix(out, "# outside\nother: keep\n") {
		t.Fatal("outside comment moved", out)
	}
	text = "data: {ключ: hello, other: keep}\n"
	out = applyAt(t, text, "ключ", Encode64)
	out = applyAt(t, out, "ключ", Decode64)
	if !reflect.DeepEqual(object(t, text), object(t, out)) {
		t.Fatal(text, out)
	}
}

func BenchmarkLocateLargeInlineArray(b *testing.B) {
	text := "names: [" + strings.Repeat(`"value",`, 10000) + `"last"]` + "\nnext: keep\n"
	b.ReportAllocs()
	b.SetBytes(int64(len(text)))
	for b.Loop() {
		if _, err := Locate(context.Background(), text, 0, 0, 0); err != nil {
			b.Fatal(err)
		}
	}
}
