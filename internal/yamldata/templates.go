package yamldata

import (
	"strconv"
	"strings"
)

// protectTemplates treats Go-template expressions used as whole values as
// opaque scalars. No template is parsed or executed; control-flow templates
// that make the document structurally incomplete still fail validation.
// Expressions inside quoted strings retain their original string semantics.
func protectTemplates(s string) (string, func(string) string) {
	marker := "FARSHMAC_OPAQUE_TEMPLATE_"
	for strings.Contains(s, marker) {
		marker += "X"
	}
	var expressions []string
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] == '"' || s[i] == '\'' {
			end := quotedEnd(s, i)
			b.WriteString(s[i:end])
			i = end
			continue
		}
		if strings.HasPrefix(s[i:], "{{") && templateValueStart(s, i) {
			end := i + 2
			for end < len(s) && !strings.HasPrefix(s[end:], "}}") {
				if s[end] == '"' || s[end] == '\'' {
					end = quotedEnd(s, end)
				} else if s[end] == '`' {
					if close := strings.IndexByte(s[end+1:], '`'); close >= 0 {
						end += close + 2
					} else {
						end = len(s)
					}
				} else {
					end++
				}
			}
			if end < len(s) {
				end += 2
				expressions = append(expressions, s[i:end])
				b.WriteString(strconv.Quote(marker + strconv.Itoa(len(expressions)-1) + "_END"))
				i = end
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String(), func(out string) string {
		for i, expression := range expressions {
			key := marker + strconv.Itoa(i) + "_END"
			out = strings.ReplaceAll(out, strconv.Quote(key), expression)
			out = strings.ReplaceAll(out, key, expression)
		}
		return out
	}
}

func templateValueStart(s string, at int) bool {
	before := strings.TrimRight(s[:at], " \t\r\n")
	return before == "" || strings.ContainsRune(":,[", rune(before[len(before)-1])) || strings.HasSuffix(before, "-")
}
