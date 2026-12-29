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
# Full pipeline: uv sync + download + normalize/manifests + cuts/mix
task train:all

# Individual stages
task train:sync
task train:download
task train:download:datasets
task train:download:tinyasr
task train:prepare
task train:cuts

# Override the default duration-based sampling emphasis (2x Podlodka, 1x CS-FLEURS)
task train:cuts PODLODKA_EMPHASIS=3.0 CS_FLEURS_EMPHASIS=1.0

# Print the exact trainer command without creating the experiment directory
task train:finetune DRY_RUN=1

# Fine-tune the en-ru-uk Zipformer + TDT/LSTM checkpoint
task train:finetune

# Override schedule/batching or pass extra run.py flags after --
task train:finetune EXP_DIR="$PWD/train/exp/run2" END_STEP=3000 COOLDOWN_STEPS=500
task train:finetune -- --partial-init

# Remove generated audio/manifests/cuts/mix (keeps raw downloads and TinyASR kit)
task train:clean
```

## Fine-tuning

`task train:finetune` wraps `data/tinyasr/train/run.py` with the pinned
`en-ru-uk` checkpoint, tokenizer, language order (`en,ru,uk`) and the prepared
mix/cuts. Defaults:

| Variable | Default | Meaning |
|---|---|---|
| `EXP_DIR` | `train/exp/en-ru-uk` | new/empty experiment directory |
| `GPUS` | `0` | `CUDA_VISIBLE_DEVICES` list |
| `INIT_CKPT` | `data/tinyasr/checkpoints/float32/en-ru-uk/model.safetensors` | initial float checkpoint path |
| `START_STEP` | `1000` | initial step loaded from `INIT_CKPT` |
| `END_STEP` | `1200` | final training step |
| `COOLDOWN_STEPS` | `100` | linear LR cooldown tail |
| `LR_SCALE` | `0.005` | scale of the base LR |
| `MAX_DURATION` | `300` | max audio seconds per batch |
| `SAVE_EVERY` | `100` | checkpoint interval (must be >= 100) |

The defaults are the working low-LR schedule for this ~7 h mix: 100 steps at
constant LR (`checkpoint-1100.pt`) improved held-out test WER. Earlier 6000-step
runs at `LR_SCALE=0.30` collapsed generalization. After fine-tuning, export with
`all=8` for best quality or run a short QAT phase for a compact 4-bit model:

```bash
# QAT from a fine-tuned float checkpoint (select the first checkpoint, e.g. step 1100+100)
task train:finetune INIT_CKPT="$PWD/train/exp/en-ru-uk-tune2/checkpoint-1100.pt" \
  EXP_DIR="$PWD/train/exp/en-ru-uk-qat" START_STEP=1100 END_STEP=1300 \
  COOLDOWN_STEPS=100 LR_SCALE=0.005 SAVE_EVERY=100 CLI_ARGS=--qat
```

`EXP_DIR` must be empty or absent: `run.py` initializes from the float32
`model.safetensors` with a fresh optimizer state and does not resume optimizer
state. Checkpoints, `best-*` models and TensorBoard logs are written under
`EXP_DIR` (ignored by Git).

The environment is Linux x86_64 with an NVIDIA GPU (tested on RTX 5060 Ti
16 GB): PyTorch `2.15.0+cu132`, torchaudio `2.11.1+cu132`, k2
`1.24.4.dev20261125+cuda13.2.torch2.15.0` (cp313 wheel),
`numba`/`numba-cuda[cu13]` for the TDT kernel, plus `safetensors`,
`sentencepiece`, `tensorboard`, `kaldialign`, `pypinyin` and `lhotse<2`.
`icefall` is used from the pinned `data/icefall` checkout via
`--icefall-root` (no pip install).

Two local compatibility details are handled by `scripts/download_data.py`:
the pinned TinyASR `zipformer_v9a/train.py` is patched to add its missing
`import os`, and `recipes/zipformer_tdt.json` mirrors the upstream recipe with
`tdt-budget` lowered from `6e8` to `2.5e8` logits so TDT loss fits a 16 GB GPU
(peak about 9.8 GB at `MAX_DURATION=300`). Raise `tdt-budget` on larger GPUs or
lower `MAX_DURATION` if you hit OOM. `lhotse` is pinned `<2` because Lhotse 2.0
rejects `DynamicBucketingSampler.state_dict()` on the eager cuts used by the
trainer.

For checkpoint averaging, QAT and export to `.tzf.gz`, follow the last section
of `data/tinyasr/train/README.md` (`checkpoint.py`, `support/export_tzf2.py`
for Zipformer models).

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
3. `scripts/make_cuts.py` invokes the pinned
   `data/tinyasr/train/prepare_cuts.py` for every manifest, builds gzip Lhotse
   cuts under `data/cuts/`, and writes `data/mix.json` with weights proportional
   to each source's duration multiplied by its emphasis.

## Outputs

| Manifest / cuts | Rows / cuts | Duration |
|---|---:|---:|
| `train_podlodka.jsonl` | 84 segments from 67 clips | 0.42 h |
| `train_cs_fleurs.jsonl` | 2378 clips (1360 source groups) | 6.58 h |
| `valid.jsonl` (Podlodka validation + held-out CS-FLEURS) | 135 | 0.44 h |
| `test.jsonl` (Podlodka test + CS-FLEURS read-test) | 361 | 1.05 h |

Per-source manifests are also written as `valid_podlodka.jsonl`,
`valid_cs_fleurs.jsonl`, `test_podlodka.jsonl`, `test_cs_fleurs.jsonl`; summary
counts are in `data/manifests/stats.json`.

With defaults (`2.0` Podlodka emphasis, `1.0` CS-FLEURS emphasis),
`data/mix.json` gives roughly 11.2% of sampled audio to Podlodka and 88.8% to
CS-FLEURS. The default `valid.jsonl.gz` is used as `--dev`; `test.jsonl.gz` is
kept out of training and checkpoint selection.

The downloaded `data/tinyasr/train/README.md` documents the upstream TinyASR
fine-tuning and export flow (`zipformer_tdt.json` for `en-ru-uk`). This project
provides the CUDA training environment, the local 16 GB recipe override and the
`task train:finetune` wrapper described above.
