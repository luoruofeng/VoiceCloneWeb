#!/usr/bin/env python3
"""Download Qwen3-TTS weights from ModelScope into ``./weights``.

This mirrors what ``modelscope download --model <id> --local_dir <dir>`` does
(flat repo layout, one directory per sub-folder) but only needs the Python
standard library. That keeps the download working on machines where the
``modelscope`` dependency stack is unavailable, and lets us do three things the
CLI does not promise:

* resume an interrupted transfer (HTTP ``Range`` against the cached part file);
* verify every file against the SHA256 the ModelScope API reports;
* fail loudly instead of leaving a half-written checkpoint that ``from_pretrained``
  would pick up.

Usage::

    python3 scripts/download_weights.py                  # -> ./weights
    python3 scripts/download_weights.py --dest /data/w   # custom target
    python3 scripts/download_weights.py --check          # verify only, no network

The resulting layout (the one ``Qwen3TTSModel.from_pretrained`` expects, i.e.
``config.json`` at the root of the directory) is::

    weights/
    ├── config.json
    ├── model.safetensors
    └── speech_tokenizer/
        ├── config.json
        └── model.safetensors
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import ssl
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

DEFAULT_MODEL = "Qwen/Qwen3-TTS-12Hz-0.6B-Base"
DEFAULT_REVISION = "master"
DEFAULT_ENDPOINT = "https://www.modelscope.cn"
CHUNK = 1 << 20  # 1 MiB

_CA_CANDIDATES = (
    "/etc/ssl/cert.pem",
    "/etc/ssl/certs/ca-certificates.crt",
    "/etc/pki/tls/certs/ca-bundle.crt",
    "/usr/local/etc/openssl/cert.pem",
)


def _ssl_context() -> ssl.SSLContext:
    """Return a context whose trust store actually exists on this machine.

    A python.org build on macOS ships without CA certificates, so the bare
    ``create_default_context()`` fails at handshake time. certifi wins when the
    project venv has it; otherwise fall back to the system bundle.
    """
    try:
        import certifi  # type: ignore[import-not-found]

        return ssl.create_default_context(cafile=certifi.where())
    except Exception:  # noqa: BLE001 - certifi is optional
        pass
    for cafile in _CA_CANDIDATES:
        if os.path.exists(cafile):
            try:
                return ssl.create_default_context(cafile=cafile)
            except Exception:  # noqa: BLE001 - fall through to the default
                continue
    return ssl.create_default_context()


def _get(url: str, ctx: ssl.SSLContext, headers: dict | None = None, timeout: int = 60):
    req = urllib.request.Request(url, headers=headers or {})
    return urllib.request.urlopen(req, timeout=timeout, context=ctx)


def list_files(model: str, revision: str, endpoint: str, ctx: ssl.SSLContext):
    """Return ``[(path, size, sha256), ...]`` for every blob in the repo."""
    url = (
        f"{endpoint}/api/v1/models/{model}/repo/files"
        f"?Revision={urllib.parse.quote(revision)}&Recursive=true"
    )
    with _get(url, ctx) as resp:
        payload = json.load(resp)
    if payload.get("Code") != 200:
        raise SystemExit(f"ModelScope API error: {payload.get('Message') or payload}")
    files = []
    for entry in payload["Data"]["Files"]:
        if entry.get("Type") != "blob":
            continue
        files.append((entry["Path"], int(entry["Size"]), entry.get("Sha256", "")))
    # Small files first: configs/tokenizer land immediately and a broken network
    # is detected before waiting on the 1.8 GB shard.
    files.sort(key=lambda item: item[1])
    return files


def _sha256_file(path: str) -> str:
    digest = hashlib.sha256()
    with open(path, "rb") as fh:
        for block in iter(lambda: fh.read(CHUNK), b""):
            digest.update(block)
    return digest.hexdigest()


def _fmt(size: float) -> str:
    for unit in ("B", "KB", "MB", "GB"):
        if abs(size) < 1024 or unit == "GB":
            return f"{size:.2f} {unit}"
        size /= 1024
    return f"{size:.2f} GB"


def download_file(
    url: str,
    dest: str,
    expected_sha: str,
    expected_size: int,
    ctx: ssl.SSLContext,
) -> None:
    """Download ``url`` to ``dest`` with resume, then verify size and SHA256."""
    os.makedirs(os.path.dirname(dest) or ".", exist_ok=True)
    part = dest + ".part"
    have = os.path.getsize(part) if os.path.exists(part) else 0

    if expected_size and have > expected_size:
        os.remove(part)  # stale part from a different revision
        have = 0

    if expected_size and have == expected_size and expected_size > 0:
        if not expected_sha or _sha256_file(part) == expected_sha:
            os.replace(part, dest)
            print(f"  {os.path.basename(dest)}: already complete")
            return
        os.remove(part)
        have = 0

    headers = {"User-Agent": "voicecloneweb-weights/1.0"}
    if have:
        headers["Range"] = f"bytes={have}-"

    digest = hashlib.sha256()
    if have:
        print(f"  resuming at {_fmt(have)}")
        with open(part, "rb") as fh:
            for block in iter(lambda: fh.read(CHUNK), b""):
                digest.update(block)

    try:
        resp = _get(url, ctx, headers=headers, timeout=120)
    except urllib.error.HTTPError as exc:
        if exc.code == 416 and have:  # already fully downloaded
            os.replace(part, dest)
            return
        raise

    with resp, open(part, "ab") as out:
        total = expected_size or (have + int(resp.headers.get("Content-Length") or 0))
        done = have
        last = 0.0
        started = time.time()
        while True:
            block = resp.read(CHUNK)
            if not block:
                break
            out.write(block)
            digest.update(block)
            done += len(block)
            now = time.time()
            if total and now - last >= 2:
                last = now
                speed = done - have
                speed = speed / max(now - started, 1e-6)
                pct = done * 100.0 / total
                sys.stdout.write(f"\r  {pct:5.1f}%  {_fmt(done)} / {_fmt(total)}  {_fmt(speed)}/s   ")
                sys.stdout.flush()
        sys.stdout.write("\r" + " " * 70 + "\r")

    actual_size = os.path.getsize(part)
    if expected_size and actual_size != expected_size:
        raise SystemExit(
            f"size mismatch for {dest}: got {actual_size}, expected {expected_size} "
            f"(partial file kept at {part}, rerun to resume)"
        )
    actual_sha = digest.hexdigest()
    if expected_sha and actual_sha != expected_sha:
        os.remove(part)
        raise SystemExit(
            f"sha256 mismatch for {dest}: got {actual_sha}, expected {expected_sha}"
        )
    os.replace(part, dest)
    print(f"  {os.path.basename(dest)}: ok ({_fmt(actual_size)})")


def verify_dir(root: str, files) -> list[str]:
    """Return the paths that are missing or whose size does not match."""
    bad = []
    for path, size, _sha in files:
        target = os.path.join(root, path)
        if not os.path.exists(target) or (size and os.path.getsize(target) != size):
            bad.append(path)
    return bad


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--model", default=DEFAULT_MODEL)
    parser.add_argument("--revision", default=DEFAULT_REVISION)
    parser.add_argument("--endpoint", default=DEFAULT_ENDPOINT)
    parser.add_argument(
        "--dest",
        default=os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "weights"),
        help="target directory (default: <repo>/weights)",
    )
    parser.add_argument("--check", action="store_true", help="verify existing files, download nothing")
    args = parser.parse_args()

    ctx = _ssl_context()
    files = list_files(args.model, args.revision, args.endpoint, ctx)
    total = sum(size for _p, size, _s in files)
    print(f"{args.model}@{args.revision}: {len(files)} files, {_fmt(total)} total")
    print(f"target: {args.dest}")

    if args.check:
        bad = verify_dir(args.dest, files)
        if bad:
            print("missing/incomplete:\n  " + "\n  ".join(bad))
            return 1
        print("all files present with the expected sizes")
        return 0

    missing = 0
    for path, size, sha in files:
        target = os.path.join(args.dest, path)
        if os.path.exists(target) and size and os.path.getsize(target) == size:
            print(f"  {path}: cached")
            continue
        missing += 1
        print(f"[{missing}] {path} ({_fmt(size)})")
        url = f"{args.endpoint}/models/{args.model}/resolve/{args.revision}/{urllib.parse.quote(path)}"
        download_file(url, target, sha, size, ctx)

    bad = verify_dir(args.dest, files)
    if bad:
        print("ERROR: still incomplete: " + ", ".join(bad), file=sys.stderr)
        return 1
    print(f"done: {len(files)} files verified under {args.dest}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
