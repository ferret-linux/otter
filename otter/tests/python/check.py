#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-3.0-only
#
# This file is part of the otter project:
#    https://github.com/reynard-linux/otter
# Copyright (C) 2026 otter contributors
#
# Usage: python3 tests/python/check.py
# Golden-render every embedded help screen with NO_COLOR=1.

from __future__ import annotations

import difflib
import os
import pathlib
import re
import shutil
import signal
import subprocess
import sys
import tempfile
import threading
import time

ROOT = pathlib.Path(__file__).resolve().parents[2]
HELP_DIR = ROOT / "internal" / "cli" / "show-file"
EXPECTED_HELP_FILES = 48
BUILTIN_HELP_FILE = HELP_DIR / "builtin" / "otter_help.help"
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


def check_help_box(name: str, text: str) -> None:
    """Every row of a help box closes its border at the same width."""
    closing = {"╭": "╮", "├": "┤", "╰": "╯"}
    widths: set[int] = set()
    for number, raw in enumerate(text.splitlines(), 1):
        line = COLOR_TOKEN.sub("", raw)
        if not line:
            continue
        if line[0] in closing:
            if line[-1] != closing[line[0]]:
                raise SystemExit(f"{name}:{number}: mismatched box border: {line}")
            widths.add(len(line))
        elif line[0] == "│":
            if line[-1] != "│":
                raise SystemExit(f"{name}:{number}: mismatched box border: {line}")
            widths.add(len(line))
    if len(widths) > 1:
        raise SystemExit(f"{name}: inconsistent border widths: {sorted(widths)}")


def check_help_boxes(help_files: list[pathlib.Path]) -> None:
    for help_file in help_files:
        check_help_box(help_file.name, help_file.read_text(encoding="utf-8"))


def check_hidden_flags() -> None:
    forbidden = re.compile(r"--list-json|--apply-json")
    excluded = {".git", "bin", "dist", "node_modules", "tests"}
    search_roots = (ROOT, ROOT.parent / "holt" / "src", ROOT.parent / "holt" / "electron")
    for base in search_roots:
        if not base.exists():
            continue
        for path in base.rglob("*"):
            if not path.is_file() or any(part in excluded for part in path.relative_to(base).parts):
                continue
            try:
                text = path.read_text(encoding="utf-8")
            except (OSError, UnicodeDecodeError):
                continue
            if forbidden.search(text):
                raise SystemExit(f"removed settings bridge flag still present in {path}")

    settings_doc = (
        ROOT / "pkg" / "commands" / "assets" / "docs" / "03.Commands" / "28.settings.md"
    ).read_text(encoding="utf-8")
    if forbidden.search(settings_doc) or "former hidden GUI bridge flags have been removed" not in settings_doc:
        raise SystemExit("28.settings.md still documents the removed settings bridge flags")

    hidden_doc = (ROOT / "pkg" / "commands" / "assets" / "docs" / "09.Hidden APIs.md").read_text(encoding="utf-8")
    for flag in ("--sudo-command", "--container-manager"):
        if flag not in hidden_doc:
            raise SystemExit(f"hidden global flag {flag} is not documented")
        for base in (ROOT / "completions", HELP_DIR):
            for path in base.rglob("*"):
                if not path.is_file():
                    continue
                try:
                    text = path.read_text(encoding="utf-8")
                except (OSError, UnicodeDecodeError):
                    continue
                if flag in text:
                    raise SystemExit(f"hidden global flag {flag} leaked into {path}")


def check_reciprocal_links() -> None:
    backup_help = COLOR_TOKEN.sub("", (HELP_DIR / "otter_backup.help").read_text(encoding="utf-8"))
    restore_help = COLOR_TOKEN.sub("", (HELP_DIR / "otter_restore.help").read_text(encoding="utf-8"))
    if 'Commands › backup' not in restore_help or 'Commands › restore' not in backup_help:
        raise SystemExit("backup and restore help files are not reciprocal")

    docs = ROOT / "pkg" / "commands" / "assets" / "docs" / "03.Commands"
    backup_doc = (docs / "17.backup.md").read_text(encoding="utf-8")
    restore_doc = (docs / "25.restore.md").read_text(encoding="utf-8")
    if "`otter backup`" not in restore_doc or "`otter restore`" not in backup_doc:
        raise SystemExit("backup and restore documentation pages are not reciprocal")


CONTAINER_ASSETS = ROOT / "internal" / "insidecontainer" / "assets"
CONTAINER_PYTHON_SCRIPTS = (
    "otter",
    "otter-doctor",
    "otter-export",
    "otter-host-exec",
    "otter-redirect",
    "otter-service",
    "otter-subreaper",
)
# In-container helpers run on each image's own python3. The oldest supported
# base, Amazon Linux 2023, ships Python 3.9.
MIN_CONTAINER_PYTHON = (3, 9)


def fstring_312_only_forms(source: str) -> list[tuple[int, str]]:
    """Return PEP 701 f-string forms that Python < 3.12 cannot parse.

    ast.parse(feature_version=...) does not model these, so they are found
    with the 3.12+ tokenizer, which exposes the expression parts of f-strings.
    """
    import io
    import tokenize

    start = {getattr(tokenize, name) for name in ("FSTRING_START", "TSTRING_START") if hasattr(tokenize, name)}
    end = {getattr(tokenize, name) for name in ("FSTRING_END", "TSTRING_END") if hasattr(tokenize, name)}
    middle = {getattr(tokenize, name) for name in ("FSTRING_MIDDLE", "TSTRING_MIDDLE") if hasattr(tokenize, name)}
    quotes: list[str] = []
    found: list[tuple[int, str]] = []
    for token in tokenize.generate_tokens(io.StringIO(source).readline):
        if token.type in start:
            quote = token.string.lstrip("rRbBuUfFtT")[:1]
            if quotes and quote == quotes[-1]:
                found.append((token.start[0], "nested f-string reuses the enclosing quote"))
            quotes.append(quote)
        elif token.type in end:
            quotes.pop()
        elif quotes and token.type not in middle:
            if token.type == tokenize.COMMENT:
                found.append((token.start[0], "comment inside an f-string expression"))
            elif token.type == tokenize.STRING:
                if "\\" in token.string:
                    found.append((token.start[0], "backslash inside an f-string expression"))
                if token.string.lstrip("rRbBuU")[:1] == quotes[-1]:
                    found.append((token.start[0], "string reuses the enclosing f-string quote"))
    return found


