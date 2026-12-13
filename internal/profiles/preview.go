package profiles

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

var secretKey = regexp.MustCompile(`(?i)pass|key|token|secret|auth|credential|account|email|session|user[_-]?id|client[_-]?id`)

func redact(v any, key string, depth int) any {
	if depth > 12 {
		return "••••"
	}
	switch x := v.(type) {
	case object:
		out := object{}
		for k, child := range x {
			out[k] = redact(child, k, depth+1)
		}
		return out
	case string:
		switch key {
		case "model_reasoning_effort":
			if knownEffort(x) {
				return x
			}
		case "selectedType":
			switch x {
			case "gemini-api-key", "oauth-personal", "vertex-ai", "compute-default-credentials", "cloud-shell":
				return x
			}
		case "wire_api":
			if x == "responses" || x == "chat" {
				return x
			}
		case "model", "model_provider",
			"GEMINI_MODEL", "ANTHROPIC_MODEL", "ANTHROPIC_DEFAULT_HAIKU_MODEL",
			"ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL":
			if modelIdentifier(x) {
				return x
			}
		case "base_url", "baseURL", "ANTHROPIC_BASE_URL", "GOOGLE_GEMINI_BASE_URL":
			u, err := url.Parse(x)
			if err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil {
				suffix := u.Path
				if suffix != "" && suffix != "/v1" && suffix != "/v1beta" {
					suffix = "/…"
				}
				return u.Scheme + "://" + u.Host + suffix
			}
		}
	case int64, float64, bool, json.Number:
		if !secretKey.MatchString(key) {
			return x
		}
	}
	return "••••"
}

// PreviewText always rebuilds a structural summary. Never copy source comments,
// unknown strings or snippets from a parse error into the browser response.
func PreviewText(path string, content *string) *string {
	if content == nil {
		return nil
	}
	blocked := "（无法解析，已隐藏文件内容）"
	data, err := parse(path, *content)
	if err != nil {
		return &blocked
	}
	obj := redact(data, "", 0).(object)
	switch {
	case strings.HasSuffix(path, ".env"):
		lines, err := bindings(*content)
		if err != nil {
			return &blocked
		}
		var out []string
		for _, item := range lines {
			if item.key != "" {
				out = append(out, fmt.Sprintf("%s=%v", item.key, obj[item.key]))
			}
		}
		s := strings.Join(out, "\n")
		return &s
	case strings.HasSuffix(path, ".toml"):
		b, err := toml.Marshal(obj)
		if err != nil {
			return &blocked
		}
		s := string(b)
		return &s
	}
	out, err := formatJSON(obj)
	if err != nil {
		return &blocked
	}
	return out
}
