#!/usr/bin/env python3
"""Build TinyASR Lhotse cuts and a weighted training mix."""

from __future__ import annotations

import argparse
import json
import subprocess
import sys
from pathlib import Path

from lhotse import CutSet

ROOT = Path(__file__).resolve().parents[1]
MANIFEST_DIR = ROOT / "data" / "manifests"
CUTS_DIR = ROOT / "data" / "cuts"
PREPARE_CUTS = ROOT / "data" / "tinyasr" / "train" / "prepare_cuts.py"


def build_cuts(manifest_name: str, cuts_name: str) -> Path:
    manifest = MANIFEST_DIR / manifest_name
    output = CUTS_DIR / cuts_name
    if not manifest.exists():
        raise RuntimeError(f"Missing manifest: {manifest}")
    if not PREPARE_CUTS.exists():
        raise RuntimeError(f"Missing TinyASR prepare_cuts.py: {PREPARE_CUTS}")
    output.unlink(missing_ok=True)
    subprocess.run(
        [
            sys.executable,
            str(PREPARE_CUTS),
            "--input",
            str(manifest),
            "--lang",
            "ru",
            "--out-cuts",
            str(output),
            "--min-duration",
            "0.5",
            "--max-duration",
            "30.0",
        ],
        check=True,
    )
    return output


def summarize(path: Path) -> tuple[int, float]:
    cuts = CutSet.from_file(path)
    return len(cuts), sum(cut.duration for cut in cuts) / 3600


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--podlodka-emphasis",
        type=float,
        default=2.0,
        help="sampling emphasis for Podlodka Speech relative to its duration",
    )
    parser.add_argument(
        "--cs-fleurs-emphasis",
        type=float,
        default=1.0,
        help="sampling emphasis for CS-FLEURS relative to its duration",
    )
    args = parser.parse_args()
    if args.podlodka_emphasis < 0 or args.cs_fleurs_emphasis < 0:
        parser.error("emphasis values must be non-negative")
    if args.podlodka_emphasis == 0 and args.cs_fleurs_emphasis == 0:
        parser.error("at least one emphasis value must be positive")

    CUTS_DIR.mkdir(parents=True, exist_ok=True)
    train_cuts = {
        "podlodka": build_cuts("train_podlodka.jsonl", "train_podlodka.jsonl.gz"),
        "cs_fleurs": build_cuts("train_cs_fleurs.jsonl", "train_cs_fleurs.jsonl.gz"),
    }
    valid_cuts = build_cuts("valid.jsonl", "valid.jsonl.gz")
    test_cuts = build_cuts("test.jsonl", "test.jsonl.gz")

    summaries: dict[str, tuple[int, float]] = {}
    for name, path in train_cuts.items():
        summaries[name] = summarize(path)
    summaries["valid"] = summarize(valid_cuts)
    summaries["test"] = summarize(test_cuts)

    podlodka_count, podlodka_hours = summaries["podlodka"]
    cs_fleurs_count, cs_fleurs_hours = summaries["cs_fleurs"]
    podlodka_weight = podlodka_hours * args.podlodka_emphasis
    cs_fleurs_weight = cs_fleurs_hours * args.cs_fleurs_emphasis
    total_weight = podlodka_weight + cs_fleurs_weight
    mix = {
        str(train_cuts["podlodka"].resolve()): round(podlodka_weight / total_weight, 8),
        str(train_cuts["cs_fleurs"].resolve()): round(
            cs_fleurs_weight / total_weight, 8
        ),
    }
    mix_path = ROOT / "data" / "mix.json"
    mix_path.write_text(
        json.dumps(mix, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
    )

    for name, (count, hours) in summaries.items():
        print(f"{name}: {count} cuts, {hours:.2f} h", flush=True)
    print(
        "mix: "
        f"podlodka={mix[str(train_cuts['podlodka'].resolve())]:.3f}, "
        f"cs_fleurs={mix[str(train_cuts['cs_fleurs'].resolve())]:.3f} "
        f"({podlodka_count} / {cs_fleurs_count} source cuts)",
        flush=True,
    )


if __name__ == "__main__":
    main()