def check_container_help_plain() -> None:
    """In-box help piped elsewhere has no colour codes, as otter's own help."""
    for name in ("otter", "otter-doctor", "otter-export", "otter-host-exec", "otter-redirect", "otter-service"):
        with tempfile.TemporaryDirectory(prefix="otter-help-") as home:
            result = subprocess.run(
                [sys.executable, str(CONTAINER_ASSETS / name), "--help"], capture_output=True, text=True,
                env={"PATH": os.environ.get("PATH", ""), "TERM": "xterm-256color", "HOME": home}, timeout=30,
            )
        if result.returncode != 0 or "\033[" in result.stdout or "Usage" not in result.stdout:
            raise SystemExit(f"{name} --help piped: exit {result.returncode}, coloured or empty:\n{result.stdout[:300]}")
        check_container_help_template(name, result.stdout)
    parse_args = CONTAINER_ASSETS / "initialization-scripts" / "helpers" / "parse_args.sh"
    result = subprocess.run(["sh", "-c", '. "$1"; show_help', "sh", str(parse_args)],
                            capture_output=True, text=True, timeout=30)
    check_container_help_template("otter-init", result.stdout)
    print("ok   in-box help piped elsewhere is plain")
    print("ok   in-box help follows otter's help template")


def check_container_help_template(name: str, text: str) -> None:
    """In-box help is laid out as otter's own help screens are."""
    check_help_box(name, text)
    lines = text.splitlines()
    if not re.fullmatch(r"│ ⦿  \S.*\S  ⦿ +│", lines[1]):
        raise SystemExit(f"{name}: title is not '⦿  title  ⦿': {lines[1]}")
    if re.search(r"<[a-z|-]+>|\[[a-z.]+\]", text):
        raise SystemExit(f"{name}: placeholders use <x> or [x] rather than ⟮x⟯")
    for heading in ("▸ Usage:", "▸ Extras:", "▸ See also:"):
        if f"│ {heading}" not in text:
            raise SystemExit(f"{name}: no '{heading}' section")
    if not re.search(r'See "(Commands|Concepts) › [A-Za-z -]+" in (documentation|docs)\.', text):
        raise SystemExit(f"{name}: See also does not point at its documentation page")


def check_container_python_syntax() -> None:
    for name in CONTAINER_PYTHON_SCRIPTS:
        path = CONTAINER_ASSETS / name
        source = path.read_text(encoding="utf-8")
        try:
            compile(source, str(path), "exec")
            import ast

            ast.parse(source, str(path), feature_version=MIN_CONTAINER_PYTHON)
        except SyntaxError as err:
            raise SystemExit(f"{name}:{err.lineno}: not valid Python {MIN_CONTAINER_PYTHON}: {err.msg}") from err
        if sys.version_info >= (3, 12):
            for line, problem in fstring_312_only_forms(source):
                raise SystemExit(f"{name}:{line}: {problem} needs Python 3.12")


def check_host_spawn_pins() -> None:
    pattern = re.compile(r'^HOST_SPAWN_VERSION\s*=\s*"([^"]+)"', re.M)
    versions = {}
    for path in (
        CONTAINER_ASSETS / "otter-host-exec",
        CONTAINER_ASSETS / "otter-doctor",
        ROOT.parent / "images" / "scripts" / "install-host-spawn.sh",
    ):
        match = pattern.search(path.read_text(encoding="utf-8"))
        if not match:
            raise SystemExit(f"{path.name}: HOST_SPAWN_VERSION not found")
        versions[path.name] = match.group(1)
    if len(set(versions.values())) != 1:
        raise SystemExit(f"host-spawn versions disagree: {versions}")
    source = (CONTAINER_ASSETS / "otter-host-exec").read_text(encoding="utf-8")
    table = re.search(r"^HOST_SPAWN_SHA256 = \{(.*?)^\}", source, re.M | re.S)
    if not table:
        raise SystemExit("otter-host-exec: HOST_SPAWN_SHA256 not found")
    digests = dict(re.findall(r'"([a-z0-9_]+)": "([^"]*)"', table.group(1)))
    if set(digests) != {"x86_64", "aarch64"}:
        raise SystemExit(f"otter-host-exec: host-spawn digests must cover exactly x86_64 and aarch64, got {sorted(digests)}")
    for arch, digest in digests.items():
        if not re.fullmatch(r"[0-9a-f]{64}", digest):
            raise SystemExit(f"otter-host-exec: malformed host-spawn digest for {arch}")
    installer = ROOT.parent / "images" / "scripts" / "install-host-spawn.sh"
    installer_digests = dict(re.findall(
        r'^\s*([a-z0-9_]+)\) sha256="([0-9a-f]{64})"',
        installer.read_text(encoding="utf-8"),
        re.M,
    ))
    if installer_digests != digests:
        raise SystemExit("host-spawn digests disagree between the image installer and otter-host-exec")


def check_host_exec_working_directory() -> None:
    """host-exec must hand host-spawn a host path, not the container cwd."""
    import ast

    source = (CONTAINER_ASSETS / "otter-host-exec").read_text(encoding="utf-8")
    tree = ast.parse(source)
    wanted = ("custom_home_host_path", "host_working_directory")
    funcs = [node for node in tree.body if isinstance(node, ast.FunctionDef) and node.name in wanted]
    if len(funcs) != len(wanted):
        raise SystemExit("otter-host-exec does not translate the container cwd for host-spawn")
    module = ast.Module(body=funcs, type_ignores=[])
    with tempfile.TemporaryDirectory(prefix="otter-host-exec-") as scratch:
        tmp = pathlib.Path(scratch)
        host_root = tmp / "run-host"
        container_home = tmp / "home" / "user"
        for path in (
            host_root / "var" / "home" / "user" / "proj",
            host_root / "srv" / "custom" / "work",
            host_root / "etc",
            container_home / "work",
            tmp / "container-only",
        ):
            path.mkdir(parents=True)
        namespace = {"os": os, "sys": sys, "HOST_ROOT": str(host_root)}
        exec(compile(module, "otter-host-exec", "exec"), namespace)
        marker = tmp / "container.custom-home"
        namespace["CUSTOM_HOME_MARKER"] = str(marker)
        saved_env = {key: os.environ.get(key) for key in ("HOME", "OTTER_HOST_HOME")}
        saved_cwd = os.getcwd()
        cases = [
            ("bridge path", host_root / "var" / "home" / "user" / "proj", "", "/var/home/user/proj"),
            ("custom home subdir", container_home / "work", "/srv/custom", "/srv/custom/work"),
            ("custom home root", container_home, "/srv/custom", "/srv/custom"),
            ("no host equivalent", tmp / "container-only", "/srv/custom", "/var/home/user"),
        ]
        try:
            os.environ["HOME"] = str(container_home)
            os.environ["OTTER_HOST_HOME"] = "/var/home/user"
            for label, cwd, custom_home, expected in cases:
                if custom_home:
                    marker.write_text(custom_home + "\n", encoding="utf-8")
                else:
                    marker.unlink(missing_ok=True)
                os.chdir(cwd)
                actual = namespace["host_working_directory"]()
                if actual != expected:
                    raise SystemExit(f"host-exec cwd for {label}: expected {expected}, got {actual}")
        finally:
            os.chdir(saved_cwd)
            for key, value in saved_env.items():
                if value is None:
                    os.environ.pop(key, None)
                else:
                    os.environ[key] = value
    if '"--cwd", host_cwd' not in source:
        raise SystemExit("otter-host-exec no longer passes --cwd to host-spawn")


