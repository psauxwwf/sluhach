#!/usr/bin/env python3
"""Download the training datasets and TinyASR training kit."""

from __future__ import annotations

import argparse
from pathlib import Path

from huggingface_hub import snapshot_download

ROOT = Path(__file__).resolve().parents[1]
DATA_DIR = ROOT / "data"
RAW_DIR = DATA_DIR / "raw"

PODLODKA_REVISION = "4a9161485a70ea849ccaa54a72faa9bfc0a60627"
CS_FLEURS_REVISION = "0cdbf166c5517ae4b6eb1c54248522eedec53017"
TINYASR_REVISION = "7a22af6ecb5b28aab96afb92be6b528b079a4d7d"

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
        help="download only the TinyASR training kit and float32 checkpoint",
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

    print("Downloads complete.", flush=True)


if __name__ == "__main__":
    main()
