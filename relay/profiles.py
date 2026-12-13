"""Agent-specific rendering and conservative, structural deployment previews."""

import io
import json
import re
from collections.abc import Mapping, MutableMapping
from urllib.parse import urlsplit

import tomlkit
from dotenv.parser import parse_stream
from tomlkit.exceptions import TOMLKitError

PATHS = {
    "codex": (".codex/config.toml", ".codex/auth.json"),
    "claude": (".claude/settings.json",),
    "opencode": (".config/opencode/opencode.json",),
    "gemini": (".gemini/.env", ".gemini/settings.json"),
}
PROTOCOLS = {"codex": "openai", "claude": "anthropic", "gemini": "gemini", "opencode": "chat"}
MAX_FILE = 256 * 1024


class ConfigError(Exception):
    pass


def paths_for(profile):
    paths = PATHS[profile["agent"]]
    if profile["agent"] == "gemini" and profile["mode"] != "custom":
        return list(paths)
    return list(paths if profile["authConfig"] else paths[:1])


def _unique(pairs):
    obj = dict(pairs)
    if len(obj) != len(pairs):
        raise ValueError("duplicate JSON keys")
    return obj


def _bindings(raw):
    seen = set()
    for item in parse_stream(io.StringIO(raw)):
        if item.error or (
            item.key
            and (item.key in seen or not re.fullmatch(r"[a-zA-Z_][a-zA-Z0-9_.-]*", item.key))
        ):
            raise ValueError("invalid .env assignment")
        seen.add(item.key)
        yield item


def parse(path: str, raw: str):
    try:
        if "\0" in raw or len(raw.encode()) > MAX_FILE:
            raise ConfigError(f"~/{path} 含有空字符或超过 256 KiB。")
        raw = raw.removeprefix("\ufeff")
        if path.endswith(".env"):
            return {item.key: item.value for item in _bindings(raw) if item.key}
        if path.endswith(".toml"):
            return tomlkit.parse(raw)
        data = json.loads(raw, object_pairs_hook=_unique)
        if not isinstance(data, dict):
            raise TypeError()
        json.dumps(data, allow_nan=False, ensure_ascii=False).encode()
        return data
    except (ValueError, TypeError, RecursionError, TOMLKitError, OverflowError):
        raise ConfigError(
            f"请检查 ~/{path} 格式、重复字段及编码。仅支持 UTF-8 和严格 JSON、TOML 或 .env。"
        ) from None


def validate(profile):
    if profile["mode"] == "custom" and not profile["config"].strip():
        raise ConfigError("请导入或输入配置文件。")
    if profile["authConfig"] and len(PATHS[profile["agent"]]) == 1:
        raise ConfigError("该 Agent 不使用第二个配置文件。")
    if profile["agent"] == "codex" and profile["mode"] != "custom" and profile["authConfig"]:
        raise ConfigError("自动配置不需要 auth.json，请清空第二个文件或使用自定义模式。")
    for path, raw in zip(PATHS[profile["agent"]], (profile["config"], profile["authConfig"])):
        if raw:
            parse(path, raw)


def _merge(table, patch):
    for k, v in patch.items():
        if isinstance(table.get(k), MutableMapping) and isinstance(v, Mapping):
            _merge(table[k], v)
        else:
            table[k] = v


def _table(root, name):
    if name not in root:
        root[name] = {}
    child = root[name]
    if not isinstance(child, MutableMapping):
        raise ConfigError(f"已有配置的 {name} 不是对象，无法自动合并。")
    return child


def _json(data):
    return json.dumps(data, indent=2, ensure_ascii=False, allow_nan=False) + "\n"


def _env_merge(original, extra, values):
    try:
        if any(re.search(r"['\\$\r\n]", value) for value in values.values()):
            raise ConfigError("Gemini 的地址、模型名和密钥不能含有引号、反斜杠、美元符或换行。")
        extra_items = list(_bindings(extra.removeprefix("\ufeff")))
        overrides = {i.key for i in extra_items if i.key} | values.keys()
        kept = "".join(
            i.original.string
            for i in _bindings(original.removeprefix("\ufeff"))
            if i.key not in overrides
        )
        # Extra settings are an overlay. Reapplying it must not duplicate comments.
        kept = kept.rstrip("\r\n")
        additions = [
            i.original.string.strip() for i in extra_items if i.key and i.key not in values
        ]
        managed = [f"{k}='{v}'" for k, v in values.items()]
        return "\n".join(([kept] if kept else []) + additions + managed) + "\n"
    except ValueError:
        raise ConfigError("现有 .env 格式无效，无法安全合并。") from None


def _document(path, existing, extra):
    doc = (
        parse(path, existing)
        if existing is not None
        else (tomlkit.document() if path.endswith(".toml") else {})
    )
    if extra:
        _merge(doc, parse(path, extra))
    return doc