def check_export_relative_path() -> None:
    """A relative --export-path is a usage error, not a traceback."""
    with tempfile.TemporaryDirectory(prefix="otter-export-") as scratch:
        env = {"PATH": os.environ.get("PATH", ""), "CONTAINER_ID": "probe", "HOME": scratch}
        result = subprocess.run(
            [sys.executable, "-I", str(CONTAINER_ASSETS / "otter-export"),
             "--bin", "/bin/sh", "--export-path", "relative/dir"],
            capture_output=True, text=True, env=env, cwd=scratch, check=False,
        )
    if result.returncode != 2 or "Traceback" in result.stderr or "must be absolute" not in result.stderr:
        raise SystemExit(f"otter-export relative --export-path: rc={result.returncode} stderr={result.stderr!r}")


def check_export_missing_owner() -> None:
    """A missing box name or engine marker is named, with no old-box advice."""
    for env_extra, want in (
        ({"CONTAINER_ID": "probe"}, "/usr/lib/otter/container.manager"),
        ({}, "otter enter"),
    ):
        with tempfile.TemporaryDirectory(prefix="otter-export-") as scratch:
            env = {"PATH": os.environ.get("PATH", ""), "container": "podman", "HOME": scratch, **env_extra}
            result = subprocess.run(
                [sys.executable, "-I", str(CONTAINER_ASSETS / "otter-export"), "--bin", "/bin/sh"],
                capture_output=True, text=True, env=env, cwd=scratch, check=False,
            )
        if result.returncode != 1 or want not in result.stderr or "otter upgrade" in result.stderr:
            raise SystemExit(f"otter-export missing owner ({env_extra}): rc={result.returncode} stderr={result.stderr!r}")


def check_redirect_install() -> None:
    """Redirect wrappers land atomically in a writable or a root-owned dir."""
    import ast

    source = (CONTAINER_ASSETS / "otter-redirect").read_text(encoding="utf-8")
    tree = ast.parse(source)
    funcs = [node for node in tree.body if isinstance(node, ast.FunctionDef) and node.name == "install_wrapper"]
    if not funcs:
        raise SystemExit("otter-redirect has no install_wrapper(): /usr/local/bin is root-owned")
    with tempfile.TemporaryDirectory(prefix="otter-redirect-") as scratch:
        bin_dir = pathlib.Path(scratch) / "bin"
        bin_dir.mkdir()
        escalations = []

        def fake_privileged(argv):
            # Stand in for sudo: lift the directory's write protection only for
            # the escalated command, the way root would bypass it.
            escalations.append(argv)
            bin_dir.chmod(0o755)
            try:
                return subprocess.run(argv, check=False).returncode == 0
            finally:
                bin_dir.chmod(0o555)

        namespace = {"os": os, "tempfile": tempfile, "REDIRECT_DIR": str(bin_dir), "run_privileged": fake_privileged}
        exec(compile(ast.Module(body=funcs, type_ignores=[]), "otter-redirect", "exec"), namespace)
        install = namespace["install_wrapper"]
        if not install(bin_dir / "direct", "#!/bin/sh\necho direct\n") or escalations:
            raise SystemExit("otter-redirect escalated or failed for a writable directory")
        bin_dir.chmod(0o555)
        try:
            if not install(bin_dir / "escalated", "#!/bin/sh\necho escalated\n") or len(escalations) != 1:
                raise SystemExit("otter-redirect did not escalate for a root-owned directory")
        finally:
            bin_dir.chmod(0o755)
        for name in ("direct", "escalated"):
            wrapper = bin_dir / name
            if not os.access(wrapper, os.X_OK) or subprocess.run(
                [str(wrapper)], capture_output=True, text=True, check=False
            ).stdout.strip() != name:
                raise SystemExit(f"otter-redirect {name} wrapper is not an executable copy")
        leftovers = sorted(p.name for p in bin_dir.iterdir() if p.name not in ("direct", "escalated"))
        if leftovers:
            raise SystemExit(f"otter-redirect left staging files: {leftovers}")


def doctor_with_marker(scratch: str, host_path: str, markers: dict | None = None) -> pathlib.Path:
    """A copy of otter-doctor whose container.custom-home marker holds host_path,
    and whose marker dir holds markers (name: content)."""
    source = (CONTAINER_ASSETS / "otter-doctor").read_text(encoding="utf-8")
    if "/usr/lib/otter/container.custom-home" not in source:
        raise SystemExit("otter-doctor does not read /usr/lib/otter/container.custom-home")
    if 'OTTER_DIR = "/usr/lib/otter"' not in source or 'MARKERS_DIR = f"{OTTER_DIR}/markers"' not in source:
        raise SystemExit("otter-doctor does not read its markers from /usr/lib/otter/markers")
    marker = pathlib.Path(scratch) / "container.custom-home"
    if host_path:
        marker.write_text(host_path + "\n", encoding="utf-8")
    (pathlib.Path(scratch) / "markers").mkdir()
    for name, content in (markers or {}).items():
        (pathlib.Path(scratch) / "markers" / name).write_text(content, encoding="utf-8")
    script = pathlib.Path(scratch) / "otter-doctor"
    source = source.replace("/usr/lib/otter/container.custom-home", str(marker))
    source = source.replace('OTTER_DIR = "/usr/lib/otter"', f"OTTER_DIR = {scratch!r}")
    script.write_text(source, encoding="utf-8")
    return script


def doctor_line(markers: dict, check: str) -> str:
    """Run otter-doctor over the given markers and return its line for check."""
    with tempfile.TemporaryDirectory(prefix="otter-doctor-hm-") as scratch:
        script = doctor_with_marker(scratch, "", markers)
        env = {
            "PATH": os.environ.get("PATH", ""), "NO_COLOR": "1", "USER": "probe", "HOME": scratch,
            "OTTER_HOST_UID": str(os.getuid()),
        }
        result = subprocess.run(
            [sys.executable, "-I", str(script)], capture_output=True, text=True, env=env, check=False,
        )
    return next((line for line in result.stdout.splitlines() if check in line), "")


