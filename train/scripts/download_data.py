#!/usr/bin/env python3
"""Download the training datasets and TinyASR training kit."""

from __future__ import annotations

import argparse
import shutil
import subprocess
from pathlib import Path

from huggingface_hub import snapshot_download

ROOT = Path(__file__).resolve().parents[1]
DATA_DIR = ROOT / "data"
RAW_DIR = DATA_DIR / "raw"
ICEFALL_DIR = DATA_DIR / "icefall"

PODLODKA_REVISION = "4a9161485a70ea849ccaa54a72faa9bfc0a60627"
CS_FLEURS_REVISION = "0cdbf166c5517ae4b6eb1c54248522eedec53017"
TINYASR_REVISION = "7a22af6ecb5b28aab96afb92be6b528b079a4d7d"
ICEFALL_REVISION = "bd32d395254517c309a018aab07fcef529167980"
ICEFALL_URL = "https://github.com/k2-fsa/icefall.git"

CS_FLEURS_PATTERNS = [
    "xtts/train/metadata.jsonl",
    "xtts/train/audio/cs_rus_eng_n1_resample/*",
    "read/test/metadata.jsonl",
    "read/test/audio/rus/*",
]

TINYASR_PATTERNS = [
    "train/**",
    "checkpoints/float32/en-ru-uk/**",
    "checkpoints/manifest.json",
]


def download_dataset(
    repo_id: str,
    revision: str,
    target: Path,
    allow_patterns: list[str],
) -> None:
    print(f"Downloading {repo_id}@{revision} -> {target}", flush=True)
    snapshot_download(
        repo_id=repo_id,
        repo_type="dataset",
        revision=revision,
        local_dir=target,
        allow_patterns=allow_patterns,
        max_workers=8,
    )


def patch_tinyasr() -> None:
    """Fix missing `import os` in the pinned training kit's Zipformer trainer."""
    path = DATA_DIR / "tinyasr/train/zipformer_v9a/train.py"
    text = path.read_text(encoding="utf-8")
    if "\nimport os\n" in text:
        return
    old = "import argparse\nimport sys\n"
    if old not in text:
        raise RuntimeError(f"Unexpected import block in {path}")
    path.write_text(
        text.replace(old, "import argparse\nimport os\nimport sys\n", 1),
        encoding="utf-8",
    )
    print(f"Patched missing import os in {path}", flush=True)

    checkpoint_path = DATA_DIR / "tinyasr/train/checkpoint.py"
    checkpoint_text = checkpoint_path.read_text(encoding="utf-8")
    old_load = "torch.load(path, map_location='cpu', weights_only=True)"
    if old_load in checkpoint_text:
        checkpoint_path.write_text(
            checkpoint_text.replace(
                old_load, "torch.load(path, map_location='cpu', weights_only=False)", 1
            ),
            encoding="utf-8",
        )
        print(f"Patched checkpoint loading in {checkpoint_path}", flush=True)

    export_path = DATA_DIR / "tinyasr/train/support/export_tzf.py"
    export_text = export_path.read_text(encoding="utf-8")
    if "\nimport os\n" not in export_text:
        old_imports = "import struct\nimport sys\n"
        if old_imports not in export_text:
            raise RuntimeError(f"Unexpected import block in {export_path}")
        export_path.write_text(
            export_text.replace(
                old_imports, "import os\nimport struct\nimport sys\n", 1
            ),
            encoding="utf-8",
        )
        print(f"Patched missing import os in {export_path}", flush=True)


def download_icefall() -> None:
    head = subprocess.run(
        ["git", "-C", str(ICEFALL_DIR), "rev-parse", "HEAD"],
        capture_output=True,
        text=True,
        check=False,
    )
    if head.returncode == 0 and head.stdout.strip() == ICEFALL_REVISION:
        print(f"Using existing icefall@{ICEFALL_REVISION} -> {ICEFALL_DIR}", flush=True)
        return

    print(f"Cloning icefall@{ICEFALL_REVISION} -> {ICEFALL_DIR}", flush=True)
    if ICEFALL_DIR.exists():
        shutil.rmtree(ICEFALL_DIR)
    ICEFALL_DIR.mkdir(parents=True)
    subprocess.run(["git", "-C", str(ICEFALL_DIR), "init", "-q"], check=True)
    subprocess.run(
        ["git", "-C", str(ICEFALL_DIR), "remote", "add", "origin", ICEFALL_URL],
        check=True,
    )
    subprocess.run(
        [
            "git",
            "-C",
            str(ICEFALL_DIR),
            "fetch",
            "--depth",
            "1",
            "origin",
            ICEFALL_REVISION,
        ],
        check=True,
    )
    subprocess.run(
        ["git", "-C", str(ICEFALL_DIR), "checkout", "--detach", "-q", "FETCH_HEAD"],
        check=True,
    )


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--datasets-only",
        action="store_true",
        help="skip the TinyASR training kit and float32 checkpoint",
    )
    parser.add_argument(
        "--tinyasr-only",
        action="store_true",
        help="download only the TinyASR training kit, icefall, and float32 checkpoint",
    )
    args = parser.parse_args()

    if args.datasets_only and args.tinyasr_only:
        parser.error("--datasets-only and --tinyasr-only are mutually exclusive")

    if not args.tinyasr_only:
        download_dataset(
            "bond005/podlodka_speech",
            PODLODKA_REVISION,
            RAW_DIR / "podlodka_speech",
            ["data/*.parquet"],
        )
        download_dataset(
            "byan/cs-fleurs",
            CS_FLEURS_REVISION,
            RAW_DIR / "cs-fleurs",
            CS_FLEURS_PATTERNS,
        )

    if not args.datasets_only:
        print(
            f"Downloading TelegramMessenger/TinyASR@{TINYASR_REVISION} "
            f"-> {DATA_DIR / 'tinyasr'}",
            flush=True,
        )
        snapshot_download(
            repo_id="TelegramMessenger/TinyASR",
            repo_type="model",
            revision=TINYASR_REVISION,
            local_dir=DATA_DIR / "tinyasr",
            allow_patterns=TINYASR_PATTERNS,
            max_workers=8,
        )
        patch_tinyasr()
        download_icefall()

    print("Downloads complete.", flush=True)


if __name__ == "__main__":
    main()
