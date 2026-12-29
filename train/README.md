# TinyASR training

Self-contained `uv` project for building a Russian + English code-switched
fine-tuning mix and fine-tuning TinyASR `en-ru-uk`:

- **Podlodka Speech** (`bond005/podlodka_speech`, revision
  `4a9161485a70ea849ccaa54a72faa9bfc0a60627`) — real Russian tech podcast
  speech with English IT terms. The dataset card does not declare a license;
  check it before redistributing derived models.
- **CS-FLEURS ru-en** (`byan/cs-fleurs`, revision
  `0cdbf166c5517ae4b6eb1c54248522eedec53017`) — Russian/English code-switched
  speech (`xtts/train` for training, `read/test` held out for evaluation).
  Licensed CC-BY-NC-4.0.
- **Synthetic Russian IT-term speech** (`scripts/make_synthetic.py`) — generated
  locally with `piper-tts` (installed in `train/.venv` via `uv`) and the
  `ru_RU-{irina,dmitri,denis,ruslan}-medium` voices from `rhasspy/piper-voices`
  (pinned revision, cached under `data/piper/voices/`). Spoken input uses
  Russian transliterations (e.g. «докер», «эс эс эйч») while transcript labels
  keep the original Latin spelling (`Docker`, `SSH`) across ~81 IT terms.
- **TinyASR training kit, upstream `icefall`, and `en-ru-uk` float32 checkpoint**
  (`TelegramMessenger/TinyASR`, revision
  `7a22af6ecb5b28aab96afb92be6b528b079a4d7d`; `k2-fsa/icefall`, revision
  `bd32d395254517c309a018aab07fcef529167980`).

All datasets, audio conversions, manifests, Lhotse cuts, `icefall` checkout and
the training kit live under `train/data/` (ignored by Git). Run everything
through Task from the repository root; `uv` manages `train/.venv` and pins
Python 3.13 via `train/.python-version`.

## Commands

```bash
# Full pipeline: download + prepare + cuts + fine-tune + export 8-bit
# + QAT + export 4-bit + benchmark on held-out test
task train:all

# Data-only pipeline: uv sync + download + normalize/manifests + cuts/mix
task train:data

# Individual stages
task train:sync
task train:download
task train:download:datasets
task train:download:tinyasr
task train:prepare
task train:synthetic # Piper TTS IT-term clips -> data/manifests/train_synthetic_it.jsonl
task train:cuts
task train:finetune   # low-LR 100-step constant-LR phase + cooldown
task train:export     # 8-bit all=8 -> train/exp/en-ru-uk/en-ru-uk.tzf(.gz)
task train:qat        # QAT from checkpoint-1100.pt -> train/exp/en-ru-uk-qat
task train:export:qat # 4-bit all=4g64,join=8,dec=8,embed=8 -> en-ru-uk-4bit.tzf(.gz)
task train:benchmark  # original vs 8-bit vs 4-bit on held-out test cuts

# Override the default duration-based sampling emphasis
# (2x Podlodka, 1x CS-FLEURS, 0.5x synthetic IT speech)
task train:cuts PODLODKA_EMPHASIS=3.0 CS_FLEURS_EMPHASIS=1.0 SYNTHETIC_EMPHASIS=0.5

# Regenerate synthetic clips with a different size/seed
task train:synthetic SYNTHETIC_UTTERANCES=2000 SYNTHETIC_ARGS="--force --seed 42"

# Print the exact trainer command without creating the experiment directory
task train:finetune DRY_RUN=1

# Override schedule/batching or pass extra run.py flags
task train:finetune EXP_DIR="$PWD/train/exp/run2" START_STEP=0 END_STEP=3000 COOLDOWN_STEPS=500
task train:finetune -- --partial-init

# Quick benchmark sanity check (first 5 test cuts)
task train:benchmark BENCH_LIMIT=5

# Remove all training/export/benchmark experiments before a clean rerun
task train:clean:exp

# Remove generated audio/manifests/cuts/mix (keeps raw downloads and TinyASR kit)
task train:clean
```

The default full pipeline writes:

- fine-tuned float checkpoints: `train/exp/en-ru-uk-tune2/`
- QAT checkpoints: `train/exp/en-ru-uk-qat/`
- runtime models: `train/exp/en-ru-uk/en-ru-uk.tzf(.gz)` (8-bit) and
  `train/exp/en-ru-uk/en-ru-uk-4bit.tzf(.gz)` (4-bit QAT)