def check_doctor_home_mapping() -> None:
    """doctor reports the home mapping in use, every fallback with its fix,
    and a stopped FUSE layer."""
    cases = [
        ({"home-mapping": "acl\n", "home-mapped": "acl\n"}, "[OK]", "acl"),
        ({"home-mapping": "acl\n", "home-mapped": "fuse\n",
          "home-fallback": "acl: the filesystem has no POSIX ACLs\n"},
         "[WARN]", "zfs set acltype=posixacl"),
        ({"home-mapping": "fuse\n", "home-mapped": "acl\n",
          "home-fallback": "fuse: no /dev/fuse\n"},
         "[WARN]", "modprobe fuse"),
        ({"home-mapping": "chown\n", "home-mapped": "chown\n"},
         "[OK]", "otter remove --rm-home can still delete it"),
        ({"home-mapping": "fuse\n", "home-mapped": "fuse\n",
          "home-layer": "/nonexistent/otter-home-layer\n"},
         "[FAIL]", "the home layer stopped; restart the container"),
        ({}, "[OK]", "the engine maps the container user to you"),
    ]
    for markers, status, text in cases:
        line = doctor_line(markers, "home-mapping:")
        if status not in line or text not in line:
            raise SystemExit(f"doctor home-mapping with {markers}: {line!r}, want {status} and {text!r}")


def check_doctor_lock() -> None:
    """doctor reads the lock from its marker: locked only when it says so."""
    for markers, status, text in [
        ({"lock": "locked\n"}, "[WARN]", "container is locked"),
        ({"lock": ""}, "[OK]", "container is not locked"),
        ({}, "[OK]", "container is not locked"),
    ]:
        line = doctor_line(markers, "lock:")
        if status not in line or text not in line:
            raise SystemExit(f"doctor lock with {markers}: {line!r}, want {status} and {text!r}")


def check_doctor_custom_home() -> None:
    """doctor checks the mounted custom home, not the host-side source path."""

    def custom_home_line(script: pathlib.Path, home: str) -> str:
        env = {
            "PATH": os.environ.get("PATH", ""), "NO_COLOR": "1", "USER": "probe", "HOME": home,
            "OTTER_HOST_UID": str(os.getuid()),
        }
        result = subprocess.run(
            [sys.executable, "-I", str(script)],
            capture_output=True, text=True, env=env, check=False,
        )
        return next((line for line in result.stdout.splitlines() if "custom-home:" in line), "")

    with tempfile.TemporaryDirectory(prefix="otter-doctor-") as scratch:
        script = doctor_with_marker(scratch, "/host/only/source")
        mounted = custom_home_line(script, scratch)
        if "[OK]" not in mounted:
            raise SystemExit(f"doctor custom-home with the home mounted: {mounted!r}")
        missing = custom_home_line(script, os.path.join(scratch, "missing"))
        if "[FAIL]" not in missing:
            raise SystemExit(f"doctor custom-home with the home missing: {missing!r}")


def check_doctor_json() -> None:
    """doctor --json emits one machine-readable report and keeps the exit code."""
    import json

    with tempfile.TemporaryDirectory(prefix="otter-doctor-json-") as scratch:
        env = {
            "PATH": os.environ.get("PATH", ""), "USER": "probe", "HOME": scratch,
            "OTTER_HOST_UID": str(os.getuid()),
        }
        result = subprocess.run(
            [sys.executable, "-I", str(doctor_with_marker(scratch, "/host/only/source")), "--json"],
            capture_output=True, text=True, env=env, check=False,
        )
    try:
        report = json.loads(result.stdout)
    except json.JSONDecodeError as exc:
        raise SystemExit(f"doctor --json: stdout is not JSON ({exc}): {result.stdout!r} {result.stderr!r}")
    if report.get("ok") is not (result.returncode == 0):
        raise SystemExit(f"doctor --json: ok={report.get('ok')!r} but exit {result.returncode}")
    checks = {check.get("id"): check for check in report.get("checks", [])}
    for check in checks.values():
        if set(check) != {"id", "status", "message", "informational"}:
            raise SystemExit(f"doctor --json: unexpected check keys: {check!r}")
    if checks.get("lock", {}).get("informational") is not True:
        raise SystemExit(f"doctor --json: lock must be informational: {checks.get('lock')!r}")
    if checks.get("custom-home", {}).get("informational") is not False:
        raise SystemExit(f"doctor --json: custom-home must not be informational: {checks.get('custom-home')!r}")
    if "[OK]" in result.stdout or "\x1b" in result.stdout:
        raise SystemExit("doctor --json: human-readable or colored output leaked into stdout")


