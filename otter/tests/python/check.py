#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-only
#
# This file is part of the otter project:
#    https://github.com/ferret-linux/otter
# Copyright (C) 2026 otter contributors
#
# Usage: python3 tests/python/check.py
# Golden-render every embedded help screen with NO_COLOR=1.

from __future__ import annotations

import difflib
import os
import pathlib
import re
import subprocess
import sys
import tempfile

ROOT = pathlib.Path(__file__).resolve().parents[2]
HELP_DIR = ROOT / "internal" / "cli" / "show-file"
EXPECTED_HELP_FILES = 34
COLOR_TOKEN = re.compile(r"\{[0-5R]\}")


def fail(message: str) -> int:
    print(f"FAIL {message}", file=sys.stderr)
    return 1


def build_otter(destination: pathlib.Path) -> int:
    host_env = {key: value for key, value in os.environ.items() if key not in {"GOOS", "GOARCH", "CGO_ENABLED"}}
    result = subprocess.run(
        ["go", "build", "-o", str(destination), "./cmd/otter"],
        cwd=ROOT,
        env=host_env,
        capture_output=True,
        text=True,
        check=False,
    )
    if result.returncode != 0:
        print(result.stderr, end="", file=sys.stderr)
        return fail("go build for help checks")
    return 0


def first_difference(expected: str, actual: str) -> str:
    for line in difflib.unified_diff(
        expected.splitlines(keepends=True),
        actual.splitlines(keepends=True),
        fromfile="golden",
        tofile="cli",
        n=1,
    ):
        return line.rstrip("\n")
    return "(no line difference)"


def command_args(help_file: pathlib.Path) -> list[str]:
    stem = help_file.stem
    if stem == "otter":
        return []
    if not stem.startswith("otter_"):
        raise ValueError(f"unexpected help file name: {help_file.name}")
    return stem.removeprefix("otter_").split("_")


def check_holt_settings_migration() -> None:
    source = (ROOT.parent / "holt" / "src" / "pages" / "Settings.tsx").read_text(encoding="utf-8")
    main_source = (ROOT.parent / "holt" / "electron" / "main.ts").read_text(encoding="utf-8")

    expected = [
        "['settings', 'list', '--json']",
        "['settings', 'set', ...argv]",
        "String(values[e.field])",
        "if (e.field === 'rootful') continue;",
        "if (values[e.field] === initial[e.field]) continue;",
        "setInitial({ ...values });",
    ]
    for needle in expected:
        if needle not in source:
            raise SystemExit(f"Holt settings migration is missing: {needle}")
    for forbidden in ("--list-json", "--apply-json", "JSON.stringify(payload)"):
        if forbidden in source:
            raise SystemExit(f"Holt still uses the removed settings bridge: {forbidden}")

    rootless = main_source.split("const ROOTLESS_COMMANDS", 1)[1].split("]);", 1)[0]
    if "'settings'" in rootless:
        raise SystemExit("settings must not be added to Holt ROOTLESS_COMMANDS")


def main() -> int:
    help_files = sorted(HELP_DIR.glob("*.help"))
    if len(help_files) != EXPECTED_HELP_FILES:
        return fail(f"expected {EXPECTED_HELP_FILES} help files in {HELP_DIR}, found {len(help_files)}")

    with tempfile.TemporaryDirectory(prefix="otter-help-") as scratch:
        tmp = pathlib.Path(scratch)
        if os.environ.get("OTTER_BIN"):
            otter = pathlib.Path(os.environ["OTTER_BIN"]).expanduser()
            if not otter.is_absolute():
                otter = ROOT / otter
        else:
            otter = tmp / "otter"
            if build_otter(otter) != 0:
                return 1
        if not otter.is_file():
            return fail(f"otter binary not found: {otter}")

        home = tmp / "home"
        config = tmp / "config"
        home.mkdir()
        config.mkdir()
        env = dict(os.environ)
        env.update({"NO_COLOR": "1", "TERM": "dumb", "HOME": str(home), "XDG_CONFIG_HOME": str(config)})

        failures: list[str] = []
        for help_file in help_files:
            expected = COLOR_TOKEN.sub("", help_file.read_text(encoding="utf-8"))
            result = subprocess.run(
                [str(otter), *command_args(help_file), "--help"],
                cwd=ROOT,
                env=env,
                capture_output=True,
                text=True,
                check=False,
            )
            actual = result.stdout
            label = "otter " + " ".join(command_args(help_file)).strip()
            if result.returncode != 0:
                failures.append(f"{help_file.name}: exit {result.returncode}: {result.stderr.strip()}")
            elif result.stderr:
                failures.append(f"{help_file.name}: unexpected stderr: {result.stderr.strip()}")
            elif actual != expected:
                failures.append(f"{help_file.name}: {first_difference(expected, actual)}")
            else:
                print(f"ok   {label or 'otter'} --help")

        if failures:
            for failure in failures:
                print(f"FAIL {failure}", file=sys.stderr)
            return 1

    print(f"ok   golden help rendering: {len(help_files)} files, NO_COLOR=1")
    check_holt_settings_migration()
    print("ok   Holt settings public CLI migration")
    return 0


if __name__ == "__main__":
    sys.exit(main())
