#!/usr/bin/env python3
"""Benchmark TinyASR runtime models on Lhotse cuts (WER/CER/RTF)."""

from __future__ import annotations

import argparse
import ctypes
import gzip
import json
import re
import time
import unicodedata
from pathlib import Path

import numpy as np
import soundfile as sf


class TinyASR:
    """Minimal ctypes wrapper around the TinyASR C API."""

    def __init__(self, lib_path: Path) -> None:
        self.lib = ctypes.CDLL(str(lib_path))
        self.lib.tinyasr_load_file.restype = ctypes.c_void_p
        self.lib.tinyasr_load_file.argtypes = [
            ctypes.c_char_p,
            ctypes.c_char_p,
            ctypes.c_char_p,
            ctypes.c_size_t,
        ]
        self.lib.tinyasr_free.argtypes = [ctypes.c_void_p]
        self.lib.tinyasr_set_threads.argtypes = [ctypes.c_void_p, ctypes.c_uint32]
        self.lib.tinyasr_file_new.restype = ctypes.c_void_p
        self.lib.tinyasr_file_new.argtypes = [
            ctypes.c_void_p,
            ctypes.c_char_p,
            ctypes.c_uint32,
            ctypes.c_char_p,
            ctypes.c_size_t,
        ]
        self.lib.tinyasr_file_push.argtypes = [
            ctypes.c_void_p,
            ctypes.c_void_p,
            ctypes.c_size_t,
        ]
        self.lib.tinyasr_file_finish.argtypes = [ctypes.c_void_p]
        self.lib.tinyasr_file_next.restype = ctypes.c_char_p
        self.lib.tinyasr_file_next.argtypes = [ctypes.c_void_p]
        self.lib.tinyasr_file_free.argtypes = [ctypes.c_void_p]

    def load_model(self, model: Path, vad: Path, threads: int) -> int:
        err = ctypes.create_string_buffer(512)
        handle = self.lib.tinyasr_load_file(
            str(model).encode(), str(vad).encode(), err, len(err)
        )
        if not handle:
            raise RuntimeError(f"{model}: {err.value.decode()}")
        self.lib.tinyasr_set_threads(handle, threads)
        return handle

    def free_model(self, handle: int) -> None:
        self.lib.tinyasr_free(handle)

    def transcribe(self, handle: int, samples: np.ndarray, lang: str) -> str:
        err = ctypes.create_string_buffer(512)
        f = self.lib.tinyasr_file_new(handle, lang.encode(), 0, err, len(err))
        if not f:
            raise RuntimeError(f"tinyasr_file_new failed: {err.value.decode()}")
        try:
            audio = np.ascontiguousarray(samples, dtype=np.float32)
            self.lib.tinyasr_file_push(f, audio.ctypes.data, audio.size)
            self.lib.tinyasr_file_finish(f)
            parts = []
            while True:
                raw = self.lib.tinyasr_file_next(f)
                if not raw:
                    break
                for seg in json.loads(raw.decode()):
                    text = seg.get("text", "").strip()
                    if text:
                        parts.append(text)
            return " ".join(parts)
        finally:
            self.lib.tinyasr_file_free(f)


def normalize(text: str) -> str:
    text = unicodedata.normalize("NFKC", text).lower().replace("ё", "е")
    text = re.sub(r"[^\w\s]", " ", text, flags=re.UNICODE)
    return re.sub(r"\s+", " ", text).strip()


def edit_distance(a: list[str], b: list[str]) -> int:
    if len(a) < len(b):
        a, b = b, a
    prev = list(range(len(b) + 1))
    for i, x in enumerate(a, 1):
        cur = [i]
        for j, y in enumerate(b, 1):
            cur.append(min(prev[j] + 1, cur[j - 1] + 1, prev[j - 1] + (x != y)))
        prev = cur
    return prev[-1]


def load_cuts(path: Path, limit: int | None = None) -> list[dict]:
    rows = []
    with gzip.open(path, "rt", encoding="utf-8") as f:
        for line in f:
            d = json.loads(line)
            sup = d["supervisions"][0]
            rec = d["recording"]
            rows.append(
                {
                    "id": d["id"],
                    "audio": rec["sources"][0]["source"],
                    "sr": rec["sampling_rate"],
                    "start": d.get("start", 0.0) or 0.0,
                    "dur": d.get("duration"),
                    "text": sup["text"],
                    "lang": sup.get("language", "ru"),
                }
            )
            if limit is not None and len(rows) >= limit:
                break
    return rows