def check_export_available() -> None:
    """export --available lists exportable container apps, never host ones."""
    import json

    def desktop(path: pathlib.Path, body: str) -> None:
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(body, encoding="utf-8")

    def run_export(script: pathlib.Path, home: pathlib.Path, data_dirs: str, *argv: str):
        env = {
            "PATH": os.environ.get("PATH", ""), "container": "podman", "CONTAINER_ID": "probe",
            "HOME": str(home), "XDG_DATA_DIRS": data_dirs, "NO_COLOR": "1",
        }
        return subprocess.run(
            [sys.executable, "-I", str(script), *argv],
            capture_output=True, text=True, env=env, cwd=str(home), check=False,
        )

    with tempfile.TemporaryDirectory(prefix="otter-export-available-") as scratch:
        tmp = pathlib.Path(scratch)
        home = tmp / "home"
        apps = tmp / "sys" / "applications"
        desktop(apps / "good.desktop", "[Desktop Entry]\nType=Application\nName=Good\nExec=good %U\nIcon=good\n")
        desktop(apps / "hidden.desktop", "[Desktop Entry]\nType=Application\nName=Hidden\nExec=h\nNoDisplay=true\n")
        desktop(apps / "gone.desktop", "[Desktop Entry]\nType=Application\nName=Gone\nExec=g\nHidden=true\n")
        desktop(apps / "link.desktop", "[Desktop Entry]\nType=Link\nName=Link\nURL=https://example.org\n")
        desktop(apps / "broken.desktop", "Name=Broken\n")
        desktop(apps / "ours.desktop", "[Desktop Entry]\nType=Application\nName=Ours\nExec=o\nX-Otter-Export=app\n")
        desktop(home / ".local/share/applications/homeapp.desktop",
                "[Desktop Entry]\nType=Application\nName=Home App\nExec=homeapp\n")
        flatpak_share = home / ".local/share/flatpak/exports/share"
        desktop(flatpak_share / "applications/flat.desktop",
                "[Desktop Entry]\nType=Application\nName=Flat\nExec=flat\n")
        data_dirs = f"{tmp / 'sys'}:{flatpak_share}"

        shared = run_export(CONTAINER_ASSETS / "otter-export", home, data_dirs, "--available", "--json")
        try:
            items = json.loads(shared.stdout)
        except json.JSONDecodeError as exc:
            raise SystemExit(f"export --available --json: not JSON ({exc}): {shared.stdout!r} {shared.stderr!r}")
        if [item.get("id") for item in items] != ["good.desktop"]:
            raise SystemExit(f"export --available in a shared-home container: {items!r}")
        expected_keys = {"id", "name", "exec", "icon", "path", "exported"}
        if set(items[0]) != expected_keys or items[0]["exported"] is not False:
            raise SystemExit(f"export --available item shape: {items[0]!r}")
        if items[0]["path"] != str(apps / "good.desktop") or items[0]["name"] != "Good":
            raise SystemExit(f"export --available item values: {items[0]!r}")

        marker = tmp / "container.custom-home"
        marker.touch()
        script = tmp / "otter-export"
        source = (CONTAINER_ASSETS / "otter-export").read_text(encoding="utf-8")
        if "/usr/lib/otter/container.custom-home" not in source:
            raise SystemExit("otter-export does not read /usr/lib/otter/container.custom-home")
        script.write_text(source.replace("/usr/lib/otter/container.custom-home", str(marker)), encoding="utf-8")
        custom = run_export(script, home, data_dirs, "--available", "--json")
        ids = sorted(item.get("id") for item in json.loads(custom.stdout))
        if ids != ["flat.desktop", "good.desktop", "homeapp.desktop"]:
            raise SystemExit(f"export --available in a custom-home container: {ids!r}")

        table = run_export(CONTAINER_ASSETS / "otter-export", home, data_dirs, "--available")
        if table.returncode != 0 or "Good" not in table.stdout or "good.desktop" not in table.stdout:
            raise SystemExit(f"export --available table: rc={table.returncode} {table.stdout!r} {table.stderr!r}")

        missing = run_export(CONTAINER_ASSETS / "otter-export", home, data_dirs, "--bin", "no-such-binary-xyz")
        if missing.returncode != 127 or "cannot find no-such-binary-xyz in PATH" not in missing.stderr:
            raise SystemExit(f"export --bin by name: rc={missing.returncode} stderr={missing.stderr!r}")


def check_init_custom_home_marker() -> None:
    """record_custom_home writes the custom home's host path from the anchor link."""
    helper = CONTAINER_ASSETS / "initialization-scripts" / "helpers" / "markers.sh"
    with tempfile.TemporaryDirectory(prefix="otter-init-marker-") as scratch:
        tmp = pathlib.Path(scratch)
        host = tmp / "run-host"
        anchors = tmp / "anchors"
        for path in (anchors, host / "srv" / "box-home", host / "home" / "u"):
            path.mkdir(parents=True, exist_ok=True)
        link = anchors / "podman-box"
        marker = tmp / "container.custom-home"

        def record(
            target: str | None, link_arg: str = str(link), host_root: str = str(host), upgrade: str = "0"
        ) -> str | None:
            link.unlink(missing_ok=True)
            if target is not None:
                link.symlink_to(target)
            subprocess.run(
                ["sh", "-c", f'. "{helper}"; record_custom_home "$@"', "sh",
                 link_arg, host_root, "/home/u", str(marker), upgrade],
                check=True,
            )
            return marker.read_text(encoding="utf-8") if marker.exists() else None

        for label, target, expected in (
            ("custom home", "/srv/box-home", "/srv/box-home\n"),
            ("shared home", "/home/u", None),
            ("re-pointed to custom", "/srv/box-home", "/srv/box-home\n"),
            ("missing anchor", None, None),
            ("relative link", "srv/box-home", None),
        ):
            if (actual := record(target)) != expected:
                raise SystemExit(f"record_custom_home, {label}: {actual!r}, want {expected!r}")
        if record("/srv/box-home", str(anchors / "podman-")) is not None:
            raise SystemExit("record_custom_home wrote a marker without an anchor")
        # --unshare-host-fs: no host bridge, the anchor mount alone decides.
        if (actual := record("/srv/box-home", host_root=str(tmp / "no-bridge"))) != "/srv/box-home\n":
            raise SystemExit(f"record_custom_home without the host bridge: {actual!r}")
        if (actual := record("/home/u", upgrade="1")) != "/srv/box-home\n":
            raise SystemExit(f"record_custom_home changed the live home during upgrade: {actual!r}")
        if (actual := record("/home/u")) is not None:
            raise SystemExit(f"record_custom_home kept the old home on the next boot: {actual!r}")
    source = (CONTAINER_ASSETS / "otter-init").read_text(encoding="utf-8")
    if ('record_custom_home "/usr/lib/otter/anchors/${hold_key}" /run/host' not in source
            or "OTTER_CUSTOM_HOME" in source or "OTTER_HOME_ANCHOR" in source):
        raise SystemExit("otter-init does not record the custom home from the mounted anchor")


def check_init_broken_exit_code() -> None:
    """otter-init exits 70 (otter's reserved "broken" code) when setup fails or the container is already broken."""
    source = (CONTAINER_ASSETS / "otter-init").read_text(encoding="utf-8")
    borked = re.search(r'^if \[ -f /usr/lib/otter/container\.borked \]; then\n.*?^fi$', source, re.MULTILINE | re.DOTALL)
    trap = re.search(r"^trap 'if \[ \"\$\?\" -ne 0 \]; then.*' EXIT$", source, re.MULTILINE)
    if not borked or not trap:
        raise SystemExit("otter-init has no borked check or EXIT trap")
    with tempfile.TemporaryDirectory(prefix="otter-init-broken-") as scratch:
        env = {"PATH": os.environ.get("PATH", "")}
        marker = pathlib.Path(scratch) / "container.borked"

        def run(script: str) -> int:
            return subprocess.run(["sh", "-c", script.replace("/usr/lib/otter", scratch)], env=env, check=False,
                                  stdout=subprocess.DEVNULL).returncode

        if (code := run(trap.group(0) + "\ntrue")) != 0 or marker.exists():
            raise SystemExit(f"successful setup: exit {code}, borked marker {marker.exists()}")
        if (code := run(trap.group(0) + "\nfalse")) != 70 or not marker.exists():
            raise SystemExit(f"failed setup: exit {code} (want 70), borked marker {marker.exists()}")
        if (code := run(borked.group(0))) != 70:
            raise SystemExit(f"start of an already broken container: exit {code} (want 70)")