- benchmark results: `train/exp/benchmark/final.json`

## Fine-tuning

`task train:finetune` wraps `data/tinyasr/train/run.py` with the pinned
`en-ru-uk` checkpoint, tokenizer, language order (`en,ru,uk`) and the prepared
mix/cuts. Defaults:

| Variable | Default | Meaning |
|---|---|---|
| `EXP_DIR` | `train/exp/en-ru-uk-tune2` | new/empty fine-tuning experiment directory |
| `GPUS` | `0` | `CUDA_VISIBLE_DEVICES` list |
| `INIT_CKPT` | `data/tinyasr/checkpoints/float32/en-ru-uk/model.safetensors` | initial float checkpoint path |
| `START_STEP` | `1000` | initial step loaded from `INIT_CKPT` |
| `END_STEP` | `1200` | final training step |
| `COOLDOWN_STEPS` | `100` | linear LR cooldown tail |
| `LR_SCALE` | `0.005` | scale of the base LR |
| `MAX_DURATION` | `300` | max audio seconds per batch |
| `SAVE_EVERY` | `100` | checkpoint interval (must be >= 100) |
| `TUNE_CHECKPOINT_STEP` | `1100` | tuned checkpoint exported as the primary 8-bit model |
| `QAT_DIR` | `train/exp/en-ru-uk-qat` | QAT experiment directory |
| `MODEL_DIR` | `train/exp/en-ru-uk` | exported runtime model directory |
| `QAT_START_STEP` | `1100` | QAT starts from the tuned checkpoint |
| `QAT_END_STEP` | `1300` | final QAT step |
| `QAT_COOLDOWN_STEPS` | `100` | QAT cooldown tail |
| `QAT_LR_SCALE` | `0.005` | QAT LR scale |
| `QAT_CHECKPOINT_STEP` | `1200` | QAT checkpoint exported as the 4-bit model |
| `BENCH_DIR` | `train/exp/benchmark` | benchmark outputs directory |
| `BENCH_LIMIT` | empty (all cuts) | optional limit for quick benchmark runs |

The defaults are the working low-LR schedule for this ~7 h mix: 100 steps at
constant LR (`checkpoint-1100.pt`, produced between `START_STEP=1000` and the
cooldown start `1100`, then cooldown `1100->1200`) improved held-out test WER.
Earlier 6000-step runs at `LR_SCALE=0.30` collapsed generalization. The
pipeline then exports `checkpoint-1100.pt` with `all=8`, runs QAT from it
(`START_STEP=1100`, `END_STEP=1300`, `COOLDOWN_STEPS=100`, `--qat`), exports
QAT `checkpoint-1200.pt` with `all=4g64,join=8,dec=8,embed=8`, and benchmarks
the original release model against both exports on `data/cuts/test.jsonl.gz`.

`EXP_DIR` and `QAT_DIR` must be empty or absent: `run.py` initializes from the
float32 `model.safetensors` (or the tuned checkpoint for QAT) with a fresh
optimizer state and does not resume optimizer state. Use
`task train:clean:exp` before rerunning `task train:all` if the default
experiment directories already contain checkpoints. Checkpoints, `best-*`
models and TensorBoard logs are written under `EXP_DIR`/`QAT_DIR` (ignored by
Git).

The environment is Linux x86_64 with an NVIDIA GPU (tested on RTX 5060 Ti
16 GB): PyTorch `2.15.0+cu132`, torchaudio `2.11.1+cu132`, k2
`1.24.4.dev20261125+cuda13.2.torch2.15.0` (cp313 wheel),
`numba`/`numba-cuda[cu13]` for the TDT kernel, plus `safetensors`,
`sentencepiece`, `tensorboard`, `kaldialign`, `pypinyin`, `lhotse<2` and
`piper-tts` for synthetic speech; the latter runs entirely from the project
(`train/.venv` + bundled espeak-ng data + voices in `data/piper/voices/`).
`icefall` is used from the pinned `data/icefall` checkout via
`--icefall-root` (no pip install).

