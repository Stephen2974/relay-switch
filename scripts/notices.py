"""Generate release notices from the build interpreter and installed web tree.

Run with the same Python environment used by scripts.build_windows, after
installing web/package-lock.json. Reads local files only.
"""

import json
import platform
import ssl
import sys
import tomllib
from importlib import metadata
from pathlib import Path
from urllib.parse import urlsplit

from packaging.requirements import Requirement
from packaging.utils import canonicalize_name

ROOT = Path(__file__).resolve().parents[1]
WEB = ROOT / "web"
OUT = ROOT / "dist/THIRD_PARTY_NOTICES.txt"
DIVIDER = "=" * 78


def _read(path: Path) -> str:
    return path.read_text(encoding="utf-8-sig")


def _dependencies(requirements: list[str]) -> dict[str, metadata.Distribution]:
    """Follow installed dependency metadata with platform and extra markers."""
    pending = [(Requirement(r), "") for r in requirements]
    visited = set()
    result = {}
    while pending:
        req, extra = pending.pop()
        if req.marker and not req.marker.evaluate({"extra": extra}):
            continue
        name = canonicalize_name(req.name)
        dist = metadata.distribution(name)
        if not req.specifier.contains(dist.version, prereleases=True):
            raise SystemExit(f"{req} required, found {dist.version}. Sync the build environment.")
        result[name] = dist
        for enabled in {"", *req.extras}:
            if (name, enabled) not in visited:
                visited.add((name, enabled))
                pending.extend((Requirement(child), enabled) for child in dist.requires or ())
    return dict(sorted(result.items()))


def _notice_file(path) -> bool:
    return path.name.lower().partition(".")[0] in {
        "license",
        "licence",
        "notice",
        "copyright",
        "copying",
    }


def _texts(title: str, files: dict[str, Path]) -> str:
    if not files:
        raise SystemExit(f"No notice files found for {title}. Review this package before release.")
    parts = []
    for name, path in sorted(files.items()):
        text = _read(path).rstrip("\n")
        if not text.strip():
            raise SystemExit(f"Empty notice file for {title} in {name}")
        parts.append(f"--- {name} ---\n\n{text}")
    return "\n\n".join(parts)


def _native_components(dist) -> list[str]:
    """Use the CycloneDX inventories included with some binary wheels."""
    entries = []
    for path in dist.files or ():
        if "sboms" not in path.parts or path.suffix != ".json":
            continue
        sbom = json.loads(_read(path.locate()))
        if sbom.get("bomFormat") != "CycloneDX":
            continue
        for component in sbom.get("components", []):
            name, version = component["name"], component["version"]
            licenses = [
                item.get("expression") or item.get("license", {}).get("id")
                for item in component.get("licenses", [])
            ]
            info = ", ".join(filter(None, licenses))
            url = ""
            if component.get("purl", "").startswith("pkg:cargo/") and not component.get(
                "bom-ref", ""
            ).startswith("path+"):
                url = f"https://crates.io/crates/{name}/{version}"
            if name == "openssl":
                info = "Apache-2.0" if int(version.split(".")[0]) >= 3 else ""
                url = "https://openssl-library.org/source/license/index.html"
            entries.append(f"  {name} {version}  {info}  {url}".rstrip())
    return sorted(entries)


def _python_notice(name: str, dist, source: dict) -> str:
    title = f"{dist.metadata['Name']} {dist.version}"
    license_info = dist.metadata.get("License-Expression") or dist.metadata.get("License")
    url = source.get("url", "")
    if urlsplit(url).hostname != "files.pythonhosted.org":
        url = f"https://pypi.org/project/{name}/{dist.version}/#files"
    parts = [title, f"Source distribution  {url}"]
    if digest := source.get("hash"):
        parts.append(digest)
    if license_info:
        parts.append(f"License metadata  {license_info}")
    if name == "asyncssh":
        header = _read(dist.locate_file("asyncssh/__init__.py")).split("\n\n", 1)[0]
        parts.extend(("", header))
    if native := _native_components(dist):
        parts.extend(("", "Components reported by the wheel's CycloneDX inventory", *native))
    files = {
        str(f): f.locate()
        for f in dist.files or ()
        if _notice_file(f) or ".dist-info/licenses/" in str(f)
    }
    parts.extend(("", _texts(title, files)))
    return "\n".join(parts)


