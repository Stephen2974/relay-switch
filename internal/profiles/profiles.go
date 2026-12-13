// Package profiles validates, merges and redacts user-owned coding agent files.
// It has no filesystem access. Paths are relative to the authenticated SSH home.
package profiles

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/pelletier/go-toml/v2"
)

const MaxFile = 256 * 1024

type Profile struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Agent      string `json:"agent"`
	Mode       string `json:"mode"`
	ProviderID string `json:"providerId"`
	Model      string `json:"model"`
	RouteID    string `json:"routeId"`
	Config     string `json:"config"`
	AuthConfig string `json:"authConfig"`
}

var Paths = map[string][]string{
	"codex":    {".codex/config.toml", ".codex/auth.json"},
	"claude":   {".claude/settings.json"},
	"gemini":   {".gemini/.env", ".gemini/settings.json"},
	"opencode": {".config/opencode/opencode.json"},
}

var Protocols = map[string]string{
	"codex": "openai", "claude": "anthropic", "gemini": "gemini", "opencode": "chat",
}

func PathsFor(p Profile) []string {
	paths := Paths[p.Agent]
	if len(paths) > 1 && p.AuthConfig == "" && !(p.Agent == "gemini" && p.Mode != "custom") {
		paths = paths[:1]
	}
	return append([]string(nil), paths...)
}

func Validate(p Profile) error {
	paths := Paths[p.Agent]
	if len(paths) == 0 {
		return errors.New("不支持此 Agent。")
	}
	switch p.Mode {
	case "custom":
		if strings.TrimSpace(p.Config) == "" {
			return errors.New("请导入或输入配置文件。")
		}
	case "direct", "gateway":
		if p.Agent == "codex" && p.AuthConfig != "" {
			return errors.New("自动配置不需要 auth.json，请清空第二个文件或使用自定义模式。")
		}
	default:
		return errors.New("请选择直连、网关或自定义模式。")
	}
	if p.AuthConfig != "" && len(paths) == 1 {
		return errors.New("该 Agent 不使用第二个配置文件。")
	}
	for i, raw := range []string{p.Config, p.AuthConfig} {
		if raw != "" {
			if _, err := parse(paths[i], raw); err != nil {
				return err
			}
		}
	}
	return nil
}

type object = map[string]any

func parse(path, raw string) (object, error) {
	if len(raw) > MaxFile || strings.IndexByte(raw, 0) >= 0 || !utf8.ValidString(raw) {
		return nil, fmt.Errorf("~/%s 必须是 UTF-8 文本，不能含有空字符或超过 256 KiB。", path)
	}
	raw = strings.TrimPrefix(raw, "\ufeff")
	invalid := fmt.Errorf("请检查 ~/%s 格式、重复字段及编码。仅支持 UTF-8 和严格 JSON、TOML 或 .env。", path)
	data := object{}
	switch {
	case strings.HasSuffix(path, ".env"):
		lines, err := bindings(raw)
		if err != nil {
			return nil, invalid
		}
		for _, l := range lines {
			if l.key != "" {
				data[l.key] = l.value
			}
		}
	case strings.HasSuffix(path, ".toml"):
		if err := toml.Unmarshal([]byte(raw), &data); err != nil {
			return nil, invalid
		}
	default:
		// Require unique keys even in nested objects. Preserve large integer literals.
		if !jsontext.Value(raw).IsValid() {
			return nil, invalid
		}
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&data); err != nil || data == nil {
			return nil, invalid
		}
	}
	if !boundedDepth(data, 0) {
		return nil, invalid
	}
	return data, nil
}

// Prevent unbounded indentation growth when formatting a deeply nested document.
func boundedDepth(v any, depth int) bool {
	if depth > 128 {
		return false
	}
	switch x := v.(type) {
	case object:
		for _, item := range x {
			if !boundedDepth(item, depth+1) {
				return false
			}
		}
	case []any:
		for _, item := range x {
			if !boundedDepth(item, depth+1) {
				return false
			}
		}
	}
	return true
}

func merge(doc, patch object) {
	for k, v := range patch {
		child, ok := doc[k].(object)
		change, dict := v.(object)
		if ok && dict {
			merge(child, change)
		} else {
			doc[k] = v
		}
	}
}