def check_export_sudo_selection() -> None:
    """--sudo picks a tool that can elevate, without a hidden password prompt."""
    import ast

    source = (CONTAINER_ASSETS / "otter-export").read_text(encoding="utf-8")
    block = next(
        (node for node in ast.parse(source).body
         if isinstance(node, ast.If) and isinstance(node.test, ast.Name) and node.test.id == "is_sudo"),
        None,
    )
    if block is None:
        raise SystemExit("otter-export has no top-level `if is_sudo:` block")
    code = compile(ast.Module(body=[block], type_ignores=[]), "otter-export", "exec")

    def select(tools: dict[str, str]) -> tuple[str, int]:
        with tempfile.TemporaryDirectory(prefix="otter-export-sudo-") as scratch:
            bin_dir = pathlib.Path(scratch)
            for name, body in tools.items():
                tool = bin_dir / name
                tool.write_text(f"#!/bin/sh\n{body}\n", encoding="utf-8")
                tool.chmod(0o755)
            saved_path = os.environ.get("PATH", "")
            os.environ["PATH"] = f"{bin_dir}:/usr/bin:/bin"
            namespace = {"is_sudo": True, "sudo_prefix": "", "shutil": shutil, "subprocess": subprocess, "sys": sys}
            try:
                exec(code, namespace)
                if (bin_dir / "sudo.asked").exists():
                    return "sudo asked", 0
                return namespace["sudo_prefix"], 0
            except SystemExit as exc:
                return namespace["sudo_prefix"], int(exc.code or 0)
            finally:
                os.environ["PATH"] = saved_path

    # A sudo that only answers -n without prompting; anything else "prompts" (hangs).
    # Beside doas, sudo is never asked: one that is leaves sudo.asked behind.
    passwordless = 'case " $* " in *" -n "*) exit 0 ;; esac; sleep 30'
    needs_password = 'case " $* " in *" -n "*) exit 1 ;; esac; sleep 30'
    cases = [
        ("passwordless sudo", {"sudo": passwordless}, ("sudo -S", 0)),
        ("sudo needing a password", {"sudo": needs_password}, ("sudo", 0)),
        ("doas", {"sudo": 'touch "$0.asked"', "doas": "exit 0"}, ("doas", 0)),
        ("su-exec cannot elevate", {"sudo": passwordless, "su-exec": "exit 0"}, ("sudo -S", 0)),
    ]
    if not shutil.which("sudo", path="/usr/bin:/bin") and not shutil.which("doas", path="/usr/bin:/bin"):
        cases.append(("no sudo or doas", {"su-exec": "exit 0"}, ("", 1)))
    for label, tools, expected in cases:
        actual = select(tools)
        if actual != expected:
            raise SystemExit(f"otter-export --sudo with {label}: expected {expected}, got {actual}")


def check_service_lsb_enable() -> None:
    """Enabling a never-enabled sysvinit-lsb service installs its links first.

    update-rc.d enable/disable only flip existing links and fail on a service
    that has none, which is every service a user just installed. Links are
    installed only then: insserv warns about every disabled service it sees.
    """
    source = (CONTAINER_ASSETS / "otter-service").read_text(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="otter-service-") as scratch:
        tmp = pathlib.Path(scratch)
        markers = tmp / "markers"
        markers.mkdir()
        (markers / "container.initsystem").write_text("sysvinit-lsb\n", encoding="utf-8")
        script = tmp / "otter-service"
        script.write_text(source.replace('MARKERS_DIR = "/usr/lib/otter"', f'MARKERS_DIR = "{markers}"')
                          .replace('"/etc/rc[0-6S].d/', f'"{tmp}/rc[0-6S].d/'), encoding="utf-8")
        (tmp / "rc2.d").mkdir()
        bin_dir = tmp / "bin"
        bin_dir.mkdir()
        calls = tmp / "calls"
        # Like update-rc.d: enable/disable flip links, defaults* add them once.
        (bin_dir / "update-rc.d").write_text(
            "#!/bin/sh\n"
            f'echo "$*" >> "{calls}"\n'
            f'cd "{tmp}/rc2.d" || exit 1\n'
            'link="$(ls | grep -x "[SK]01$1")"\n'
            'case "$2" in\n'
            '\tdefaults) [ -n "$link" ] || : > "S01$1" ;;\n'
            '\tdefaults-disabled) [ -n "$link" ] || : > "K01$1" ;;\n'
            '\tenable|disable)\n'
            '\t\t[ -n "$link" ] || { echo "no runlevel symlinks to modify" >&2; exit 1; }\n'
            '\t\tstate=S; [ "$2" = enable ] || state=K\n'
            '\t\t[ "$link" = "${state}01$1" ] || mv "$link" "${state}01$1" ;;\n'
            "esac\n",
            encoding="utf-8",
        )
        (bin_dir / "update-rc.d").chmod(0o755)
        env = {"PATH": f"{bin_dir}:{os.environ.get('PATH', '')}", "NO_COLOR": "1"}

        def service(*args: str) -> subprocess.CompletedProcess:
            return subprocess.run([sys.executable, "-I", str(script), *args],
                                  capture_output=True, text=True, env=env, check=False)

        def links() -> str:
            return " ".join(sorted(entry.name for entry in (tmp / "rc2.d").iterdir()))

        for action, name, state in (("enable", "probe", "S01probe"), ("disable", "probe", "K01probe"),
                                    ("enable", "probe", "S01probe"), ("disable", "fresh", "K01fresh S01probe")):
            result = service(action, name)
            if result.returncode != 0 or links() != state:
                raise SystemExit(f"otter service {action} {name} on sysvinit-lsb: rc={result.returncode} "
                                 f"links={links()!r} stderr={result.stderr.strip()!r}")
        expected = ["probe defaults", "probe enable", "probe disable", "probe enable",
                    "fresh defaults-disabled", "fresh disable"]
        if calls.read_text(encoding="utf-8").splitlines() != expected:
            raise SystemExit(f"otter service update-rc.d calls: {calls.read_text(encoding='utf-8').splitlines()}")