def summarize(rows: list[dict], subset: str) -> dict | None:
    selected = [r for r in rows if subset == "all" or r["id"].startswith(subset)]
    if not selected:
        return None
    w_ed = w_tot = c_ed = c_tot = 0
    for r in selected:
        ref, hyp = normalize(r["ref"]), normalize(r["hyp"])
        rw, hw = ref.split(), hyp.split()
        w_ed += edit_distance(rw, hw)
        w_tot += len(rw)
        rc, hc = ref.replace(" ", ""), hyp.replace(" ", "")
        c_ed += edit_distance(list(rc), list(hc))
        c_tot += len(rc)
    return {
        "n": len(selected),
        "audio_sec": sum(r["duration"] for r in selected),
        "wer_pct": 100.0 * w_ed / w_tot if w_tot else 0.0,
        "cer_pct": 100.0 * c_ed / c_tot if c_tot else 0.0,
    }


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--lib", type=Path, required=True, help="libtinyasr shared library"
    )
    parser.add_argument("--vad", type=Path, required=True, help="Silero VAD ONNX file")
    parser.add_argument("--cuts", type=Path, default=Path("data/cuts/test.jsonl.gz"))
    parser.add_argument(
        "--model",
        action="append",
        required=True,
        metavar="LABEL=PATH",
        help="model label and uncompressed .tzf path (repeatable)",
    )
    parser.add_argument("--json", type=Path, help="write detailed results JSON")
    parser.add_argument("--limit", type=int, help="evaluate only first N cuts")
    parser.add_argument("--threads", type=int, default=4)
    args = parser.parse_args()

    models = []
    for spec in args.model:
        label, sep, path = spec.partition("=")
        if not sep:
            parser.error(f"--model expects LABEL=PATH, got {spec!r}")
        models.append((label, Path(path)))

    tinyasr = TinyASR(args.lib)
    rows = load_cuts(args.cuts, args.limit)
    results = {"cuts": str(args.cuts), "models": []}

    for label, path in models:
        print(f"=== {label}: {path}", flush=True)
        handle = tinyasr.load_model(path, args.vad, args.threads)
        started = time.time()
        hypotheses = []
        audio_sec = 0.0
        try:
            for i, r in enumerate(rows, 1):
                audio, sr = sf.read(r["audio"], dtype="float32", always_2d=True)
                audio = audio.mean(axis=1)
                if sr != r["sr"] or sr != 16000:
                    raise RuntimeError(f"expected 16 kHz audio, got {sr} for {r['id']}")
                if r["start"]:
                    audio = audio[int(round(r["start"] * sr)) :]
                if r["dur"] is not None:
                    audio = audio[: int(round(r["dur"] * sr))]
                duration = len(audio) / sr
                audio_sec += duration
                hyp = tinyasr.transcribe(handle, audio, r["lang"])
                hypotheses.append(
                    {
                        "id": r["id"],
                        "ref": r["text"],
                        "hyp": hyp,
                        "duration": duration,
                    }
                )
                if i % 25 == 0 or i == len(rows):
                    print(f"{i}/{len(rows)} {time.time() - started:.1f}s", flush=True)
        finally:
            tinyasr.free_model(handle)
        elapsed = time.time() - started
        summaries = {}
        for subset in ("all", "podlodka", "csfleurs"):
            summary = summarize(hypotheses, subset)
            if summary is None:
                continue
            summaries[subset] = summary
            print(
                f"{subset}: n={summary['n']} audio={summary['audio_sec']:.1f}s "
                f"WER={summary['wer_pct']:.2f}% CER={summary['cer_pct']:.2f}%"
            )
        rtf = elapsed / audio_sec if audio_sec else 0.0
        print(
            f"elapsed={elapsed:.1f}s audio={audio_sec:.1f}s "
            f"RTF={rtf:.3f}x realtime={(1 / rtf if rtf else 0.0):.1f}x",
            flush=True,
        )
        results["models"].append(
            {
                "label": label,
                "path": str(path),
                "elapsed_sec": elapsed,
                "audio_sec": audio_sec,
                "rtf": rtf,
                "summaries": summaries,
                "rows": hypotheses,
            }
        )

    if args.json:
        args.json.parent.mkdir(parents=True, exist_ok=True)
        args.json.write_text(
            json.dumps(results, ensure_ascii=False, indent=2) + "\n",
            encoding="utf-8",
        )
        print(f"wrote {args.json}")


if __name__ == "__main__":
    main()
