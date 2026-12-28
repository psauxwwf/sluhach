#!/usr/bin/env python3
"""Convert downloaded datasets to 16 kHz mono WAV and JSONL manifests."""

from __future__ import annotations

import io
import json
import math
import os
import re
import shutil
import zlib
from pathlib import Path
from typing import Any

import numpy as np
import pyarrow.parquet as pq
import soundfile as sf
from scipy.signal import resample_poly

ROOT = Path(__file__).resolve().parents[1]
DATA_DIR = ROOT / "data"
RAW_DIR = DATA_DIR / "raw"
AUDIO_DIR = DATA_DIR / "audio"
MANIFEST_DIR = DATA_DIR / "manifests"

SAMPLE_RATE = 16000
# The Zipformer recipe keeps utterances <= 30.5 s; leave some headroom for
# silence-aware splitting and rounding.
MAX_SEGMENT_SECONDS = 29.0
MIN_SEGMENT_SECONDS = 0.5
VALID_FRACTION_DIVISOR = 20


def normalize_text(text: str) -> str:
    """Drop CS-FLEURS emphasis markers and collapse whitespace."""
    return re.sub(r"\s+", " ", text.replace("**", "")).strip()


def relative_audio_path(path: Path) -> str:
    return Path(os.path.relpath(path.resolve(), MANIFEST_DIR.resolve())).as_posix()


def decode_audio(raw: bytes) -> np.ndarray:
    data, sample_rate = sf.read(io.BytesIO(raw), dtype="float32", always_2d=True)
    mono = data.mean(axis=1)
    if sample_rate != SAMPLE_RATE:
        divisor = math.gcd(sample_rate, SAMPLE_RATE)
        mono = resample_poly(
            mono,
            up=SAMPLE_RATE // divisor,
            down=sample_rate // divisor,
        ).astype(np.float32)
    return mono


def find_silence_split(
    audio: np.ndarray, target: float, lower: float, upper: float
) -> float:
    """Find the nearest quiet point to target within [lower, upper] seconds."""
    target = min(max(target, lower), upper)
    if upper <= lower:
        return target

    pad = 0.1
    start = max(0, int((lower - pad) * SAMPLE_RATE))
    end = min(len(audio), int((upper + pad) * SAMPLE_RATE))
    window = int(0.04 * SAMPLE_RATE)
    hop = int(0.01 * SAMPLE_RATE)
    if end - start < window:
        return target

    chunk = audio[start:end].astype(np.float64, copy=False)
    cumulative = np.concatenate(([0.0], np.cumsum(chunk * chunk)))
    starts = np.arange(0, len(chunk) - window + 1, hop)
    rms = np.sqrt(
        np.maximum((cumulative[starts + window] - cumulative[starts]) / window, 0.0)
    )
    centers = start / SAMPLE_RATE + (starts + window / 2) / SAMPLE_RATE
    mask = (centers >= lower) & (centers <= upper)
    if not mask.any():
        return target

    candidate_centers = centers[mask]
    candidate_rms = rms[mask]
    quiet = np.where(candidate_rms <= float(candidate_rms.min()) * 1.5 + 1e-7)[0]
    if len(quiet):
        best = quiet[int(np.argmin(np.abs(candidate_centers[quiet] - target)))]
        return float(candidate_centers[best])
    best = int(np.argmin(candidate_rms))
    return float(candidate_centers[best])


def segment_audio(audio: np.ndarray, text: str) -> list[tuple[float, float, str]]:
    """Split a long recording around the expected word-count boundary."""
    duration = len(audio) / SAMPLE_RATE
    words = text.split()
    if not words:
        return []
    if duration <= MAX_SEGMENT_SECONDS:
        return [(0.0, duration, text)]

    segments: list[tuple[float, float, str]] = []
    start_time = 0.0
    start_word = 0
    total_words = len(words)

    while start_word < total_words:
        remaining_time = duration - start_time
        remaining_words = total_words - start_word
        if remaining_time <= MAX_SEGMENT_SECONDS or remaining_words == 1:
            segments.append((start_time, remaining_time, " ".join(words[start_word:])))
            break

        ideal_duration = min(MAX_SEGMENT_SECONDS * 0.9, remaining_time * 0.9)
        ideal_words = max(
            1, int(round(remaining_words * ideal_duration / remaining_time))
        )
        ideal_end_word = min(total_words - 1, start_word + ideal_words)

        # Prefer ending the text chunk after punctuation, if one is close.
        candidate_start = max(start_word + 1, ideal_end_word - 4)
        candidate_end = min(total_words - 1, ideal_end_word + 2)
        punctuation = [
            index
            for index in range(candidate_start, candidate_end + 1)
            if re.search(r"[.,;:!?…]$", words[index - 1])
        ]
        end_word = (
            min(punctuation, key=lambda index: abs(index - ideal_end_word))
            if punctuation
            else ideal_end_word
        )

        expected = start_time + remaining_time * (
            (end_word - start_word) / remaining_words
        )
        lower = start_time + MIN_SEGMENT_SECONDS
        upper = min(duration - MIN_SEGMENT_SECONDS, start_time + MAX_SEGMENT_SECONDS)
        target = min(max(expected, lower), upper)
        search_lower = max(lower, target - 1.5)
        search_upper = min(upper, target + 1.5)
        split_time = find_silence_split(audio, target, search_lower, search_upper)

        if (
            split_time - start_time < MIN_SEGMENT_SECONDS
            or split_time - start_time > MAX_SEGMENT_SECONDS
        ):
            split_time = target

        segments.append(
            (
                start_time,
                split_time - start_time,
                " ".join(words[start_word:end_word]),
            )
        )
        start_time = split_time
        start_word = end_word

    return segments