def check_service_slackware_enable_boots() -> None:
    """A Slackware service otter enables starts at boot and stops at shutdown.

    rc.M starts only the services it names, then rc.local; a local service
    is hooked into rc.local and rc.local_shutdown, once.
    """
    source = (CONTAINER_ASSETS / "otter-service").read_text(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="otter-service-") as scratch:
        tmp = pathlib.Path(scratch)
        markers = tmp / "markers"
        markers.mkdir()
        (markers / "container.initsystem").write_text("sysvinit-bsd\n", encoding="utf-8")
        rc_d = tmp / "rc.d"
        rc_d.mkdir()
        script = tmp / "otter-service"
        script.write_text(source.replace('MARKERS_DIR = "/usr/lib/otter"', f'MARKERS_DIR = "{markers}"')
                          .replace('"/etc/rc.d/', f'"{rc_d}/'), encoding="utf-8")
        (rc_d / "rc.M").write_text(f"if [ -x {rc_d}/rc.sshd ]; then\n  {rc_d}/rc.sshd start\nfi\n", encoding="utf-8")
        (rc_d / "rc.local").write_text("#!/bin/sh\n# local services", encoding="utf-8")
        for name in ("sshd", "probe", "probe-two"):
            (rc_d / f"rc.{name}").write_text("#!/bin/sh\n", encoding="utf-8")
            (rc_d / f"rc.{name}").chmod(0o644)

        def service(action: str, name: str) -> None:
            result = subprocess.run([sys.executable, "-I", str(script), action, name], capture_output=True,
                                    text=True, env={"PATH": os.environ.get("PATH", ""), "NO_COLOR": "1"},
                                    check=False)
            if result.returncode != 0:
                raise SystemExit(f"otter service {action} {name} on sysvinit-bsd: rc={result.returncode} "
                                 f"stderr={result.stderr.strip()!r}")

        for action, name in (("enable", "probe-two"), ("enable", "probe"), ("enable", "probe"),
                             ("enable", "sshd"), ("disable", "probe")):
            service(action, name)
        local = (rc_d / "rc.local").read_text(encoding="utf-8")
        shutdown_path = rc_d / "rc.local_shutdown"
        shutdown = shutdown_path.read_text(encoding="utf-8") if shutdown_path.exists() else ""
        for name in ("probe", "probe-two"):
            for text, command in ((local, "start"), (shutdown, "stop")):
                line = f"[ -x {rc_d}/rc.{name} ] && {rc_d}/rc.{name} {command}"
                if text.splitlines().count(line) != 1:
                    raise SystemExit(f"Slackware hook for {name} {command}: {text!r}")
        if "rc.sshd" in local or "rc.sshd" in shutdown:
            raise SystemExit(f"Slackware hook added for a service rc.M starts: {local!r} {shutdown!r}")
        if not local.startswith("#!/bin/sh\n# local services\n") or not shutdown.startswith("#!/bin/sh\n"):
            raise SystemExit(f"Slackware hooks broke rc.local or rc.local_shutdown: {local!r} {shutdown!r}")
        if not os.access(rc_d / "rc.local_shutdown", os.X_OK):
            raise SystemExit("rc.local_shutdown is not executable, so rc.6 would skip it")
        modes = {name: (rc_d / f"rc.{name}").stat().st_mode & 0o777 for name in ("sshd", "probe", "probe-two")}
        if modes != {"sshd": 0o755, "probe": 0o644, "probe-two": 0o755}:
            raise SystemExit(f"Slackware enable/disable modes: {modes}")
        # The hooks themselves run only what is enabled.
        boot = subprocess.run(["sh", "-c", local.replace("#!/bin/sh", "") + "\n:"], capture_output=True,
                              text=True, check=False)
        if boot.returncode != 0:
            raise SystemExit(f"rc.local with otter's hooks fails: {boot.stderr!r}")

def check_service_runit_waits_for_runsv() -> None:
    """A runit service is under runsv before otter service acts on it.

    runsvdir picks up a new /var/service link only on its next scan, every
    five seconds: sv run before then fails, and runsv later starts the
    service on its own, undoing a stop.
    """
    source = (CONTAINER_ASSETS / "otter-service").read_text(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="otter-service-") as scratch:
        tmp = pathlib.Path(scratch)
        markers = tmp / "markers"
        markers.mkdir()
        (markers / "container.initsystem").write_text("runit\n", encoding="utf-8")
        sv_dir, service_dir = tmp / "sv", tmp / "service"
        (sv_dir / "probe").mkdir(parents=True)
        service_dir.mkdir()
        script = tmp / "otter-service"
        script.write_text(source.replace('MARKERS_DIR = "/usr/lib/otter"', f'MARKERS_DIR = "{markers}"')
                          .replace('"/etc/sv/', f'"{sv_dir}/').replace('"/var/service/', f'"{service_dir}/'),
                          encoding="utf-8")
        bin_dir = tmp / "bin"
        bin_dir.mkdir()
        calls = tmp / "calls"
        # Like sv: fails while no runsv has created the service's supervise/ok.
        (bin_dir / "sv").write_text(
            "#!/bin/sh\n"
            '[ -p "$2/supervise/ok" ] || { echo "warning: $2: unable to open supervise/ok" >&2; exit 1; }\n'
            f'echo "$1" >> "{calls}"\n',
            encoding="utf-8",
        )
        (bin_dir / "sv").chmod(0o755)
        env = {"PATH": f"{bin_dir}:{os.environ.get('PATH', '')}", "NO_COLOR": "1"}
        readers = []

        def runsvdir() -> None:
            # Picks the link up a second after it appears, then reads the FIFO.
            while not (service_dir / "probe").is_symlink():
                time.sleep(0.02)
            time.sleep(1.0)
            ok = sv_dir / "probe" / "supervise" / "ok"
            ok.parent.mkdir()
            os.mkfifo(ok)
            readers.append(os.open(ok, os.O_RDONLY | os.O_NONBLOCK))

        scanner = threading.Thread(target=runsvdir, daemon=True)
        scanner.start()
        try:
            for action in ("enable", "start", "stop"):
                result = subprocess.run([sys.executable, "-I", str(script), action, "probe"],
                                        capture_output=True, text=True, env=env, check=False)
                if result.returncode != 0:
                    raise SystemExit(f"otter service {action} on runit before runsvdir's scan: "
                                     f"rc={result.returncode} stderr={result.stderr.strip()!r}")
            if calls.read_text(encoding="utf-8").split() != ["start", "stop"]:
                raise SystemExit(f"otter service sv calls: {calls.read_text(encoding='utf-8').split()}")
        finally:
            scanner.join(timeout=5)
            for reader in readers:
                os.close(reader)


