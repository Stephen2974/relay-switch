"""Check real output formats, stale setting removal and safe preview behavior."""

import io
import json
import tomllib

import pytest
from dotenv import dotenv_values

from relay import profiles

TOKEN = "credential-keep-private"
MODEL = "my-model"
GATEWAY = "http://127.0.0.1:17431"
UPSTREAM = "https://models.example.org"


def profile(agent, mode, config="", second=""):
    return {"agent": agent, "mode": mode, "config": config, "authConfig": second}


def deploy(item, before, base):
    profiles.validate(item)
    assert set(before) == set(profiles.paths_for(item))
    after = profiles.render(item, before, base, MODEL, TOKEN)
    assert after == profiles.render(item, after, base, MODEL, TOKEN)
    for path, text in after.items():
        assert TOKEN not in profiles.preview_text(path, text)
    return after


@pytest.mark.parametrize(
    ("agent", "config", "second"),
    [
        ("codex", '# partial file\r\nmodel = "special"\r\n', ""),
        ("codex", 'model = "special"\n', '{"OPENAI_API_KEY":"credential-keep-private"}'),
        ("claude", '\ufeff{"env":{"FOO":"custom"}}\n', ""),
        ("opencode", '{"model": "custom/v1"}\n', ""),
        ("gemini", 'GEMINI_API_KEY="credential-keep-private"\r\n', ""),
        ("gemini", "PROMPT='a b'\n", '{"model":{"name":"custom"}}'),
    ],
)
def test_custom_preserves_exact_text_and_omits_missing_second_file(agent, config, second):
    item = profile(agent, "custom", config, second)
    paths = profiles.PATHS[agent]
    expected = {paths[0]: config}
    if second:
        expected[paths[1]] = second
    assert deploy(item, dict.fromkeys(expected, "bad old config"), GATEWAY) == expected


@pytest.mark.parametrize(("mode", "base"), [("direct", UPSTREAM), ("gateway", GATEWAY)])
def test_codex_keeps_existing_settings_and_comments(mode, base):
    item = profile(
        "codex",
        mode,
        'model_reasoning_effort = "high"\n[mcp_servers.extra]\ncommand = "example"\n',
    )
    path = ".codex/config.toml"
    before = {
        path: (
            '# keep this\nmodel = "old"\n[projects."/home/work"]\ntrust_level = "trusted"\n'
            '[model_providers.old]\nname = "Existing"\n[model_providers.relay]\nenv_key = "STALE"\n'
        )
    }
    result = deploy(item, before, base)
    assert "# keep this" in result[path]
    data = tomllib.loads(result[path])
    assert data["model"] == MODEL
    assert data["model_provider"] == "relay"
    assert data["model_reasoning_effort"] == "high"
    assert data["projects"]["/home/work"]["trust_level"] == "trusted"
    assert data["mcp_servers"]["extra"]["command"] == "example"
    assert data["model_providers"]["old"]["name"] == "Existing"
    assert data["model_providers"]["relay"] == {
        "name": "Relay",
        "wire_api": "responses",
        "base_url": base + "/v1",
        "experimental_bearer_token": TOKEN,
    }


@pytest.mark.parametrize(
    ("mode", "base", "key"),
    [("direct", UPSTREAM, "ANTHROPIC_API_KEY"), ("gateway", GATEWAY, "ANTHROPIC_AUTH_TOKEN")],
)
def test_claude_removes_competing_credentials_and_sets_all_tiers(mode, base, key):
    path = ".claude/settings.json"
    item = profile("claude", mode, '{"env":{"OVERLAY":"ok"}}')
    old = {
        "apiKeyHelper": "old-helper",
        "permissions": {"deny": ["Bash(*)"]},
        "env": {
            "ANTHROPIC_AUTH_TOKEN": "stale",
            "ANTHROPIC_API_KEY": "stale",
            "CLAUDE_CODE_OAUTH_TOKEN": "stale",
            "CLAUDE_CODE_USE_VERTEX": "stale",
            "CLAUDE_CODE_USE_BEDROCK": "stale",
            "CLAUDE_CODE_USE_FOUNDRY": "stale",
            "EXISTING": "keep me",
        },
    }
    result = deploy(item, {path: json.dumps(old)}, base + "/v1")
    data = json.loads(result[path])
    assert "apiKeyHelper" not in data and "stale" not in result[path]
    assert data["permissions"] == old["permissions"]
    assert data["model"] == MODEL
    env = data["env"]
    assert env["ANTHROPIC_BASE_URL"] == base
    assert env[key] == TOKEN
    assert env["ANTHROPIC_MODEL"] == MODEL
    assert env["EXISTING"] == "keep me" and env["OVERLAY"] == "ok"
    for tier in ("HAIKU", "SONNET", "OPUS"):
        assert env[f"ANTHROPIC_DEFAULT_{tier}_MODEL"] == MODEL