def _web_notices() -> list[str]:
    lock = json.loads(_read(WEB / "package-lock.json"))
    notices = []
    for location, item in sorted(lock["packages"].items()):
        if not location or item.get("dev"):
            continue
        package = (WEB / location).resolve()
        if not package.is_relative_to(WEB / "node_modules"):
            raise SystemExit(f"Unexpected web package location {location}")
        if not package.exists() and (item.get("optional") or item.get("devOptional")):
            continue
        manifest = json.loads(_read(package / "package.json"))
        name, version = manifest["name"], manifest["version"]
        if item["version"] != version:
            raise SystemExit(f"Mismatch for {location}. Reinstall web dependencies from the lock.")
        files = {p.name: p for p in package.iterdir() if p.is_file() and _notice_file(p)}
        title = f"{name} {version}"
        notices.append(
            f"{title}\nhttps://www.npmjs.com/package/{name}/v/{version}\n"
            f"License metadata  {item.get('license', 'See below')}\n\n{_texts(title, files)}"
        )
    return notices


def _interpreter_notice() -> str:
    base = Path(sys.base_prefix)
    version = platform.python_version()
    license_path = next((p for p in (base / "LICENSE.txt", base / "LICENSE") if p.is_file()), None)
    if not license_path:
        raise SystemExit("The build interpreter's license file is missing.")
    return (
        f"CPython {version} ({platform.system()} {platform.machine()})\n"
        f"https://www.python.org/ftp/python/{version}/Python-{version}.tar.xz\n"
        f"https://docs.python.org/{sys.version_info.major}.{sys.version_info.minor}/license.html\n"
        f"Python ssl module  {ssl.OPENSSL_VERSION}\n"
        "https://openssl-library.org/source/license/index.html\n\n"
        + _texts("CPython", {license_path.name: license_path})
    )


def main():
    project = tomllib.loads(_read(ROOT / "pyproject.toml"))["project"]
    lock = tomllib.loads(_read(ROOT / "uv.lock"))
    sources = {(p["name"], p["version"]): p.get("sdist", {}) for p in lock["package"]}
    runtime = _dependencies(project["dependencies"])
    packaging = _dependencies(["pyinstaller"])
    web = _web_notices()

    def python_notices(packages):
        for name, dist in packages.items():
            if (name, dist.version) not in sources:
                raise SystemExit(f"{name} {dist.version} not in uv.lock. Sync before packaging.")
            yield _python_notice(name, dist, sources[name, dist.version])

    sections = [
        (
            "Third-party notices for Relay\n\n"
            "These notices apply to the identified third-party components only.\n"
            "The executable includes a Python runtime, Python libraries and web assets.\n"
            "Source links for the installed Python distributions are provided below.\n"
            "Web packages follow the production dependency tree in package-lock.json.\n"
            "The final section also credits packaging tools used at build time.\n"
            "For the bootloader exception and runtime hooks see PyInstaller COPYING.txt.\n"
            "https://pyinstaller.org/en/stable/license.html"
        ),
        _interpreter_notice(),
        "Python runtime dependencies",
        *python_notices(runtime),
        "Web dependencies",
        *web,
        "PyInstaller and build dependencies",
        *python_notices(packaging),
    ]
    OUT.parent.mkdir(exist_ok=True)
    OUT.write_text(f"\n\n{DIVIDER}\n\n".join(sections) + "\n", encoding="utf-8", newline="\n")
    print(
        f"Generated {OUT.name} with CPython, {len(runtime)} Python packages, "
        f"{len(web)} web packages and {len(packaging)} build packages."
    )


if __name__ == "__main__":
    main()