def check_subreaper() -> None:
    """otter-subreaper ends the session with its command, not its leftovers.

    A process the session leaves running is the reaper's to reap: the session
    returns at once, the reaper holds the leftover, and goes once it exits.
    The command starts with default signal handling (Python ignores SIGPIPE
    and SIGXFSZ), gets the session's signals, and its exit status is the
    session's.
    """
    helper = CONTAINER_ASSETS / "otter-subreaper"

    def session(*command: str, timeout: float = 10) -> subprocess.CompletedProcess:
        return subprocess.run(["python3", "-I", str(helper), *command], capture_output=True, text=True,
                              timeout=timeout, check=False)

    def parent_of(pid: str) -> str:
        return pathlib.Path(f"/proc/{pid}/stat").read_text().rsplit(")", 1)[1].split()[1]

    with tempfile.TemporaryDirectory(prefix="otter-subreaper-") as scratch:
        leftover = pathlib.Path(scratch) / "leftover"
        started = time.monotonic()
        result = session("sh", "-c", f"setsid sh -c 'echo $$ > {leftover}; sleep 3' >/dev/null 2>&1 &")
        if result.returncode != 0 or time.monotonic() - started > 2:
            raise SystemExit(f"otter-subreaper: a leftover process held the session: {result}")
        deadline = time.monotonic() + 2
        while not leftover.exists() or not leftover.read_text().strip():
            if time.monotonic() > deadline:
                raise SystemExit("otter-subreaper: the leftover process never started")
            time.sleep(0.05)
        pid = leftover.read_text().strip()
        reaper = parent_of(pid)
        if "otter-subreaper" not in pathlib.Path(f"/proc/{reaper}/cmdline").read_text():
            raise SystemExit(f"otter-subreaper: the leftover's parent is not the reaper: {reaper}")
        deadline = time.monotonic() + 6
        while pathlib.Path(f"/proc/{reaper}").exists():
            if time.monotonic() > deadline:
                raise SystemExit("otter-subreaper: the reaper outlived the session's leftovers")
            time.sleep(0.1)

    result = session("sh", "-c", "yes | head -1; grep SigIgn /proc/self/status")
    ignored = int(result.stdout.split("SigIgn:")[1].split()[0], 16)
    for sig in (signal.SIGPIPE, signal.SIGXFSZ):
        if ignored & (1 << (sig - 1)):
            raise SystemExit(f"otter-subreaper: the command starts with {sig.name} ignored")
    if "Broken pipe" in result.stderr:
        raise SystemExit(f"otter-subreaper: a pipeline in the session broke: {result.stderr.strip()}")

    for command, want in ((["sh", "-c", "exit 7"], 7), (["sh", "-c", "kill -TERM $$"], 143),
                          (["/nonexistent/otter-command"], 127)):
        got = session(*command).returncode
        if got != want:
            raise SystemExit(f"otter-subreaper: {command} exited {got}, want {want}")

    proc = subprocess.Popen(["python3", "-I", str(helper), "sh", "-c",
                             'trap "echo got-term; exit 3" TERM; echo ready; while :; do sleep 0.1; done'],
                            stdout=subprocess.PIPE, text=True)
    try:
        if proc.stdout is None or proc.stdout.readline().strip() != "ready":
            raise SystemExit("otter-subreaper: the forwarding check's command never started")
        proc.send_signal(signal.SIGTERM)
        out, _ = proc.communicate(timeout=5)
    finally:
        proc.kill()
    if proc.returncode != 3 or "got-term" not in out:
        raise SystemExit(f"otter-subreaper: SIGTERM was not forwarded (exit {proc.returncode}, {out!r})")


def main() -> int:
    help_files = sorted(HELP_DIR.glob("*.help"))
    if len(help_files) != EXPECTED_HELP_FILES:
        return fail(f"expected {EXPECTED_HELP_FILES} help files in {HELP_DIR}, found {len(help_files)}")
    golden = [(help_file, command_args(help_file)) for help_file in help_files]
    golden.append((BUILTIN_HELP_FILE, ["help", "help"]))
    check_help_boxes([help_file for help_file, _ in golden])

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
        for help_file, args in golden:
            expected = COLOR_TOKEN.sub("", help_file.read_text(encoding="utf-8"))
            argv = [str(otter), *args]
            if help_file != BUILTIN_HELP_FILE:
                argv.append("--help")
            result = subprocess.run(
                argv,
                cwd=ROOT,
                env=env,
                capture_output=True,
                text=True,
                check=False,
            )
            actual = result.stdout
            label = "otter " + " ".join(args).strip()
            if result.returncode != 0:
                failures.append(f"{help_file.name}: exit {result.returncode}: {result.stderr.strip()}")
            elif result.stderr:
                failures.append(f"{help_file.name}: unexpected stderr: {result.stderr.strip()}")
            elif actual != expected:
                failures.append(f"{help_file.name}: {first_difference(expected, actual)}")
            else:
                print(f"ok   {label or 'otter'}" + ("" if help_file == BUILTIN_HELP_FILE else " --help"))

        if failures:
            for failure in failures:
                print(f"FAIL {failure}", file=sys.stderr)
            return 1

    print(f"ok   golden help rendering: {len(help_files)} files + built-in help, NO_COLOR=1")
    print("ok   help box structure")
    check_holt_settings_migration()
    print("ok   Holt settings public CLI migration")
    check_hidden_flags()
    print("ok   hidden flag boundaries")
    check_reciprocal_links()
    print("ok   backup/restore reciprocal links")
    check_host_spawn_pins()
    print("ok   host-spawn version and digest pins agree")
    check_host_exec_working_directory()
    print("ok   host-exec maps the container cwd to a host directory")
    check_export_relative_path()
    check_export_missing_owner()
    print("ok   otter-export rejects a relative --export-path cleanly")
    check_export_available()
    print("ok   otter-export --available lists only container apps")
    check_init_custom_home_marker()
    check_init_broken_exit_code()
    print("ok   otter-init exits 70 when setup fails or the container is broken")
    print("ok   otter-init records container.custom-home from the home anchor")
    check_redirect_install()
    print("ok   otter-redirect installs wrappers into root-owned directories")
    check_doctor_custom_home()
    check_doctor_home_mapping()
    check_doctor_lock()
    print("ok   otter-doctor checks the mounted custom home")
    check_doctor_json()
    print("ok   otter-doctor --json emits one JSON report")
    check_export_sudo_selection()
    print("ok   otter-export --sudo picks an elevating tool without prompting")
    check_service_lsb_enable()
    print("ok   otter service enables a never-enabled sysvinit-lsb service")
    check_service_slackware_enable_boots()
    print("ok   otter service makes an enabled Slackware service start at boot")
    check_service_runit_waits_for_runsv()
    print("ok   otter service waits for runsv before acting on a new runit service")
    check_subreaper()
    print("ok   otter-subreaper ends the session with its command and reaps what it leaves")
    check_container_help_plain()
    check_container_python_syntax()
    print(f"ok   in-container Python parses as Python {MIN_CONTAINER_PYTHON[0]}.{MIN_CONTAINER_PYTHON[1]}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
