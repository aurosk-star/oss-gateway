#!/usr/bin/env python3
"""Create a standalone deploy.sh release asset from the checked-out source."""

from __future__ import annotations

import argparse
import re
import shlex
from pathlib import Path


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--tag", required=True)
    parser.add_argument("--repository", required=True)
    parser.add_argument("output", type=Path)
    args = parser.parse_args()
    repository = args.repository.lower()
    if not re.fullmatch(r"[a-z0-9_.-]+/[a-z0-9_.-]+", repository):
        parser.error("expected an owner/repository name")
    if not re.fullmatch(r"v[a-zA-Z0-9_.-]{1,127}", args.tag):
        parser.error("expected a version tag starting with v")

    root = Path(__file__).resolve().parents[2]
    source = (root / "deploy.sh").read_text(encoding="utf-8")
    replacements = {
        "DEFAULT_API_IMAGE": f"ghcr.io/{repository}-api",
        "DEFAULT_WEB_IMAGE": f"ghcr.io/{repository}-web",
        "DEFAULT_RELEASE_TAG": args.tag,
        "PACKAGED_RELEASE_COMPOSE": (root / "compose.release.yml").read_text(encoding="utf-8"),
        "PACKAGED_S3_COMPOSE": (root / "compose.s3.yml").read_text(encoding="utf-8"),
    }
    lines = source.splitlines(keepends=True)
    for index, line in enumerate(lines):
        key = line.removesuffix("=\n")
        if key in replacements:
            lines[index] = f"{key}={shlex.quote(replacements.pop(key))}\n"
    if replacements:
        raise SystemExit(f"missing packaging markers: {', '.join(replacements)}")

    args.output.write_text("".join(lines), encoding="utf-8")
    args.output.chmod(0o755)


if __name__ == "__main__":
    main()
