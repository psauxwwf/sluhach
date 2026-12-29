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
    parser.add_argument(
        "--synthetic-emphasis",
        type=float,
        default=0.5,
        help="sampling emphasis for synthetic IT-term speech relative to its duration",
    )
    args = parser.parse_args()
    if (
        args.podlodka_emphasis < 0
        or args.cs_fleurs_emphasis < 0
        or args.synthetic_emphasis < 0
    ):
        parser.error("emphasis values must be non-negative")
    if (
        args.podlodka_emphasis == 0
        and args.cs_fleurs_emphasis == 0
        and args.synthetic_emphasis == 0
    ):
        parser.error("at least one emphasis value must be positive")

    CUTS_DIR.mkdir(parents=True, exist_ok=True)
    train_cuts = {
        "podlodka": build_cuts("train_podlodka.jsonl", "train_podlodka.jsonl.gz"),
        "cs_fleurs": build_cuts("train_cs_fleurs.jsonl", "train_cs_fleurs.jsonl.gz"),
    }
    synthetic_manifest = MANIFEST_DIR / "train_synthetic_it.jsonl"
    if synthetic_manifest.exists():
        train_cuts["synthetic_it"] = build_cuts(
            "train_synthetic_it.jsonl", "train_synthetic_it.jsonl.gz"
        )
    valid_cuts = build_cuts("valid.jsonl", "valid.jsonl.gz")
    test_cuts = build_cuts("test.jsonl", "test.jsonl.gz")

    summaries: dict[str, tuple[int, float]] = {}
    for name, path in train_cuts.items():
        summaries[name] = summarize(path)
    summaries["valid"] = summarize(valid_cuts)
    summaries["test"] = summarize(test_cuts)

    emphases = {
        "podlodka": args.podlodka_emphasis,
        "cs_fleurs": args.cs_fleurs_emphasis,
        "synthetic_it": args.synthetic_emphasis,
    }
    weights = {name: summaries[name][1] * emphases[name] for name in train_cuts}
    total_weight = sum(weights.values())
    if total_weight <= 0:
        parser.error("training mix has zero total weight")
    mix = {
        str(train_cuts[name].resolve()): round(weight / total_weight, 8)
        for name, weight in weights.items()
    }
    mix_path = ROOT / "data" / "mix.json"
    mix_path.write_text(
        json.dumps(mix, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
    )

    for name, (count, hours) in summaries.items():
        print(f"{name}: {count} cuts, {hours:.2f} h", flush=True)
    mix_summary = ", ".join(
        f"{name}={mix[str(train_cuts[name].resolve())]:.3f} ({summaries[name][0]} cuts)"
        for name in train_cuts
    )
    print(f"mix: {mix_summary}", flush=True)


if __name__ == "__main__":
    main()