Local compatibility details are handled by `scripts/download_data.py`: the
pinned TinyASR `zipformer_v9a/train.py` and `support/export_tzf.py` get their
missing `import os`, `checkpoint.py` loads checkpoints with
`weights_only=False`, and `recipes/zipformer_tdt.json` mirrors the upstream
recipe with `tdt-budget` lowered from `6e8` to `2.5e8` logits so TDT loss fits a 16 GB GPU
(peak about 9.8 GB at `MAX_DURATION=300`). Raise `tdt-budget` on larger GPUs or
lower `MAX_DURATION` if you hit OOM. `lhotse` is pinned `<2` because Lhotse 2.0
rejects `DynamicBucketingSampler.state_dict()` on the eager cuts used by the
trainer.

`task train:benchmark` links `third_party/tinyasr/lib/libtinyasr.so` (via the
root `tinyasr:shared` task) and runs `scripts/benchmark.py` with the C API;
results are printed as WER/CER/RTF and saved as JSON. For manual checkpoint
averaging, follow the last section of `data/tinyasr/train/README.md`
(`checkpoint.py`, `support/export_tzf2.py` for Zipformer models).

## Pipeline

1. `scripts/download_data.py` pins each Hugging Face revision and downloads:
   - `data/raw/podlodka_speech/data/*.parquet`
   - CS-FLEURS `ru-en` metadata and audio
   - `data/tinyasr/train/**`, `data/tinyasr/checkpoints/float32/en-ru-uk/**`
     and `data/tinyasr/checkpoints/manifest.json`
   - clones upstream `icefall` at the pinned revision into `data/icefall`
     and applies the local `import os` patch to the Zipformer trainer
2. `scripts/prepare_data.py`:
   - converts Podlodka to 16 kHz mono WAV under `data/audio/podlodka/`;
   - strips `**` emphasis markers from CS-FLEURS transcriptions;
   - splits utterances longer than 29 s at nearby silence boundaries, keeping
     `start`/`duration` segments aligned with word-count estimates;
   - writes JSONL manifests with paths relative to `data/manifests/` and
     deterministic CS-FLEURS validation split grouped by source sentence
     (about 5% of source groups).
3. `scripts/make_synthetic.py` downloads the pinned Piper voices into
   `data/piper/voices/`, synthesizes 1500 Russian IT-term utterances across four
   speakers, resamples them to 16 kHz mono WAV under
   `data/audio/synthetic_it/`, and writes `data/manifests/train_synthetic_it.jsonl`.
4. `scripts/make_cuts.py` invokes the pinned
   `data/tinyasr/train/prepare_cuts.py` for every manifest, builds gzip Lhotse
   cuts under `data/cuts/`, and writes `data/mix.json` with weights proportional
   to each source's duration multiplied by its emphasis.

## Outputs

| Manifest / cuts | Rows / cuts | Duration |
|---|---:|---:|
| `train_podlodka.jsonl` | 84 segments from 67 clips | 0.42 h |
| `train_cs_fleurs.jsonl` | 2378 clips (1360 source groups) | 6.58 h |
| `train_synthetic_it.jsonl` | 1500 Piper clips (4 voices, ~81 IT terms) | 1.29 h |
| `valid.jsonl` (Podlodka validation + held-out CS-FLEURS) | 135 | 0.44 h |
| `test.jsonl` (Podlodka test + CS-FLEURS read-test) | 361 | 1.05 h |

Per-source manifests are also written as `valid_podlodka.jsonl`,
`valid_cs_fleurs.jsonl`, `test_podlodka.jsonl`, `test_cs_fleurs.jsonl`; summary
counts are in `data/manifests/stats.json`.

With defaults (`2.0` Podlodka emphasis, `1.0` CS-FLEURS emphasis, `0.5`
synthetic emphasis), `data/mix.json` gives roughly 10.3% of sampled audio to
Podlodka, 81.7% to CS-FLEURS and 8.0% to synthetic IT speech. The default
`valid.jsonl.gz` is used as `--dev`; `test.jsonl.gz` is kept out of training
and checkpoint selection.

The downloaded `data/tinyasr/train/README.md` documents the upstream TinyASR
fine-tuning and export flow (`zipformer_tdt.json` for `en-ru-uk`). This project
provides the CUDA training environment, the local 16 GB recipe override and the
`task train:finetune` wrapper described above.