@pytest.mark.parametrize(("mode", "base"), [("direct", UPSTREAM), ("gateway", GATEWAY)])
def test_gemini_merges_two_files_without_duplicates(mode, base):
    env, settings = profiles.PATHS["gemini"]
    item = profile(
        "gemini",
        mode,
        'PROMPT="multiline\nvalue"\nGEMINI_API_KEY=ignored\n',
        '{"security":{"auth":{"other":true}}}',
    )
    before = {
        env: "# keep this\nGEMINI_MODEL=old\nPROMPT=old\nexport EXTRA='a # b'\n",
        settings: '{"security":{"auth":{"selectedType":"oauth-personal"}},"ui":{"show":true}}',
    }
    result = deploy(item, before, base + "/v1beta")
    assert "# keep this" in result[env]
    assert result[env].count("PROMPT=") == 1
    values = dotenv_values(stream=io.StringIO(result[env]), interpolate=False)
    assert values == {
        "GEMINI_MODEL": MODEL,
        "GEMINI_API_KEY": TOKEN,
        "GOOGLE_GEMINI_BASE_URL": base,
        "PROMPT": "multiline\nvalue",
        "EXTRA": "a # b",
    }
    data = json.loads(result[settings])
    assert data["ui"] == {"show": True}
    assert data["security"]["auth"] == {"selectedType": "gemini-api-key", "other": True}
    assert data["model"]["name"] == MODEL


@pytest.mark.parametrize(("mode", "base"), [("direct", UPSTREAM), ("gateway", GATEWAY)])
@pytest.mark.parametrize("legacy", [False, True])
def test_opencode_uses_existing_provider_format(mode, base, legacy):
    path = ".config/opencode/opencode.json"
    item = profile("opencode", mode, '{"theme":"test"}')
    key = "provider" if legacy else "providers"
    initial = {key: {"unrelated": {"name": "Existing"}}}
    result = deploy(item, {path: json.dumps(initial)}, base + "/v1")
    data = json.loads(result[path])
    assert data["theme"] == "test"
    assert data["model"] == "relay/" + MODEL
    assert data[key]["unrelated"] == initial[key]["unrelated"]
    provider = data[key]["relay"]
    assert MODEL in provider["models"]
    options = provider["options" if legacy else "settings"]
    assert options["apiKey"] == TOKEN
    assert options["baseURL"] == base + "/v1"


@pytest.mark.parametrize("agent", ["codex", "claude", "gemini", "opencode"])
def test_new_configuration_is_stable(agent):
    item = profile(agent, "gateway")
    deploy(item, dict.fromkeys(profiles.paths_for(item)), GATEWAY)


@pytest.mark.parametrize(
    "item",
    [
        profile("codex", "custom", "\n"),
        profile("codex", "custom", "broken = ["),
        profile("codex", "custom", "a = 1\na = 2"),
        profile("codex", "direct", "", "{}"),
        profile("claude", "custom", "[]"),
        profile("claude", "custom", '{"env":{},"env":{}}'),
        profile("claude", "custom", '{"value":NaN}'),
        profile("claude", "custom", "{}", "{}"),
        profile("gemini", "custom", "NOT VALID=1"),
        profile("gemini", "custom", "TEST='missing"),
        profile("gemini", "custom", "VALUE=\0"),
        profile("gemini", "custom", "X=" + "字" * 100_000),
        profile("gemini", "custom", "MODEL=name", "{bad}"),
    ],
)
def test_invalid_profile_rejected(item):
    with pytest.raises(profiles.ConfigError):
        profiles.validate(item)


@pytest.mark.parametrize(
    ("agent", "existing"),
    [
        ("codex", 'model_providers = "invalid"'),
        ("claude", '{"env":[]}'),
        ("opencode", '{"providers":false}'),
        ("gemini", "not a valid assignment"),
    ],
)
def test_automatic_merge_rejects_malformed_or_conflicting_remote_data(agent, existing):
    item = profile(agent, "gateway")
    paths = profiles.paths_for(item)
    before = dict.fromkeys(paths)
    before[paths[0]] = existing
    with pytest.raises(profiles.ConfigError):
        profiles.render(item, before, GATEWAY, MODEL, TOKEN)


@pytest.mark.parametrize("token", ["a'b", "a\nb", "a$b", "a\\b"])
def test_gemini_managed_values_reject_ambiguous_env_content(token):
    item = profile("gemini", "gateway")
    with pytest.raises(profiles.ConfigError):
        profiles.render(item, dict.fromkeys(profiles.paths_for(item)), GATEWAY, MODEL, token)


@pytest.mark.parametrize(
    ("path", "text"),
    [
        ("config.toml", "timeout = 42 # private\nrate = 3.14 # private\n"),
        ("config.toml", 'base_url = "https://:private@example.test/v1"'),
        ("config.toml", 'base_url = "https://example.test/private?key=private"'),
        ("config.toml", 'base_url = "https://user:private@example.test/v1"'),
        ("config.toml", 'api_key = "private"\nargs = ["private"]'),
        ("settings.json", '{"nested":{"token":"private","value":"private"}}'),
        ("settings.json", "malformed-private"),
        (".env", "A='private'\n# private\nPASSWORD=private\n"),
    ],
)
def test_preview_never_includes_secrets_from_values_comments_or_credentials(path, text):
    assert "private" not in profiles.preview_text(path, text)
    assert profiles.preview_text(path, None) is None


def test_preview_keeps_model_and_public_endpoint():
    text = 'model = "my-model"\nbase_url = "https://example.org/v1"\nkey = "private"\n'
    safe = tomllib.loads(profiles.preview_text("config.toml", text))
    assert safe["model"] == "my-model"
    assert safe["base_url"] == "https://example.org/v1"
    assert safe["key"] != "private"
