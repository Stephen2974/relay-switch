"""Compile the local web bundle and Python app into a single console executable."""

import platform
import struct
import sys
from pathlib import Path

import PyInstaller.__main__
import resvg_py

ROOT = Path(__file__).resolve().parents[1]


def icon() -> Path:
    """Encode the web app's vector logo at the native Windows icon sizes."""
    path = ROOT / "build" / "relay.ico"
    path.parent.mkdir(exist_ok=True)
    sizes = [16, 24, 32, 48, 64, 128, 256]
    directory = bytearray(struct.pack("<HHH", 0, 1, len(sizes)))
    images = bytearray()
    for size in sizes:
        png = resvg_py.svg_to_bytes(
            svg_path=str(ROOT / "web/public/relay.svg"), width=size, height=size
        )
        offset = 6 + 16 * len(sizes) + len(images)
        directory.extend(
            struct.pack("<BBBBHHII", size % 256, size % 256, 0, 0, 1, 32, len(png), offset)
        )
        images.extend(png)
    path.write_bytes(directory + images)
    return path


def main():
    if sys.platform != "win32" or platform.machine().lower() not in {"amd64", "x86_64"}:
        raise SystemExit("Build this target on 64-bit Windows.")
    assets = ROOT / "web/dist"
    notices = ROOT / "dist/THIRD_PARTY_NOTICES.txt"
    if not (assets / "index.html").is_file() or not notices.is_file():
        raise SystemExit("Build web/dist and run python -m scripts.notices first.")
    PyInstaller.__main__.run(
        [
            "--noconfirm",
            "--clean",
            "--onefile",
            "--console",
            "--noupx",
            "--name",
            "Relay-Windows-x64",
            "--icon",
            str(icon()),
            "--specpath",
            str(ROOT / "build"),
            "--distpath",
            str(ROOT / "dist"),
            "--add-data",
            f"{assets}:relay/static",
            "--add-data",
            f"{notices}:.",
            "--hidden-import",
            "uvicorn.protocols.http.h11_impl",
            "--hidden-import",
            "uvicorn.lifespan.off",
            "--hidden-import",
            "uvicorn.loops.asyncio",
            "--hidden-import",
            "uvicorn.logging",
            "--exclude-module",
            "pytest",
            "--exclude-module",
            "tkinter",
            "--exclude-module",
            "resvg_py",
            str(ROOT / "launcher.py"),
        ]
    )


if __name__ == "__main__":
    main()
