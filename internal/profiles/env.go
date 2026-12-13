package profiles

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

type binding struct {
	key, value, source string
}

var (
	envKey = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.-]*$`)
	errEnv = errors.New("现有 .env 格式无效，无法安全合并。")
)

// Keep every untouched line verbatim, including comments and multiline values.
// Values are never expanded against the local process environment.
func bindings(raw string) ([]binding, error) {
	raw = strings.TrimPrefix(raw, "\ufeff")
	seen := make(map[string]bool)
	var lines []binding
	for len(raw) > 0 {
		original := raw
		raw = strings.TrimLeft(raw, " \t")
		key, value := "", ""
		if len(raw) > 0 && !strings.ContainsRune("#\r\n", rune(raw[0])) {
			if strings.HasPrefix(raw, "export ") || strings.HasPrefix(raw, "export\t") {
				raw = strings.TrimLeft(raw[6:], " \t")
			}
			end := strings.IndexAny(raw, "= #\t\r\n")
			if end < 0 {
				end = len(raw)
			}
			key = raw[:end]
			if len(key) >= 2 && key[0] == '\'' && key[len(key)-1] == '\'' {
				key = key[1 : len(key)-1]
			}
			if !envKey.MatchString(key) || seen[key] {
				return nil, errEnv
			}
			seen[key] = true
			raw = strings.TrimLeft(raw[end:], " \t")
			if strings.HasPrefix(raw, "=") {
				raw = strings.TrimLeft(raw[1:], " \t")
				if len(raw) > 0 && (raw[0] == '\'' || raw[0] == '"') {
					quote := raw[0]
					i := 1
					for i < len(raw) && raw[i] != quote {
						if raw[i] == '\\' && i+1 < len(raw) && (raw[i+1] == quote || raw[i+1] == '\\') {
							i++
						}
						i++
					}
					if i == len(raw) {
						return nil, errEnv
					}
					value = raw[1:i]
					raw = strings.TrimLeft(raw[i+1:], " \t")
				} else {
					n := strings.IndexAny(raw, "\r\n")
					if n < 0 {
						n = len(raw)
					}
					value = raw[:n]
					for i, c := range value {
						if c == '#' && i > 0 && (value[i-1] == ' ' || value[i-1] == '\t') {
							value = value[:i]
							break
						}
					}
					value = strings.TrimSpace(value)
					raw = raw[n:]
				}
			}
		}
		if len(raw) > 0 && raw[0] == '#' {
			n := strings.IndexAny(raw, "\r\n")
			if n < 0 {
				n = len(raw)
			}
			raw = raw[n:]
		}
		if len(raw) > 0 && raw[0] != '\n' && raw[0] != '\r' {
			return nil, errEnv
		}
		raw = strings.TrimPrefix(strings.TrimPrefix(raw, "\r"), "\n")
		lines = append(lines, binding{key, value, original[:len(original)-len(raw)]})
	}
	return lines, nil
}

func renderEnv(before *string, extra, base, model, token string) (*string, error) {
	managed := []binding{
		{key: "GEMINI_API_KEY", value: token},
		{key: "GOOGLE_GEMINI_BASE_URL", value: strings.TrimSuffix(base, "/v1beta")},
		{key: "GEMINI_MODEL", value: model},
	}
	override := map[string]bool{}
	for _, l := range managed {
		if strings.ContainsAny(l.value, "'\\$\r\n") {
			return nil, errors.New("Gemini 的地址、模型名和密钥不能含有单引号、反斜杠、美元符或换行。")
		}
		override[l.key] = true
	}
	patch, err := bindings(extra)
	if err != nil {
		return nil, err
	}
	var additions []string
	for _, l := range patch {
		if l.key != "" && !override[l.key] {
			additions = append(additions, strings.TrimSpace(l.source))
			override[l.key] = true
		}
	}
	var keep strings.Builder
	if before != nil {
		if len(*before) > MaxFile || strings.IndexByte(*before, 0) >= 0 || !utf8.ValidString(*before) {
			return nil, errEnv
		}
		old, err := bindings(*before)
		if err != nil {
			return nil, err
		}
		for _, l := range old {
			if !override[l.key] {
				keep.WriteString(l.source)
			}
		}
	}
	var out []string
	if kept := strings.TrimRight(keep.String(), "\r\n"); kept != "" {
		out = append(out, kept)
	}
	out = append(out, additions...)
	for _, l := range managed {
		out = append(out, l.key+"='"+l.value+"'")
	}
	text := strings.Join(out, "\n") + "\n"
	return &text, nil
}
