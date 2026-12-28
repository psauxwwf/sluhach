# sluhach

Simple speech‑to‑text CLI tool based on
[TinyASR](https://github.com/dkaraush/tinyasr).

`sluhach` records audio from your default or selected microphone, recognizes
speech locally with quantized TinyASR models, prints the text to the terminal
and copies it to the system clipboard. Recording stops automatically after a
period of silence detected in Go. It also includes commands to manage local and
downloadable models.

## Features

- Record from the default microphone or an explicitly selected input device and
  convert speech to text
- Fully local batch recognition with TinyASR `.tzf` models (no external API
  calls)
- Clipboard delivery (enabled by default) and terminal output
- Automatic stop after a period of silence
- Stop recording early by running `sluhach recognize` again (or pressing the same
  keybinding) or with `Ctrl+C`; the audio captured so far is still transcribed
- YAML configuration in `~/.config/sluhach/sluhach.yaml` for microphone
  sources, language, clipboard and `pactl` integration
- Automatic Bluetooth profile switching when recording from a Bluetooth headset
  in A2DP mode: switch to a headset profile with a microphone before recording
  and restore the previous profile afterwards
- Automatic language detection with `tinylid` when `language: auto` (or
  `--language auto`)
- Manage TinyASR models (list, load/download, remove, clear all, show the
  built-in catalog)

## Build and check

All build and check commands are Taskfile tasks:

```bash
task check   # go vet, go fmt, go fix (local dependencies required)
task test    # task check + go test + go test -race (local dependencies required)
task test:e2e # end-to-end tests against ./bin/sluhach (task build first)
task build   # build ./bin/sluhach in Docker
task build:go # build locally using installed development dependencies
task release VERSION=v1.2.3 # task build + package bin/sluhach_linux_amd64.tar.gz + publish GitHub release
```

`task test:e2e` runs the built binary against the real TinyASR models: it
downloads the default `en-ru-uk` model into a temporary directory, checks the
`models`/`clear` commands, and runs recognition (explicit language and
`language: auto`) on a bundled Russian speech fixture with mixed IT terminology
through a virtual ALSA capture device. It does not need a microphone, desktop
audio server, TTS or clipboard; it requires Linux with ALSA and network access
for the model download.

`task build` requires Task, Docker and Docker Compose, but does not require Go,
Rust or PortAudio development files on the host. Docker builds
`libtinyasr.a` from the pinned TinyASR source in a Rust builder stage, then
compiles the Go binary with cgo. The build writes the binary to `./bin` as the
current user. It builds Linux amd64 binaries; internet access is required when
the dependency layers are not cached. The stopped `sluhach` build container
remains after the build and is recreated on the next run.

For local builds, install Go 1.27.5 or newer, Task, Rust/Cargo, a C compiler,
`pkg-config`, PortAudio development files (`portaudio-devel` on Fedora or
`portaudio19-dev` on Debian/Ubuntu), `curl`, and binutils. Then use
`task build:go`; it builds `libtinyasr.a` from source on first run.

The build produces `./bin/sluhach`. The binary embeds `libtinyasr.a` statically
and links dynamically against `libportaudio.so` and the C runtime. The target
system therefore needs compatible PortAudio and C runtime libraries, but no
TinyASR shared library installation.

## Release archive

`task release VERSION=v1.2.3` builds the binary, packages a relocatable archive
`bin/sluhach_linux_amd64.tar.gz`, and publishes it with `gh release create`
against the current commit (`--target "$(git rev-parse HEAD)"`,
`--generate-notes`). The task requires `VERSION` to be passed explicitly and
the GitHub CLI (`gh`) to be installed and authenticated. The archive contains:

- `sluhach` – the CLI binary with `v1.2.3` embedded via `-ldflags`
- `README.md` and the TinyASR `LICENSE`

## Install

```bash
task build
sudo install -Dm755 bin/sluhach /usr/local/bin/sluhach
```

## GNOME keybinding (gsettings)

You can bind `sluhach recognize` to a GNOME keyboard shortcut. Recognition
copies the result to the system clipboard by default (unless `clip.enabled` is
`false` or `--no-paste` is passed), so it works without a terminal window. Use
an absolute path to the binary in the command; GNOME starts shortcuts with a
minimal `PATH`.

The shortcut works as a toggle: press it once to start recording, then press it
again while recording is active to stop the recording immediately and recognize
the audio captured so far. The process started by the first press still prints
and copies the text; the second press only requests the stop.

The example below adds `Super+Alt+R` to run `sluhach recognize`. It appends the
binding to the existing custom keybindings rather than replacing them:

```bash
CUSTOM_PATH='/org/gnome/settings-daemon/plugins/media-keys/custom-keybindings/sluhach/'
CUSTOM_SCHEMA='org.gnome.settings-daemon.plugins.media-keys.custom-keybinding'
COMMAND='/usr/local/bin/sluhach recognize'
BINDING='<Super><Alt>r'

current=$(gsettings get org.gnome.settings-daemon.plugins.media-keys custom-keybindings)
current=${current#@as }
if [[ "$current" == *"'$CUSTOM_PATH'"* ]]; then
  custom_keybindings="$current"
elif [ "$current" = "[]" ]; then
  custom_keybindings="['$CUSTOM_PATH']"
else
  custom_keybindings="${current%]}, '$CUSTOM_PATH']"
fi
gsettings set org.gnome.settings-daemon.plugins.media-keys custom-keybindings "$custom_keybindings"

gsettings set "${CUSTOM_SCHEMA}:${CUSTOM_PATH}" name 'sluhach recognize'
gsettings set "${CUSTOM_SCHEMA}:${CUSTOM_PATH}" command "$COMMAND"
gsettings set "${CUSTOM_SCHEMA}:${CUSTOM_PATH}" binding "$BINDING"
```

Adjust `COMMAND` if `sluhach` is installed elsewhere, and change `BINDING` if
`Super+Alt+R` conflicts with another shortcut. If you need a specific
microphone, use `--input` in `COMMAND` or set `input`/`sources` in
`~/.config/sluhach/sluhach.yaml`, because desktop shortcuts may not inherit
your shell environment. To add another shortcut, use a unique `CUSTOM_PATH`
(for example
`/org/gnome/settings-daemon/plugins/media-keys/custom-keybindings/sluhach_alt/`).
The shortcut appears in GNOME Settings under Keyboard → Custom Shortcuts.

To remove the keybinding and all its dconf entries, reset the custom schema and
remove its path from the list of custom keybindings:

```bash
CUSTOM_PATH='/org/gnome/settings-daemon/plugins/media-keys/custom-keybindings/sluhach/'

dconf reset -f "$CUSTOM_PATH"

current=$(gsettings get org.gnome.settings-daemon.plugins.media-keys custom-keybindings)
current=${current#@as }
updated=$(printf '%s' "$current" | sed "s|, '$CUSTOM_PATH'||; s|'$CUSTOM_PATH', ||; s|'$CUSTOM_PATH'||")
gsettings set org.gnome.settings-daemon.plugins.media-keys custom-keybindings "$updated"
```

If you added additional shortcuts such as `sluhach_alt/`, repeat the commands
with that `CUSTOM_PATH`. To check for remaining entries:

```bash
dconf dump / | grep -i -C 3 sluhach
```

When `sluhach` is started by a GNOME shortcut there is no terminal attached, so
its output (`listening…`, recognized text, errors and so on) goes to the
systemd user journal. To inspect what was printed during a shortcut invocation,
use:

```bash
journalctl --user -t sluhach -n 50 --no-pager   # recent output
journalctl --user -t sluhach -f                 # follow live output
journalctl --user -t sluhach --since "10 minutes ago"
```

## Configuration

`sluhach` reads its runtime settings from a YAML configuration file:

- `~/.config/sluhach/sluhach.yaml` by default (or
  `$XDG_CONFIG_HOME/sluhach/sluhach.yaml` when `XDG_CONFIG_HOME` is set);
- `$SLUHACH_CONFIG` overrides the path when set.

If the file does not exist, `sluhach` creates it with the defaults shown below:

```yaml
model_dir: ~/.local/share/sluhach
model: en-ru-uk
language: ru
wait: 3

# Default microphone: PortAudio index/name or a key from sources.
# Empty selects the system default input device.
input: ""

# Named microphone sources usable in input or with --input NAME.
sources: {}
#  laptop: "Starship/Matisse HD Audio Controller Analog Stereo"
#  headset: "Nothing Ear (3)"

# Clipboard: copy recognized text to the system clipboard.
clip:
  enabled: true

# PulseAudio/PipeWire integration for Bluetooth headset profile switching.
pactl:
  enabled: true
  command: pactl
  source_prefix: bluez_input.
  card_prefix: bluez_card.
  default_sources:
    - default
    - pipewire
    - sysdefault
  headset_profiles:
    - headset-head-unit
    - headset-head-unit-cvsd
```

Fields:

- `model_dir` – models directory. Default: `~/.local/share/sluhach` (created
  on start). `~` is expanded.
- `model` – default model name from the catalog or a path to a `.tzf` file.
  Default: `en-ru-uk`.
- `language` – speech recognition language code (`ru` by default). Use `auto`
  to detect the spoken language with `tinylid` among the languages supported by
  the selected model. TinyASR recognizes exactly one language per run.
- `wait` – default seconds of silence before recording stops. Default: `3`.
- `input` – default microphone input device index, name or a key from
  `sources`. Empty selects the system default input device. Use
  `sluhach recognize --list-inputs` to see available devices.
- `sources` – map of short source names to PortAudio device indices or names.
  Any source name can be used as `input` or with `--input NAME`.
- `clip.enabled` – copy recognized text to the system clipboard (`true` by
  default). When `false`, the clipboard is left untouched unless
  `--no-paste=false` is passed.
- `pactl.enabled` – enable or disable all `pactl` calls (`true` by default).
  When disabled, Bluetooth profile switching is skipped.
- `pactl.command` – `pactl` executable name or path. Default: `pactl`.
- `pactl.source_prefix` and `pactl.card_prefix` – source/card name prefixes
  used to detect Bluetooth sources and cards. Defaults: `bluez_input.` and
  `bluez_card.`.
- `pactl.default_sources` – input values that mean "use the system default
  source" in addition to an empty input. Defaults: `default`, `pipewire`,
  `sysdefault`.
- `pactl.headset_profiles` – preferred profiles with a microphone in order of
  preference. Defaults: `headset-head-unit`, `headset-head-unit-cvsd`.

Environment variables can override YAML values (they take precedence over the
file; CLI flags take precedence over both):

- `SLUHACH_CONFIG` – custom path to the YAML config file.
- `SLUHACH_MODEL_DIR` – models directory.
- `SLUHACH_MODEL` – default model name or path.
- `SLUHACH_INPUT` – default microphone input device or source alias.
- `SLUHACH_LANGUAGE` – speech recognition language code.
- `SLUHACH_WAIT` – default silence wait in seconds.
- `SLUHACH_CLIP` – enable or disable copying recognized text to the clipboard
  (`true` by default).
- `HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY` – standard proxy variables used when
  downloading models.

Local models live in `~/.local/share/sluhach` by default. In-process recording
uses a private control socket in `/tmp/sluhach-<uid>-record/` so a second
`recognize` invocation can stop it. No secrets are stored in the repository;
`.env.example` contains local example values for optional environment
overrides and `.env` is ignored if you source one locally.

## Basic Usage

Run `sluhach` without arguments to see the built‑in help:

```bash
sluhach --help
```

The main functionality is exposed via three top‑level commands:

- `sluhach recognize` – record from the default or selected microphone and
  recognize speech
- `sluhach models` – manage TinyASR speech recognition models
- `sluhach clear` – remove all downloaded models

---

## `recognize` – record and recognize speech

The `recognize` command records from the default or selected microphone,
stops after several seconds of silence, recognizes the captured audio with
TinyASR and delivers the full text through the terminal and, when clipboard
copying is enabled, to the clipboard.

By default it:

- Uses the model configured in `~/.config/sluhach/sluhach.yaml` (default:
  `en-ru-uk`)
- Records from the configured `input` device or source alias, or from the
  system default input device when empty
- Recognizes speech in the configured language (default: `ru`; use
  `--language auto` to detect it with `tinylid`)
- Stops recording after several seconds of silence (configurable with `wait` or
  `--wait`)
- Stops recording early when `sluhach recognize` is run again while recording,
  or on `Ctrl+C`, and recognizes the audio captured so far
- Prints the recognized text to the terminal
- Copies the recognized text to the clipboard when `clip.enabled` is `true`
  (enabled by default)

### Examples

Record from the microphone, recognize and copy the result:

```bash
sluhach recognize
```

Use another language pack from the catalog:

```bash
sluhach recognize -m fr-de
```

Recognize English speech or autodetect the language:

```bash
sluhach recognize --language en
sluhach recognize --language auto
```

Wait up to 8 seconds of silence before stopping recording:

```bash
sluhach recognize -w 8
```

Print the recognized text only (do not copy to clipboard):

```bash
sluhach recognize --no-paste
```

List available microphone input devices:

```bash
sluhach recognize --list-inputs
```

Configure named sources once in `~/.config/sluhach/sluhach.yaml`:

```yaml
input: laptop
sources:
  laptop: "Starship/Matisse HD Audio Controller Analog Stereo"
  headset: "Nothing Ear (3)"
```

Then record from the built-in laptop microphone while keeping a Bluetooth
headset in stereo A2DP mode:

```bash
sluhach recognize
```

Record from the configured Bluetooth headset source; if it is currently in A2DP
mode, `sluhach` switches the card to a headset profile with a microphone before
recording and restores A2DP afterwards:

```bash
sluhach recognize --input headset
```

Stop an active recording early without waiting for silence by invoking the same
command again (for example by pressing the bound shortcut again) or by pressing
`Ctrl+C` in the terminal:

```bash
sluhach recognize
```

In both cases the audio captured so far is transcribed and printed/copied
before the command exits.

### Flags

- `-m, --model string` – model name from the catalog (for example
  `en-ru-uk`, `fr-de`, `zh`) or a path to a `.tzf` file
  - Default: configured `model` (`en-ru-uk`)
- `-w, --wait int` – seconds of silence before recording stops
  - Default: configured `wait` (`3`)
- `-i, --input string` – microphone input device index, name, or a source alias
  from `sources` (case-insensitive exact name, or a unique substring match).
  Default: configured `input`, or the system default input device when empty
- `-l, --language string` – speech language code (for example `ru` or `en`;
  `auto` detects it with `tinylid`). Default: configured `language` (`ru`). The
  language must be supported by the selected model
- `--list-inputs` – list available input devices with PortAudio indices, host
  APIs and names, then exit
- `--no-paste` – do not copy recognized text to the clipboard. Defaults to
  `true` when `clip.enabled` is `false`; pass `--no-paste=false` to copy even
  when clipboard copying is disabled in the config

### Input selection and Bluetooth profiles

PortAudio enumerates both ALSA devices (for example `default`, `pipewire` and
hardware `hw:` devices) and PipeWire/JACK nodes such as the built-in analog
stereo input or `Nothing Ear (3)`. Run `sluhach recognize --list-inputs` to see
the exact indices and names for your system. Use `--input <index>` or
`--input <name>`; an unknown or ambiguous name fails with the list of available
inputs.

When `pactl.enabled` is true and the selected input is a Bluetooth source (for
example `Nothing Ear (3)` or `bluez_input.*`), or when using the default input
and the PulseAudio/PipeWire default source is Bluetooth, `sluhach` checks the
card profile through the configured `pactl.command` (`pactl` by default). If the
card is in a playback-only profile such as `a2dp-sink`, it switches to the first
available profile listed in `pactl.headset_profiles` (`headset-head-unit` when
available, with `headset-head-unit-cvsd` as fallback) before recording and
restores the original profile afterwards, even if recognition fails. Selecting a
non-Bluetooth input (for example the built-in laptop mic) leaves the Bluetooth
card in A2DP stereo mode. Classic Bluetooth headsets cannot provide stereo A2DP
playback and their built-in microphone at the same time; during HFP recording
the headset audio becomes mono 16 kHz mSBC/CVSD. Profile switching requires
`pactl` (or the configured command) and a PipeWire/PulseAudio server; if they
are unavailable, or when `pactl.enabled` is `false`, `sluhach` still attempts
to record from the selected device without switching profiles.

During recording, `sluhach` prints a message indicating that it is listening
and waiting for silence to stop. Running `sluhach recognize` again while
recording is active stops capture immediately and transcribes the audio
captured so far; the second invocation prints `stopping recording` and exits,
while the first one handles the result. Pressing `Ctrl+C` in the first
invocation also stops capture, transcribes the audio captured so far, prints
the result (and copies it when clipboard copying is enabled), and exits without
an error. When recognition finishes, you will see the recognized text in the
terminal and, when the text is copied to the clipboard, a message confirming
it.

---

## `models` – manage speech recognition models

The `models` command groups subcommands for working with TinyASR models.

Run without subcommands to see help:

```bash
sluhach models --help
```

Models are installed as `<model-dir>/<name>.tzf` together with the shared
`silero_vad.onnx` and `tinylid.bin` files. Custom models can also be placed
manually either as `<model-dir>/<name>.tzf` or as an absolute/relative path to a
`.tzf` file, and can be selected with `recognize -m`.

### `models available` – list models available for download

Show models available in the built‑in offline catalog. The catalog is embedded
in the binary and requires no network access.

```bash
sluhach models available
```

The output is a table with:

- `#` – index number
- `Languages` – language codes covered by the model (for example
  `en, ru, uk`)
- `Name` – model name
- `Size` – approximate compressed download size

Use the `Name` from this list with `sluhach models load` to download a
particular model. The default model is `en-ru-uk`; the catalog includes 38
language packs such as `fr-de`, `en-es-it-pt`, `zh`, `ja` and `tr-az`.

### `models load` – download a model

Download a catalog model by name into the local models directory, along with
the shared Silero VAD and `tinylid` language identification models.

```bash
sluhach models load [name]

# Examples
sluhach models load en-ru-uk
sluhach models load fr-de
```

Notes:

- Files are fetched from the pinned TinyASR revision on GitHub, decompressed
  from `.gz` and installed using a temporary file and atomic rename.
- Download progress is shown in the terminal.
- The command is idempotent: already installed files are skipped.

### `models remove` – remove a model

Remove an installed model from the local models directory.

```bash
sluhach models remove [name]

# Example
sluhach models remove fr-de
```

Only local files are deleted; no remote resources are affected.

### `models list` – list installed models

Show models that are already downloaded or placed locally.

```bash
sluhach models list
```

This inspects the local models directory and prints a table with:

- `#` – index number
- `Name` – model name
- `Path` – filesystem path to the model file

---

## `clear` – remove downloaded models

Remove all locally installed models and shared model files:

```bash
sluhach clear
```

The command deletes every entry in the configured `model_dir` (downloaded
catalog models, the shared VAD and language models, custom `.tzf` files and
temporary files) while keeping the directory itself.

---

## Training data and fine-tuning

Optional dataset preparation and fine-tuning for TinyASR are isolated in the
`train/` `uv` project. It downloads Podlodka Speech, CS-FLEURS ru-en, the pinned
TinyASR `en-ru-uk` float32 checkpoint/training kit and upstream `icefall`,
converts audio to 16 kHz mono, builds JSONL manifests and Lhotse cuts, and
writes a weighted `train/data/mix.json`. It also installs a CUDA PyTorch/k2
environment for Zipformer + TDT training. Everything is run through Task from
the repository root (requires `uv`, `git` and an NVIDIA GPU for training):

```bash
task train:all              # download, prepare and build cuts/mix
task train:finetune DRY_RUN=1  # print the trainer command
task train:finetune         # fine-tune the en-ru-uk Zipformer checkpoint
```

See [`train/README.md`](train/README.md) for individual tasks, generated
manifests, mix weights, training variables and OOM notes. `train/data/`,
`train/exp/` and `train/.venv/` are ignored by Git.

---

## Deviations from AGENTS.md

- **`task build` builds in Docker and `task build:go` builds locally**: the
  project needs cgo, PortAudio and `libtinyasr.a`, so `build` wraps
  `docker compose` using `Dockerfile.build`, while `build:go` is the shared
  local/Docker build task called inside the container (it depends on `check`,
  so Docker runs the same vet/fmt/fix gate). `release` depends on `build` and
  publishes the archive with `gh`.
- **CGO is required (`CGO_ENABLED=1`)**, so the binary is not fully static:
  it uses cgo for `portaudio` and `libtinyasr.a`. `LDFLAGS` therefore does not
  include `-extldflags '-static'`; `-tags netgo`, `-trimpath`, `-w`, `-s`,
  `-buildid=` and the `GCFLAGS` from the template are kept.
- **`internal/sluhach` is the wiring package**: it assembles configuration,
  recognizer, model manager and the CLI command tree. Business logic lives in
  `internal/*` and `pkg/*`.
- **TinyASR is linked as a static library**: the public C headers (`tinyasr.h`
  and `tinylid.h`) are pinned in `third_party/tinyasr/include`; `libtinyasr.a`
  is built from the pinned source in ignored `third_party/tinyasr/lib` by
  `task tinyasr:lib` (locally with Cargo or in the Docker Rust stage).

## Notes

- All recognition runs locally using TinyASR models; an internet connection is
  only required when downloading new models.
- TinyASR recognizes exactly one language per run. When `language` is `auto`,
  `sluhach` detects the language among the selected model's languages with
  `tinylid` before recognition.
- Bluetooth profile switching uses `pactl.command` (default: `pactl` from PATH)
  unless `pactl.enabled` is false. It is applied around each `recognize` call
  and restores the previous card profile when recognition ends or fails.
- Clipboard support depends on the underlying OS support and may behave
  slightly differently across platforms.
- TinyASR is licensed under GPL-3.0-or-later; its license is included in the
  release archive.

## Links

- <https://huggingface.co/TelegramMessenger/TinyASR>
