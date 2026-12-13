package profiles

import (
	"cmp"
	"net/url"
	"regexp"
	"strings"
)

// Summary is deliberately independent of Profile. Never serialize the parsed
// document, a display name, a URL, an error fragment or an auth file here.
type Summary struct {
	Model    string `json:"model"`
	Provider string `json:"provider"`
	Effort   string `json:"effort"`
	Haiku    string `json:"haiku"`
	Sonnet   string `json:"sonnet"`
	Opus     string `json:"opus"`
	Exists   bool   `json:"exists"`
	Valid    bool   `json:"valid"`
}

func knownEffort(v string) bool {
	switch v {
	case "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra":
		return true
	}
	return false
}

var (
	// Accept namespaced models, version and quantization tags, Vertex date
	// suffixes and Claude's [1m]. Exclude URLs, email addresses and expansions.
	modelName    = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._+-]*(/[a-zA-Z0-9][a-zA-Z0-9._+-]*){0,3}(:[a-zA-Z0-9][a-zA-Z0-9._+-]*|@20[0-9]{6})?(\[1m\])?$`)
	providerName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,63}$`)
	// Treat recognized credential prefixes, account labels, UUIDs, long
	// opaque runs and account numbers as private even in a model field.
	tokenID   = regexp.MustCompile(`(?i)(^|[._:/+-])(sk[-_]|rk[-_]|rly-|gh[pousr]_|github_pat_|aiza|akia|asia[A-Z0-9]{16}|eyj|xox[baprs]-|hf_|glpat-|ya29\.|arn:|oauth|bearer|basic:|user(name)?[:_-]|acct[-_]|auth[-_])`)
	privateID = regexp.MustCompile(`(?i)secret|password|passwd|credential|token|account|session|api[-_]?key|private|[a-z0-9]{24}|[0-9]{10}|[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
)

func modelIdentifier(s string) bool {
	return len(s) <= 200 && modelName.MatchString(s) && !strings.Contains(s, "..") &&
		!tokenID.MatchString(s) && !privateID.MatchString(s)
}

func field(doc object, key string) string {
	s, _ := doc[key].(string)
	return s
}

// Match table's automatic merge preconditions without changing the document.
func validTable(doc object, key string) bool {
	value, exists := doc[key]
	_, ok := value.(object)
	return !exists || ok
}

// A credential can be short enough to look like a model ID. Suppress any
// identifier containing a credential present in the inspected documents.
func matchesCredential(value any, id string) bool {
	switch v := value.(type) {
	case object:
		for key, child := range v {
			if text, ok := child.(string); ok && text != "" &&
				(id == text || len(text) >= 4 && strings.Contains(id, text)) && secretKey.MatchString(key) {
				return true
			}
			if matchesCredential(child, id) {
				return true
			}
		}
	case []any:
		for _, child := range v {
			if matchesCredential(child, id) {
				return true
			}
		}
	}
	return false
}

// Only return constants based on the endpoint. Even the hostname may contain
// private tenant names. Do not use a URL suffix or a display label as an ID.
func endpointProvider(raw, key string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return ""
	}
	switch strings.ToLower(u.Hostname()) {
	case "localhost", "127.0.0.1", "::1":
		if strings.HasPrefix(key, "rly-") {
			return "relay"
		}
		return "local"
	case "api.anthropic.com":
		return "anthropic"
	case "generativelanguage.googleapis.com":
		return "gemini"
	case "api.openai.com":
		return "openai"
	case "api.deepseek.com":
		return "deepseek"
	case "openrouter.ai":
		return "openrouter"
	}
	return "custom"
}

// Inspect reads the managed settings only. In particular, auth.json is never
// required for Codex. A malformed participating file suppresses the entire
// summary, while an unsafe or unknown field simply stays empty.
func Inspect(agent string, files map[string]*string) Summary {
	var doc, settings object
	exists := false
	for i, path := range PathsFor(Profile{Agent: agent, Mode: "direct"}) {
		raw := files[path]
		if raw == nil {
			continue
		}
		exists = true
		parsed, err := parse(path, *raw)
		if err != nil {
			return Summary{Exists: true}
		}
		if i == 0 {
			doc = parsed
		} else {
			settings = parsed
		}
	}
	if !exists {
		return Summary{}
	}
	s := Summary{Exists: true, Valid: true}
	safe := func(v string) string {
		if !modelIdentifier(v) || matchesCredential(doc, v) || matchesCredential(settings, v) {
			return ""
		}
		return v
	}
	switch agent {
	case "codex":
		if !validTable(doc, "model_providers") {
			return Summary{Exists: true}
		}
		s.Model = safe(field(doc, "model"))
		if provider := field(doc, "model_provider"); providerName.MatchString(provider) {
			s.Provider = safe(provider)
		}
		if effort := field(doc, "model_reasoning_effort"); knownEffort(effort) {
			s.Effort = effort
		}
	case "claude":
		if !validTable(doc, "env") {
			return Summary{Exists: true}
		}
		env, _ := doc["env"].(object)
		s.Model = safe(cmp.Or(field(env, "ANTHROPIC_MODEL"), field(doc, "model"), field(env, "ANTHROPIC_DEFAULT_MODEL")))
		s.Haiku = safe(field(env, "ANTHROPIC_DEFAULT_HAIKU_MODEL"))
		s.Sonnet = safe(field(env, "ANTHROPIC_DEFAULT_SONNET_MODEL"))
		s.Opus = safe(field(env, "ANTHROPIC_DEFAULT_OPUS_MODEL"))
		s.Provider = endpointProvider(field(env, "ANTHROPIC_BASE_URL"), field(env, "ANTHROPIC_AUTH_TOKEN"))
		for _, name := range []string{"BEDROCK", "VERTEX", "FOUNDRY"} {
			flag := field(env, "CLAUDE_CODE_USE_"+name)
			if flag == "1" || strings.EqualFold(flag, "true") {
				s.Provider = strings.ToLower(name)
				break
			}
		}
	case "gemini":
		security, _ := settings["security"].(object)
		if !validTable(settings, "model") || !validTable(settings, "security") || !validTable(security, "auth") {
			return Summary{Exists: true}
		}
		model, _ := settings["model"].(object)
		s.Model = safe(cmp.Or(field(doc, "GEMINI_MODEL"), field(model, "name")))
		s.Provider = endpointProvider(field(doc, "GOOGLE_GEMINI_BASE_URL"), field(doc, "GEMINI_API_KEY"))
	case "opencode":
		if _, v2 := doc["providers"]; !validTable(doc, "providers") || (!v2 && !validTable(doc, "provider")) {
			return Summary{Exists: true}
		}
		// Validate the complete string first. Splitting first could turn a
		// URL, credential or interpolation into a plausible-looking fragment.
		v := safe(field(doc, "model"))
		if provider, model, ok := strings.Cut(v, "/"); ok {
			if providerName.MatchString(provider) {
				s.Provider, s.Model = provider, model
			}
		} else {
			s.Model = v
		}
	}
	return s
}