def write_jsonl(path: Path, rows: list[dict[str, Any]]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open("w", encoding="utf-8") as handle:
        for row in rows:
            handle.write(json.dumps(row, ensure_ascii=False) + "\n")


def make_row(
    audio: str,
    text: str,
    row_id: str,
    start: float | None = None,
    duration: float | None = None,
) -> dict[str, Any]:
    row: dict[str, Any] = {"audio": audio, "text": text, "id": row_id}
    if start is not None and duration is not None:
        row["start"] = round(start, 6)
        row["duration"] = round(duration, 6)
    return row


def prepare_podlodka() -> dict[str, list[dict[str, Any]]]:
    source = RAW_DIR / "podlodka_speech" / "data"
    parquet_files = sorted(source.glob("*.parquet"))
    if not parquet_files:
        raise RuntimeError(f"No Podlodka parquet files under {source}")

    audio_root = AUDIO_DIR / "podlodka"
    shutil.rmtree(audio_root, ignore_errors=True)
    result: dict[str, list[dict[str, Any]]] = {
        "train": [],
        "validation": [],
        "test": [],
    }

    for parquet_file in parquet_files:
        split = parquet_file.name.split("-", 1)[0]
        if split not in result:
            raise RuntimeError(f"Unexpected Podlodka split in {parquet_file.name}")
        table = pq.read_table(parquet_file)
        for row_number, row in enumerate(table.to_pylist(), 1):
            raw = row["audio"]["bytes"]
            if raw is None:
                raise RuntimeError(
                    f"Missing audio bytes in {parquet_file} row {row_number}"
                )
            audio = decode_audio(raw)
            duration = len(audio) / SAMPLE_RATE
            text = normalize_text(row["transcription"])
            if not text:
                continue

            clip_name = f"podlodka_{split}_{row_number:04d}.wav"
            clip_path = audio_root / split / clip_name
            clip_path.parent.mkdir(parents=True, exist_ok=True)
            sf.write(clip_path, audio, SAMPLE_RATE, subtype="PCM_16")
            relative_path = relative_audio_path(clip_path)

            segments = segment_audio(audio, text)
            for segment_index, (start_time, seg_len, seg_text) in enumerate(segments):
                row_id = f"podlodka-{split}-{row_number:04d}-s{segment_index:02d}"
                if len(segments) == 1:
                    result[split].append(make_row(relative_path, seg_text, row_id))
                else:
                    result[split].append(
                        make_row(
                            relative_path,
                            seg_text,
                            row_id,
                            start=start_time,
                            duration=min(seg_len, duration - start_time),
                        )
                    )

    return result


def ensure_audio(audio_path: Path, source_name: str) -> Path:
    if not audio_path.exists():
        raise RuntimeError(f"Missing audio file: {audio_path}")
    info = sf.info(audio_path)
    if info.samplerate == SAMPLE_RATE and info.channels == 1:
        return audio_path

    target = AUDIO_DIR / "cs_fleurs" / source_name / audio_path.name
    target.parent.mkdir(parents=True, exist_ok=True)
    audio = decode_audio(audio_path.read_bytes())
    sf.write(target, audio, SAMPLE_RATE, subtype="PCM_16")
    return target


def prepare_cs_fleurs() -> dict[str, list[dict[str, Any]]]:
    xtts_meta = RAW_DIR / "cs-fleurs" / "xtts" / "train" / "metadata.jsonl"
    read_meta = RAW_DIR / "cs-fleurs" / "read" / "test" / "metadata.jsonl"
    if not xtts_meta.exists() or not read_meta.exists():
        raise RuntimeError("CS-FLEURS metadata is missing; run task train:download")

    result: dict[str, list[dict[str, Any]]] = {
        "train": [],
        "validation": [],
        "test": [],
    }
    groups: dict[str, set[str]] = {"train": set(), "validation": set()}

    with xtts_meta.open(encoding="utf-8") as handle:
        for line in handle:
            if not line.strip():
                continue
            record = json.loads(line)
            if record.get("language") != "rus-eng":
                continue
            text = normalize_text(record["text"])
            if not text:
                continue
            source_id = record["id"]
            group = re.match(r"^(\d+)_", source_id)
            group_key = group.group(1) if group else source_id
            row_id = f"csfleurs-xtts-{source_id}"
            audio_path = ensure_audio(xtts_meta.parent / record["file_name"], "xtts")
            relative_path = relative_audio_path(audio_path)
            info = sf.info(audio_path)
            duration = info.duration

            if duration > MAX_SEGMENT_SECONDS:
                audio = decode_audio(audio_path.read_bytes())
                segments = segment_audio(audio, text)
            else:
                segments = [(0.0, duration, text)]

            # Keep different synthetic speakers of the same FLEURS source in one split.
            is_validation = (
                zlib.crc32(group_key.encode("utf-8")) % VALID_FRACTION_DIVISOR == 0
            )
            target_split = "validation" if is_validation else "train"
            groups[target_split].add(group_key)
            for segment_index, (start_time, seg_len, seg_text) in enumerate(segments):
                segment_id = f"{row_id}-s{segment_index:02d}"
                if len(segments) == 1:
                    result[target_split].append(
                        make_row(relative_path, seg_text, segment_id)
                    )
                else:
                    result[target_split].append(
                        make_row(
                            relative_path,
                            seg_text,
                            segment_id,
                            start=start_time,
                            duration=min(seg_len, duration - start_time),
                        )
                    )

    with read_meta.open(encoding="utf-8") as handle:
        for line in handle:
            if not line.strip():
                continue
            record = json.loads(line)
            if record.get("language") != "rus-eng":
                continue
            text = normalize_text(record["text"])
            if not text:
                continue
            source_id = record["id"]
            row_id = f"csfleurs-read-{source_id}"
            audio_path = ensure_audio(read_meta.parent / record["file_name"], "read")
            relative_path = relative_audio_path(audio_path)
            info = sf.info(audio_path)
            duration = info.duration
            if duration > MAX_SEGMENT_SECONDS:
                audio = decode_audio(audio_path.read_bytes())
                segments = segment_audio(audio, text)
            else:
                segments = [(0.0, duration, text)]

            for segment_index, (start_time, seg_len, seg_text) in enumerate(segments):
                segment_id = f"{row_id}-s{segment_index:02d}"
                if len(segments) == 1:
                    result["test"].append(make_row(relative_path, seg_text, segment_id))
                else:
                    result["test"].append(
                        make_row(
                            relative_path,
                            seg_text,
                            segment_id,
                            start=start_time,
                            duration=min(seg_len, duration - start_time),
                        )
                    )

    print(
        "CS-FLEURS source groups: "
        + ", ".join(f"{split}={len(keys)}" for split, keys in sorted(groups.items())),
        flush=True,
    )
    return result


def manifest_stats(rows: list[dict[str, Any]]) -> dict[str, Any]:
    hours = 0.0
    for row in rows:
        audio_path = (MANIFEST_DIR / row["audio"]).resolve()
        info = sf.info(audio_path)
        duration = float(
            row.get("duration", info.duration - float(row.get("start", 0)))
        )
        hours += duration
    return {
        "rows": len(rows),
        "audio_files": len({row["audio"] for row in rows}),
        "hours": round(hours / 3600, 4),
    }


def main() -> None:
    MANIFEST_DIR.mkdir(parents=True, exist_ok=True)
    podlodka = prepare_podlodka()
    cs_fleurs = prepare_cs_fleurs()

    outputs = {
        "train_podlodka.jsonl": podlodka["train"],
        "train_cs_fleurs.jsonl": cs_fleurs["train"],
        "valid_podlodka.jsonl": podlodka["validation"],
        "valid_cs_fleurs.jsonl": cs_fleurs["validation"],
        "valid.jsonl": podlodka["validation"] + cs_fleurs["validation"],
        "test_podlodka.jsonl": podlodka["test"],
        "test_cs_fleurs.jsonl": cs_fleurs["test"],
        "test.jsonl": podlodka["test"] + cs_fleurs["test"],
    }
    stats: dict[str, Any] = {}
    for filename, rows in outputs.items():
        write_jsonl(MANIFEST_DIR / filename, rows)
        stats[filename.removesuffix(".jsonl")] = manifest_stats(rows)

    (MANIFEST_DIR / "stats.json").write_text(
        json.dumps(stats, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
    )
    for name, item in stats.items():
        print(f"{name}: {item['rows']} rows, {item['hours']:.2f} h", flush=True)


if __name__ == "__main__":
    main()