def render(profile, before, base="", model="", token=""):
    """Only replace entire files when explicitly requested through custom mode."""
    agent = profile["agent"]
    path, *other = paths_for(profile)
    if profile["mode"] == "custom":
        return dict(zip([path, *other], [profile["config"], profile["authConfig"]]))

    if agent == "gemini":
        settings = _document(other[0], before[other[0]], profile["authConfig"])
        _merge(
            settings,
            {
                "security": {"auth": {"selectedType": "gemini-api-key"}},
                "model": {"name": model},
            },
        )
        result = {
            path: _env_merge(
                before[path] or "",
                profile["config"],
                {
                    "GEMINI_API_KEY": token,
                    "GOOGLE_GEMINI_BASE_URL": base.removesuffix("/v1beta"),
                    "GEMINI_MODEL": model,
                },
            ),
            other[0]: _json(settings),
        }
    else:
        doc = _document(path, before[path], profile["config"])
        if agent == "claude":
            env = _table(doc, "env")
            key = "ANTHROPIC_AUTH_TOKEN" if profile["mode"] == "gateway" else "ANTHROPIC_API_KEY"
            for k in (
                "ANTHROPIC_API_KEY",
                "ANTHROPIC_AUTH_TOKEN",
                "CLAUDE_CODE_OAUTH_TOKEN",
                "CLAUDE_CODE_USE_BEDROCK",
                "CLAUDE_CODE_USE_VERTEX",
                "CLAUDE_CODE_USE_FOUNDRY",
            ):
                if k != key:
                    env.pop(k, None)
            env.update(
                {
                    "ANTHROPIC_BASE_URL": base.removesuffix("/v1"),
                    key: token,
                    "ANTHROPIC_MODEL": model,
                }
            )
            for tier in ("HAIKU", "SONNET", "OPUS"):
                env[f"ANTHROPIC_DEFAULT_{tier}_MODEL"] = model
            doc.pop("apiKeyHelper", None)
            doc["model"] = model
        else:
            if not urlsplit(base).path.strip("/"):
                base += "/v1"
            if agent == "codex":
                doc["model"] = model
                doc["model_provider"] = "relay"
                _table(doc, "model_providers")["relay"] = {
                    "name": "Relay",
                    "base_url": base,
                    "wire_api": "responses",
                    "experimental_bearer_token": token,
                }
            elif agent == "opencode":
                legacy = "provider" in doc and "providers" not in doc
                doc["model"] = "relay/" + model
                _table(doc, "provider" if legacy else "providers")["relay"] = {
                    "name": "Relay",
                    ("npm" if legacy else "package"): (
                        "@ai-sdk/openai-compatible"
                        if legacy
                        else "@opencode/ai/providers/openai-compatible"
                    ),
                    ("options" if legacy else "settings"): {"baseURL": base, "apiKey": token},
                    "models": {model: {"name": model}},
                }
        result = {path: tomlkit.dumps(doc) if agent == "codex" else _json(doc)}
    for path, value in result.items():
        parse(path, value)
    return result


_VISIBLE = {
    "model",
    "model_provider",
    "wire_api",
    "model_reasoning_effort",
    "selectedType",
    "GEMINI_MODEL",
    "ANTHROPIC_MODEL",
    "ANTHROPIC_DEFAULT_HAIKU_MODEL",
    "ANTHROPIC_DEFAULT_SONNET_MODEL",
    "ANTHROPIC_DEFAULT_OPUS_MODEL",
}
_URLS = {"base_url", "baseURL", "ANTHROPIC_BASE_URL", "GOOGLE_GEMINI_BASE_URL"}


def _redact(value, key="", depth=0):
    if depth > 12:
        return "••••"
    if isinstance(value, Mapping):
        return {k: _redact(v, k, depth + 1) for k, v in value.items()}
    if key in _VISIBLE and isinstance(value, str) and re.fullmatch(r"[\w.:/@+-]{1,150}", value):
        return str(value)
    if key in _URLS and isinstance(value, str):
        try:
            url = urlsplit(value)
            if url.scheme in ("http", "https") and url.hostname and url.username is None:
                return f"{url.scheme}://{url.netloc}" + (
                    url.path if url.path in ("", "/v1", "/v1beta") else "/…"
                )
        except ValueError:
            pass
    if isinstance(value, (int, float, bool)) and not re.search(
        r"pass|key|token|secret|auth", key, re.IGNORECASE
    ):
        return value.unwrap() if hasattr(value, "unwrap") else value
    return "••••"


def preview_text(path, content):
    if content is None:
        return None
    try:
        obj = _redact(parse(path, content))
        if path.endswith(".env"):
            return "\n".join(f"{k}={v}" for k, v in obj.items())
        if path.endswith(".toml"):
            return tomlkit.dumps(obj)
        return _json(obj)
    except (ConfigError, ValueError, TypeError, RecursionError, TOMLKitError):
        return "（无法解析，已隐藏文件内容）"
