# TinyASR training data

Self-contained `uv` project for building a Russian + English code-switched
fine-tuning mix for TinyASR `en-ru-uk`:

- **Podlodka Speech** (`bond005/podlodka_speech`, revision
  `4a9161485a70ea849ccaa54a72faa9bfc0a60627`) — real Russian tech podcast
  speech with English IT terms. The dataset card does not declare a license;
  check it before redistributing derived models.
- **CS-FLEURS ru-en** (`byan/cs-fleurs`, revision
  `0cdbf166c5517ae4b6eb1c54248522eedec53017`) — Russian/English code-switched
  speech (`xtts/train` for training, `read/test` held out for evaluation).
  Licensed CC-BY-NC-4.0.
- **TinyASR training kit and `en-ru-uk` float32 checkpoint**
  (`TelegramMessenger/TinyASR`, revision
  `7a22af6ecb5b28aab96afb92be6b528b079a4d7d`).

All datasets, audio conversions, manifests, Lhotse cuts and the training kit
live under `train/data/` (ignored by Git). Run everything through Task from the
repository root; `uv` manages `train/.venv` and `train/uv.lock`.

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

# Remove generated audio/manifests/cuts/mix (keeps raw downloads and TinyASR kit)
task train:clean
```

## Pipeline

1. `scripts/download_data.py` pins each Hugging Face revision and downloads:
   - `data/raw/podlodka_speech/data/*.parquet`
   - CS-FLEURS `ru-en` metadata and audio
   - `data/tinyasr/train/**`, `data/tinyasr/checkpoints/float32/en-ru-uk/**`
     and `data/tinyasr/checkpoints/manifest.json`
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

The downloaded `data/tinyasr/train/README.md` documents the TinyASR fine-tuning
and export flow (`zipformer_tdt.json` for `en-ru-uk`). The `uv` environment here
contains the CPU dependencies needed for data preparation and cut building;
training additionally needs a matching CUDA PyTorch/torchaudio/k2 and the
upstream `icefall` package as described there.
