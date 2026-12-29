# tinyasr

Simple speech‑to‑text CLI tool based on
[TinyASR](https://github.com/dkaraush/tinyasr).

`tinyasr` records audio from your default or selected microphone, recognizes
speech locally with quantized TinyASR models and, by default, streams recognized
segments to the terminal as they become available without touching the
clipboard. Clipboard copying and pasting the full text into the focused window
are optional. Recording stops automatically after a period of silence detected
in Go. It also includes commands to manage local and downloadable models.

## Features

- Record from the default microphone or an explicitly selected input device and
  convert speech to text
- Fully local recognition with TinyASR `.tzf` models (no external API calls)
- Streaming terminal output by default: recognized segments are printed as
  soon as they are available while recording (`stream.enabled`, `--stream`)
- Optional clipboard copy and paste into the focused window (like
  `Ctrl+Shift+V`) after recognition
- Automatic stop after a period of silence
- Stop recording early by running `tinyasr reco` again (or pressing the same
  keybinding) or with `Ctrl+C`; the audio captured so far is still transcribed
- YAML configuration in `~/.config/tinyasr/tinyasr.yaml` for microphone
  sources, language, output mode, clipboard and `pactl` integration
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
task test:e2e # end-to-end tests against ./bin/tinyasr (task build first)
task build   # build ./bin/tinyasr in Docker
task build:go # build locally using installed development dependencies
task release VERSION=v1.2.3 # task build + package bin/tinyasr_linux_amd64.tar.gz + publish GitHub release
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
the dependency layers are not cached. The stopped `tinyasr` build container
remains after the build and is recreated on the next run.

For local builds, install Go 1.27.5 or newer, Task, Rust/Cargo, a C compiler,
`pkg-config`, PortAudio development files (`portaudio-devel` on Fedora or
`portaudio19-dev` on Debian/Ubuntu), `curl`, and binutils. Then use
`task build:go`; it builds `libtinyasr.a` from source on first run.

The build produces `./bin/tinyasr`. The binary embeds `libtinyasr.a` statically
and links dynamically against `libportaudio.so` and the C runtime. The target
system therefore needs compatible PortAudio and C runtime libraries, but no
TinyASR shared library installation.

## Release archive

`task release VERSION=v1.2.3` builds the binary, packages a relocatable archive
`bin/tinyasr_linux_amd64.tar.gz`, and publishes it with `gh release create`
against the current commit (`--target "$(git rev-parse HEAD)"`,
`--generate-notes`). The task requires `VERSION` to be passed explicitly and
the GitHub CLI (`gh`) to be installed and authenticated. The archive contains:

- `tinyasr` – the CLI binary with `v1.2.3` embedded via `-ldflags`
- `README.md` and the TinyASR `LICENSE`

## Install

```bash
task build
sudo install -Dm755 bin/tinyasr /usr/local/bin/tinyasr
```

## GNOME keybinding (gsettings)

You can bind `tinyasr reco` to a GNOME keyboard shortcut. By default it
streams recognized segments to the terminal (the systemd user journal when
started from a shortcut) and leaves the clipboard untouched. To paste the result
into the focused window from a shortcut, enable `typing.enabled: true` (pass
`--type` or `--no-paste=false --type` in the command) and optionally
`clip.enabled: true` to keep the text in the clipboard. Use an absolute path to
the binary in the command; GNOME starts shortcuts with a minimal `PATH` (and the
paste helper also expects `gjs` and `wl-clipboard` on `PATH`).

The shortcut works as a toggle: press it once to start recording, then press it
again while recording is active to stop the recording immediately and recognize
the audio captured so far. The process started by the first press still prints
the text (and copies it when clipboard copying is enabled); the second press
only requests the stop.

The example below adds `Super+Alt+R` to run `tinyasr reco`. It appends the
binding to the existing custom keybindings rather than replacing them:

```bash
CUSTOM_PATH='/org/gnome/settings-daemon/plugins/media-keys/custom-keybindings/tinyasr/'
CUSTOM_SCHEMA='org.gnome.settings-daemon.plugins.media-keys.custom-keybinding'
COMMAND='/usr/local/bin/tinyasr reco'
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

gsettings set "${CUSTOM_SCHEMA}:${CUSTOM_PATH}" name 'tinyasr reco'
gsettings set "${CUSTOM_SCHEMA}:${CUSTOM_PATH}" command "$COMMAND"
gsettings set "${CUSTOM_SCHEMA}:${CUSTOM_PATH}" binding "$BINDING"
```

Adjust `COMMAND` if `tinyasr` is installed elsewhere, and change `BINDING` if
`Super+Alt+R` conflicts with another shortcut. If you need a specific
microphone, use `--input` in `COMMAND` or set `input`/`sources` in
`~/.config/tinyasr/tinyasr.yaml`, because desktop shortcuts may not inherit
your shell environment. To add another shortcut, use a unique `CUSTOM_PATH`
(for example
`/org/gnome/settings-daemon/plugins/media-keys/custom-keybindings/tinyasr_alt/`).
The shortcut appears in GNOME Settings under Keyboard → Custom Shortcuts.

To remove the keybinding and all its dconf entries, reset the custom schema and
remove its path from the list of custom keybindings:

```bash
CUSTOM_PATH='/org/gnome/settings-daemon/plugins/media-keys/custom-keybindings/tinyasr/'

dconf reset -f "$CUSTOM_PATH"

current=$(gsettings get org.gnome.settings-daemon.plugins.media-keys custom-keybindings)
current=${current#@as }
updated=$(printf '%s' "$current" | sed "s|, '$CUSTOM_PATH'||; s|'$CUSTOM_PATH', ||; s|'$CUSTOM_PATH'||")
gsettings set org.gnome.settings-daemon.plugins.media-keys custom-keybindings "$updated"
```

If you added additional shortcuts such as `tinyasr_alt/`, repeat the commands
with that `CUSTOM_PATH`. To check for remaining entries:

```bash
dconf dump / | grep -i -C 3 tinyasr
```

When `tinyasr` is started by a GNOME shortcut there is no terminal attached, so
its output (`listening…`, recognized text, errors and so on) goes to the
systemd user journal. To inspect what was printed during a shortcut invocation,
use:

```bash
journalctl --user -t tinyasr -n 50 --no-pager   # recent output
journalctl --user -t tinyasr -f                 # follow live output
journalctl --user -t tinyasr --since "10 minutes ago"
```

## Configuration

`tinyasr` reads its runtime settings from a YAML configuration file:

- `~/.config/tinyasr/tinyasr.yaml` by default (or
  `$XDG_CONFIG_HOME/tinyasr/tinyasr.yaml` when `XDG_CONFIG_HOME` is set);
- `$TINYASR_CONFIG` overrides the path when set.

If the file does not exist, `tinyasr` creates it with the defaults shown below:

```yaml
model_dir: ~/.local/share/tinyasr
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

# Streaming output: print recognized segments to the terminal as they become
# available while recording. Set enabled to false to print only the final text.
stream:
  enabled: true

# Paste mode: copy recognized text to the clipboard and paste it into the
# focused window (Ctrl+Shift+V) after recognition. Disabled by default; set
# enabled to true to paste.
typing:
  enabled: false

# Clipboard: copy recognized text to the system clipboard. Disabled by default;
# set enabled to true to copy.
clip:
  enabled: false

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

- `model_dir` – models directory. Default: `~/.local/share/tinyasr` (created
  on start). `~` is expanded.
- `model` – default model name from the catalog or a path to a `.tzf` file.
  Default: `en-ru-uk`.
- `language` – speech recognition language code (`ru` by default). Use `auto`
  to detect the spoken language with `tinylid` among the languages supported by
  the selected model. TinyASR recognizes exactly one language per run.
- `wait` – default seconds of silence before recording stops. Default: `3`.
- `input` – default microphone input device index, name or a key from
  `sources`. Empty selects the system default input device. Use
  `tinyasr reco --list-inputs` to see available devices.
- `sources` – map of short source names to PortAudio device indices or names.
  Any source name can be used as `input` or with `--input NAME`.
- `stream.enabled` – print recognized segments to the terminal while recording
  (`true` by default). Set to `false` to print only the final recognized text
  after recording stops.
- `typing.enabled` – paste recognized text into the focused window after copying
  it to the clipboard (`false` by default). Requires `gjs`, `wl-clipboard` and a
  desktop portal with RemoteDesktop support (GNOME on Wayland). Enable it with
  `--type` for one run.
- `clip.enabled` – copy recognized text to the system clipboard (`false` by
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

- `TINYASR_CONFIG` – custom path to the YAML config file.
- `TINYASR_MODEL_DIR` – models directory.
- `TINYASR_MODEL` – default model name or path.
- `TINYASR_INPUT` – default microphone input device or source alias.
- `TINYASR_LANGUAGE` – speech recognition language code.
- `TINYASR_WAIT` – default silence wait in seconds.
- `TINYASR_STREAM` – enable or disable streaming terminal output (`true` by
  default). Set to `false` to print only the final recognized text.
- `TINYASR_TYPING` – enable or disable pasting recognized text into the focused
  window (`false` by default).
- `TINYASR_CLIP` – enable or disable copying recognized text to the clipboard
  (`false` by default).
- `HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY` – standard proxy variables used when
  downloading models.

Local models live in `~/.local/share/tinyasr` by default. In-process recording
uses a private control socket in `/tmp/tinyasr-<uid>-record/` so a second
`reco` invocation can stop it. No secrets are stored in the repository;
`.env.example` contains local example values for optional environment
overrides and `.env` is ignored if you source one locally.

## Basic Usage

Run `tinyasr` without arguments to see the built‑in help:

```bash
tinyasr --help
```

The main functionality is exposed via three top‑level commands:

- `tinyasr reco` – record from the default or selected microphone and
  recognize speech
- `tinyasr models` – manage TinyASR speech recognition models
- `tinyasr clear` – remove all downloaded models and the cached portal token

---

## `reco` – record and recognize speech

The `reco` command records from the default or selected microphone,
stops after several seconds of silence, recognizes the captured audio with
TinyASR and prints recognized segments to the terminal as they become available.
By default the clipboard is left untouched; when clipboard copying is enabled
the full text is copied when recognition finishes, and when paste mode is
enabled it is also pasted into the focused window.

By default it:

- Uses the model configured in `~/.config/tinyasr/tinyasr.yaml` (default:
  `en-ru-uk`)
- Records from the configured `input` device or source alias, or from the
  system default input device when empty
- Recognizes speech in the configured language (default: `ru`; use
  `--language auto` to detect it with `tinylid`)
- Stops recording after several seconds of silence (configurable with `wait` or
  `--wait`)
- Stops recording early when `tinyasr reco` is run again while recording,
  or on `Ctrl+C`, and recognizes the audio captured so far
- Prints recognized segments to the terminal as they become available
  (`stream.enabled` is `true` by default; use `--stream=false` to print only
  the final text)
- Copies the recognized text to the clipboard when `clip.enabled` is `true`
  (disabled by default; enable with `clip.enabled`, `TINYASR_CLIP=true` or
  `--no-paste=false`)
- Pastes the recognized text into the focused window when `typing.enabled` is
  `true` (disabled by default; enable with `typing.enabled`, `TINYASR_TYPING=true`
  or `--type`)

### Output modes

Terminal output is streamed by default: each recognized segment is printed on
its own line as soon as TinyASR finishes it, without waiting for recording to
stop. Set `stream.enabled: false`, `TINYASR_STREAM=false` or pass
`--stream=false` to print only the final text.

By default `tinyasr` uses the terminal-only streaming mode and does not modify
the clipboard. Clipboard and paste output are optional and still happen once
with the complete text after recognition finishes:

- **Terminal streaming only** (default): print recognized segments progressively
  and leave the clipboard untouched (`stream.enabled: true`,
  `clip.enabled: false`, `typing.enabled: false`).
- **Clipboard only**: copy the full text to the system clipboard without sending
  keystrokes. Enable with `clip.enabled: true`, `TINYASR_CLIP=true` or pass
  `--no-paste=false` while keeping paste mode disabled.
- **Clipboard plus paste**: copy the text to the clipboard and send `Ctrl+Shift+V`
  to the window that has keyboard focus through the xdg-desktop-portal
  RemoteDesktop interface. Enable with `typing.enabled: true` (and optionally
  `clip.enabled: true` to keep the text in the clipboard), or pass `--type`
  (plus `--no-paste=false` to copy as well). The first run asks the desktop
  portal for permission and caches a restore token in
  `~/.cache/tinyasr/portal-restore-token`, so later runs usually paste without a
  prompt. Requires `gjs`, `wl-clipboard` (`wl-copy`/`wl-paste`) and a Wayland
  desktop with RemoteDesktop support. If paste is unavailable, `tinyasr` prints
  a warning and still prints (and copies, when enabled) the text.

### Examples

Record from the microphone and stream recognized text to the terminal:

```bash
tinyasr reco
```

Copy the result to the clipboard and paste it into the focused window:

```bash
tinyasr reco --no-paste=false --type
```

Copy the result to the clipboard without pasting:

```bash
tinyasr reco --no-paste=false --type=false
```

Print only the final recognized text after recognition stops:

```bash
tinyasr reco --stream=false
```

Use another language pack from the catalog:

```bash
tinyasr reco -m fr-de
```

Recognize English speech or autodetect the language:

```bash
tinyasr reco --language en
tinyasr reco --language auto
```

Wait up to 8 seconds of silence before stopping recording:

```bash
tinyasr reco -w 8
```

Print the recognized text only (do not copy to clipboard):

```bash
tinyasr reco --no-paste
```

List available microphone input devices:

```bash
tinyasr reco --list-inputs
```

Configure named sources once in `~/.config/tinyasr/tinyasr.yaml`:

```yaml
input: laptop
sources:
  laptop: "Starship/Matisse HD Audio Controller Analog Stereo"
  headset: "Nothing Ear (3)"
```

Then record from the built-in laptop microphone while keeping a Bluetooth
headset in stereo A2DP mode:

```bash
tinyasr reco
```

Record from the configured Bluetooth headset source; if it is currently in A2DP
mode, `tinyasr` switches the card to a headset profile with a microphone before
recording and restores A2DP afterwards:

```bash
tinyasr reco --input headset
```

Stop an active recording early without waiting for silence by invoking the same
command again (for example by pressing the bound shortcut again) or by pressing
`Ctrl+C` in the terminal:

```bash
tinyasr reco
```

In both cases the audio captured so far is transcribed and printed (and copied
when clipboard copying is enabled) before the command exits.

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
- `--stream` – print recognized segments as they become available while
  recording. Defaults to configured `stream.enabled` (`true`). Pass
  `--stream=false` to print only the final text
- `-t, --type` – paste recognized text into the focused window after
  recognition. Defaults to configured `typing.enabled` (`false`). Pass
  `--type=false` to disable pasting
- `--no-paste` – do not copy recognized text to the clipboard. Defaults to
  `true` when `clip.enabled` is `false` (the default); pass `--no-paste=false`
  to copy even when clipboard copying is disabled in the config

### Input selection and Bluetooth profiles

PortAudio enumerates both ALSA devices (for example `default`, `pipewire` and
hardware `hw:` devices) and PipeWire/JACK nodes such as the built-in analog
stereo input or `Nothing Ear (3)`. Run `tinyasr reco --list-inputs` to see
the exact indices and names for your system. Use `--input <index>` or
`--input <name>`; an unknown or ambiguous name fails with the list of available
inputs.

When `pactl.enabled` is true and the selected input is a Bluetooth source (for
example `Nothing Ear (3)` or `bluez_input.*`), or when using the default input
and the PulseAudio/PipeWire default source is Bluetooth, `tinyasr` checks the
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
are unavailable, or when `pactl.enabled` is `false`, `tinyasr` still attempts
to record from the selected device without switching profiles.

During recording, `tinyasr` prints a message indicating that it is listening
and waiting for silence to stop. Running `tinyasr reco` again while
recording is active stops capture immediately and transcribes the audio
captured so far; the second invocation prints `stopping recording` and exits,
while the first one handles the result. Pressing `Ctrl+C` in the first
invocation also stops capture, transcribes the audio captured so far, prints
the result (and copies it when clipboard copying is enabled), and exits without
an error. When recognition finishes, you will see the recognized text streamed
in the terminal and, when the text is copied to the clipboard, a message
confirming it.

---

## `models` – manage speech recognition models

The `models` command groups subcommands for working with TinyASR models.

Run without subcommands to see help:

```bash
tinyasr models --help
```

Models are installed as `<model-dir>/<name>.tzf` together with the shared
`silero_vad.onnx` and `tinylid.bin` files. Custom models can also be placed
manually either as `<model-dir>/<name>.tzf` or as an absolute/relative path to a
`.tzf` file, and can be selected with `reco -m`.

### `models available` – list models available for download

Show models available in the built‑in offline catalog. The catalog is embedded
in the binary and requires no network access.

```bash
tinyasr models available
```

The output is a table with:

- `#` – index number
- `Languages` – language codes covered by the model (for example
  `en, ru, uk`)
- `Name` – model name
- `Size` – approximate compressed download size

Use the `Name` from this list with `tinyasr models load` to download a
particular model. The default model is `en-ru-uk`; the catalog includes 38
language packs such as `fr-de`, `en-es-it-pt`, `zh`, `ja` and `tr-az`.

### `models load` – download a model

Download a catalog model by name into the local models directory, along with
the shared Silero VAD and `tinylid` language identification models.

```bash
tinyasr models load [name]

# Examples
tinyasr models load en-ru-uk
tinyasr models load fr-de
```

Notes:

- Files are fetched from the pinned TinyASR revision on GitHub, decompressed
  from `.gz` and installed using a temporary file and atomic rename.
- Download progress is shown in the terminal.
- The command is idempotent: already installed files are skipped.

### `models remove` – remove a model

Remove an installed model from the local models directory.

```bash
tinyasr models remove [name]

# Example
tinyasr models remove fr-de
```

Only local files are deleted; no remote resources are affected.

### `models list` – list installed models

Show models that are already downloaded or placed locally.

```bash
tinyasr models list
```

This inspects the local models directory and prints a table with:

- `#` – index number
- `Name` – model name
- `Path` – filesystem path to the model file

---

## `clear` – remove downloaded models

Remove all locally installed models and shared model files:

```bash
tinyasr clear
```

The command deletes every entry in the configured `model_dir` (downloaded
catalog models, the shared VAD and language models, custom `.tzf` files and
temporary files) while keeping the directory itself. It also removes the cached
xdg-desktop-portal restore token (`~/.cache/tinyasr/portal-restore-token`) so
the next paste shows the permission dialog again.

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
- **`internal/tinyasr` is the wiring package**: it assembles configuration,
  recognizer, model manager and the CLI command tree. Business logic lives in
  `internal/*` and `pkg/*`.
- **TinyASR is linked as a static library**: the public C headers (`tinyasr.h`
  and `tinylid.h`) are pinned in `third_party/tinyasr/include`; `libtinyasr.a`
  is built from the pinned source in ignored `third_party/tinyasr/lib` by
  `task tinyasr:lib` (locally with Cargo or in the Docker Rust stage). The
  Docker stage caches the source download separately from the Taskfiles and
  reuses Cargo caches, while `tinyasr:lib` only downloads source when the
  library actually needs rebuilding.

## Notes

- All recognition runs locally using TinyASR models; an internet connection is
  only required when downloading new models.
- TinyASR recognizes exactly one language per run. When `language` is `auto`,
  `tinyasr` detects the language among the selected model's languages with
  `tinylid` before recognition.
- Bluetooth profile switching uses `pactl.command` (default: `pactl` from PATH)
  unless `pactl.enabled` is false. It is applied around each `reco` call
  and restores the previous card profile when recognition ends or fails.
- Clipboard support depends on the underlying OS support and may behave
  slightly differently across platforms.
- Paste mode uses `gjs` and `wl-clipboard` to paste through
  xdg-desktop-portal RemoteDesktop; without them the text is still printed and
  copied to the clipboard, with a `paste is not available` warning.
- Streaming terminal output uses TinyASR's incremental file transcription: each
  completed sentence or pause-delimited piece is printed as soon as it is
  decoded, while clipboard and paste still receive the complete joined text at
  the end.
- TinyASR is licensed under GPL-3.0-or-later; its license is included in the
  release archive.

## Links

- <https://huggingface.co/TelegramMessenger/TinyASR>