func table(doc object, key string) (object, error) {
	if _, ok := doc[key]; !ok {
		doc[key] = object{}
	}
	child, ok := doc[key].(object)
	if !ok {
		return nil, fmt.Errorf("已有配置的 %s 不是对象，无法自动合并。", key)
	}
	return child, nil
}

func document(path string, before *string, extra string) (object, error) {
	doc := object{}
	var err error
	if before != nil {
		doc, err = parse(path, *before)
		if err != nil {
			return nil, err
		}
	}
	if extra != "" {
		patch, err := parse(path, extra)
		if err != nil {
			return nil, err
		}
		merge(doc, patch)
	}
	return doc, nil
}

func formatJSON(doc object) (*string, error) {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return nil, errors.New("无法输出 JSON 配置。")
	}
	s := out.String()
	return &s, nil
}

func apiBase(base string) string {
	if u, err := url.Parse(base); err == nil && strings.Trim(u.Path, "/") == "" {
		return strings.TrimRight(base, "/") + "/v1"
	}
	return base
}

func configureClaude(doc object, mode, base, model, token string) error {
	env, err := table(doc, "env")
	if err != nil {
		return err
	}
	for _, k := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN",
		"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"} {
		delete(env, k)
	}
	key := "ANTHROPIC_API_KEY"
	if mode == "gateway" {
		key = "ANTHROPIC_AUTH_TOKEN"
	}
	env[key] = token
	env["ANTHROPIC_BASE_URL"] = strings.TrimSuffix(base, "/v1")
	env["ANTHROPIC_MODEL"] = model
	for _, tier := range []string{"HAIKU", "SONNET", "OPUS"} {
		env["ANTHROPIC_DEFAULT_"+tier+"_MODEL"] = model
	}
	delete(doc, "apiKeyHelper")
	doc["model"] = model
	return nil
}

func configureOpenCode(doc object, base, model, token string) error {
	key, pkg, options, adapter := "providers", "package", "settings", "@opencode/ai/providers/openai-compatible"
	_, old := doc["provider"]
	_, current := doc["providers"]
	if old && !current {
		key, pkg, options, adapter = "provider", "npm", "options", "@ai-sdk/openai-compatible"
	}
	providers, err := table(doc, key)
	if err != nil {
		return err
	}
	doc["model"] = "relay/" + model
	providers["relay"] = object{
		"name": "Relay", pkg: adapter, options: object{"baseURL": apiBase(base), "apiKey": token},
		"models": object{model: object{"name": model}},
	}
	return nil
}

// Render returns precisely the set of files to deploy. Only custom mode can
// replace a malformed existing document. No incoming file or pointer is mutated.
func Render(p Profile, before map[string]*string, base, model, token string) (map[string]*string, error) {
	if err := Validate(p); err != nil {
		return nil, err
	}
	paths := PathsFor(p)
	result := map[string]*string{}
	if p.Mode == "custom" {
		result[paths[0]] = &p.Config
		if len(paths) == 2 {
			result[paths[1]] = &p.AuthConfig
		}
		return result, nil
	}
	path, extra := paths[0], p.Config
	if p.Agent == "gemini" {
		path, extra = paths[1], p.AuthConfig
	}
	doc, err := document(path, before[path], extra)
	if err != nil {
		return nil, err
	}
	switch p.Agent {
	case "gemini":
		merge(doc, object{
			"security": object{"auth": object{"selectedType": "gemini-api-key"}},
			"model":    object{"name": model},
		})
		result[paths[0]], err = renderEnv(before[paths[0]], p.Config, base, model, token)
	case "claude":
		err = configureClaude(doc, p.Mode, base, model, token)
	case "opencode":
		err = configureOpenCode(doc, base, model, token)
	case "codex":
		providers, e := table(doc, "model_providers")
		if e != nil {
			return nil, e
		}
		doc["model"], doc["model_provider"] = model, "relay"
		providers["relay"] = object{
			"name": "Relay", "base_url": apiBase(base), "wire_api": "responses",
			"experimental_bearer_token": token,
		}
		result[path], err = editTOML(before[path], doc)
	}
	if err != nil {
		return nil, err
	}
	if p.Agent != "codex" {
		result[path], err = formatJSON(doc)
		if err != nil {
			return nil, err
		}
	}
	for _, name := range paths {
		if _, err := parse(name, *result[name]); err != nil {
			return nil, err
		}
	}
	return result, nil
}
