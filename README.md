# sluhach

Simple speech‑to‑text CLI tool based on
[transcribe.cpp](https://github.com/handy-computer/transcribe.cpp) v0.6.0.

`sluhach` records audio from your default or selected microphone, recognizes
speech locally in batch mode using GGUF models from
[huggingface.co/handy-computer](https://huggingface.co/handy-computer), and can
type or copy recognized text to the clipboard. Recording stops automatically
after a period of silence detected in Go. It also includes commands to manage
local and downloadable models and a background service that keeps a model warm
in memory.

## Features

- Record from the default microphone or an explicitly selected input device and
  convert speech to text
- Live dictation: recognized phrases are printed as they are recognized and
  typed into the window that currently has keyboard focus (`--type`)
- YAML configuration in `~/.config/sluhach/sluhach.yaml` for microphone
  sources, language, backend, typing, clipboard, `pactl` integration and
  service settings
- Automatic Bluetooth profile switching when recording from a Bluetooth headset
  in A2DP mode: switch to a headset profile with a microphone before recording
  and restore the previous profile afterwards
- Fully local batch recognition with transcribe.cpp and GGUF models (no external
  API calls)
- Leading and trailing silence is trimmed before decoding with Whisper models to
  reduce subtitle-credit hallucinations on silent audio
- Automatic stop after a period of silence
- Stop recording early by running `sluhach recognize` again (or pressing the same
  keybinding)
- Print recognized text to the terminal
- Optional copying of recognized text to the system clipboard
- Background service that keeps a model warm in memory and unloads it after 30
  minutes of inactivity
- Manage GGUF models (list, load/download, remove, clear all, show the built-in
  catalog)
- Clear all downloaded models and the cached xdg-desktop-portal token with
  `sluhach clear`
- Select the compute backend (auto by default; CPU, Vulkan, CUDA or Metal)

## Build and check

All build and check commands are Taskfile tasks:

```bash
task check   # go vet, go fmt, go fix (local dependencies required)
task test    # task check + go test + go test -race (local dependencies required)
task build   # build ./bin/sluhach and its libraries in Docker
task build:go # build locally using installed development dependencies
task release VERSION=v1.2.3 # task build + package bin/sluhach_linux_amd64.tar.gz + publish GitHub release
```

`task build` requires Task, Docker and Docker Compose, but does not require Go
or PortAudio development files on the host. Docker downloads Go modules and
prebuilt transcribe.cpp libraries into separate cached image layers. The build writes the
binary and libraries to `./bin` as the current user. It builds Linux amd64
binaries; internet access is required when the dependency layers are not cached.
The stopped `sluhach` build container remains after the build and is recreated
on the next run.

For local builds, install Go 1.27.5 or newer, Task, a C compiler, `pkg-config`, PortAudio
development files (`portaudio-devel` on Fedora or `portaudio19-dev` on
Debian/Ubuntu), `curl`, and binutils. Then use `task build:go`.

The build produces `./bin/sluhach` and copies `libtranscribe.so` and all
`libggml*.so*` modules next to it. The binary
links dynamically against `libtranscribe.so`, `libggml*.so`, `libportaudio.so`
and the C++ runtime. `CGO_CFLAGS`/`CGO_LDFLAGS` point the compiler and linker at
the build's `third_party/transcribe/include` and `third_party/transcribe/lib`; the binary's
RUNPATH is `$ORIGIN` only, so it resolves the bundled libraries relative to its
own directory and can be moved together with the `lib*.so*` files.
The target system still needs compatible PortAudio and C++ runtime libraries.

## Release archive

`task release VERSION=v1.2.3` builds the binary, packages a relocatable archive
`bin/sluhach_linux_amd64.tar.gz`, and publishes it with `gh release create`
against the current commit (`--target "$(git rev-parse HEAD)"`,
`--generate-notes`). The task requires `VERSION` to be passed explicitly and
the GitHub CLI (`gh`) to be installed and authenticated. The archive contains:

- `sluhach` – the CLI binary with `v1.2.3` embedded via `-ldflags`
- `libtranscribe.so` and all `libggml*.so*` backend modules from
  `third_party/transcribe/lib`
- `README.md` and the transcribe.cpp `LICENSE`

Extract the archive anywhere and run the binary directly; the shared libraries
are loaded from the same directory through the `$ORIGIN` RUNPATH, with no
absolute build paths, `LD_LIBRARY_PATH` or system-wide transcribe.cpp
installation required:

```bash
mkdir -p ~/opt/sluhach
tar -xzf bin/sluhach_linux_amd64.tar.gz -C ~/opt/sluhach
~/opt/sluhach/sluhach --version
~/opt/sluhach/sluhach models available
```

Installing the archive to `/usr/local/bin` or another directory works the same
way as long as the `lib*.so*` files stay next to the executable.

## Install

```bash
task build
sudo install -Dm755 bin/sluhach /usr/local/bin/sluhach
sudo cp -a bin/lib*.so* /usr/local/lib/
sudo ldconfig
```

Alternatively, copy `bin/lib*.so*` next to the binary
(for example into `/usr/local/bin`) so it finds them through the `$ORIGIN`
RUNPATH entry. `task release VERSION=<version>` does this packaging automatically.

## GNOME keybinding (gsettings)

You can bind `sluhach recognize` to a GNOME keyboard shortcut. Recognition
types the result into the focused window by default (or copies it to the
clipboard when `clip.enabled` is `true`), so it works without a terminal
window. Use an absolute path to the binary in the command; GNOME starts
shortcuts with a minimal `PATH`.

The shortcut works as a toggle: press it once to start recording, then press it
again while recording is active to stop the recording immediately and recognize
the audio captured so far. The process started by the first press still prints
and copies the text; the second press only requests the stop.

Optionally start the warm-model service first:

```bash
sluhach service start
```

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
microphone, use `--input` in `COMMAND`, configure the service with
`sluhach service --input <device> start`, or set `input`/`sources` in
`~/.config/sluhach/sluhach.yaml`, because desktop shortcuts may not inherit your
shell environment. To add another shortcut, use a unique `CUSTOM_PATH` (for
example
`/org/gnome/settings-daemon/plugins/media-keys/custom-keybindings/sluhach_cpu/`).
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

If you added additional shortcuts such as `sluhach_cpu/`, repeat the commands
with that `CUSTOM_PATH`. To check for remaining entries:

```bash
dconf dump / | grep -i -C 3 sluhach
```

When `sluhach` is started by a GNOME shortcut there is no terminal attached, so
its output (`listening…`, recognized phrases, errors and so on) goes to the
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
model: qwen3-asr-1.7b
backend: auto
language: ru
wait: 3

# Default microphone: PortAudio index/name or a key from sources.
# Empty selects the system default input device.
input: ""

# Named microphone sources usable in input or with --input NAME.
sources: {}
#  laptop: "Starship/Matisse HD Audio Controller Analog Stereo"
#  headset: "Nothing Ear (3)"

# Live dictation: type recognized phrases into the focused window.
typing:
  enabled: true

# Clipboard: copy recognized text to the system clipboard.
# When disabled, live typing restores the previous clipboard contents.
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

service:
  # Empty uses the system temporary directory.
  runtime_dir: ""
  idle_timeout: 30m
```

Fields:

- `model_dir` – models directory. Default: `~/.local/share/sluhach` (created
  on start). `~` is expanded.
- `model` – default model name from the catalog or a path to a `.gguf`
  file/directory. Default: `qwen3-asr-1.7b`.
- `backend` – transcribe.cpp compute backend: `auto` (default), `cpu`,
  `vulkan`, `cuda` or `metal`. `auto` probes available GPU devices and falls
  back to CPU when none initializes. Unknown values fail at startup. The
  backend is fixed for the process once the engine is initialized.
- `language` – speech recognition language hint (`ru` by default). Use `auto`
  to let the model detect the spoken language. If the selected model does not
  support the hinted language, the hint is ignored and the model falls back to
  its default/autodetection.
- `wait` – default seconds of silence before recording stops. Default: `3`.
- `input` – default microphone input device index, name or a key from
  `sources`. Empty selects the system default input device. Use
  `sluhach recognize --list-inputs` to see available devices.
- `sources` – map of short source names to PortAudio device indices or names.
  Any source name can be used as `input` or with `--input NAME`.
- `typing.enabled` – enable live dictation: type recognized phrases into the
  window that has keyboard focus (`true` by default). When typing is
  unavailable, the command falls back to batch recognition.
- `clip.enabled` – copy recognized text to the system clipboard (`false` by
  default). When `true`, live dictation also copies the full recognized text
  at the end of the session. When `false`, the clipboard is left unchanged,
  including during live dictation, where the previous clipboard contents are
  restored after each pasted phrase.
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
- `service.runtime_dir` – directory for the service socket/log and the
  recording control socket. Empty uses the system temporary directory (for
  example `/tmp`). `~` is expanded.
- `service.idle_timeout` – unload the service model after this idle period.
  Default: `30m`.

Environment variables can override YAML values (they take precedence over the
file; CLI flags take precedence over both):

- `SLUHACH_CONFIG` – custom path to the YAML config file.
- `SLUHACH_MODEL_DIR` – models directory.
- `SLUHACH_MODEL` – default model name or path.
- `SLUHACH_BACKEND` – compute backend.
- `SLUHACH_INPUT` – default microphone input device or source alias.
- `SLUHACH_LANGUAGE` – speech recognition language hint.
- `SLUHACH_WAIT` – default silence wait in seconds.
- `SLUHACH_TYPING` – enable or disable live dictation (`true` by default).
- `SLUHACH_CLIP` – enable or disable copying recognized text to the clipboard
  (`false` by default).
- `SLUHACH_IDLE_TIMEOUT` – service idle timeout.
- `HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY` – standard proxy variables used when
  downloading models.
- `HF_HUB_CACHE`, `HF_HOME` – Hugging Face cache locations. Models already
  present in the cache (`~/.cache/huggingface/hub` by default) are picked up
  without network access.

The root `--cpu-only` flag overrides the configured backend and forces the CPU
backend for in-process recognition and for `service start`/`restart`.

Local models live in `~/.local/share/sluhach` by default. The background
service stores its private socket and log in
`<service.runtime_dir>/sluhach-<uid>/`. In-process recording uses a private
control socket in `<service.runtime_dir>/sluhach-<uid>-record/` so a second
`recognize` invocation can stop it. No secrets are stored in the repository;
`.env.example` contains local example values for optional environment overrides
and `.env` is ignored if you source one locally.

## Basic Usage

Run `sluhach` without arguments to see the built‑in help:

```bash
sluhach --help
```

The main functionality is exposed via four top‑level commands:

- `sluhach recognize` – record from the default or selected microphone and
  recognize speech
- `sluhach clear` – remove all downloaded models and the cached portal token
- `sluhach models` – manage GGUF speech recognition models
- `sluhach service` – manage the background warm-model service

---

## `recognize` – record and recognize speech

The `recognize` command records from the default or selected microphone and
recognizes speech in live mode: each recognized phrase is printed and typed
into the window that has keyboard focus as soon as it is recognized. With
`--type=false` the command falls back to batch recognition and delivers the
full text through the terminal and, when `clip.enabled` is `true`, to the
clipboard.

By default it:

- Uses the model configured in `~/.config/sluhach/sluhach.yaml` (default:
  `qwen3-asr-1.7b`)
- Records from the configured `input` device or source alias, or from the
  system default input device when empty
- Recognizes speech in the configured language (default: `ru`; use
  `--language auto` to autodetect)
- Types each recognized phrase into the window that currently has keyboard
  focus while you dictate (live dictation, `--type`). On the first run the
  xdg-desktop-portal asks for remote-control permission once; the session is
  remembered for later runs. When typing is unavailable, the command falls
  back to batch recognition
- Stops recording after several seconds of silence (configurable with `wait` or
  `--wait`)
- Stops recording early when `sluhach recognize` is run again while recording,
  or on `Ctrl+C`, and recognizes the audio captured so far
- Prints the recognized text to the terminal
- Copies the recognized text to the clipboard when `clip.enabled` is `true`
  (disabled by default; the clipboard stays untouched when `false`)

### Examples

Record from the microphone and type recognized phrases into the focused
window (live dictation is enabled by default):

```bash
sluhach recognize
```

Disable live dictation and deliver the full recognized text through the
terminal (and the clipboard when `clip.enabled` is `true`):

```bash
sluhach recognize --type=false
```

Use the Russian GigaAM model from the catalog:

```bash
sluhach recognize -m gigaam-v3-e2e-rnnt
```

Recognize English speech or autodetect the language:

```bash
sluhach recognize --language en
sluhach recognize --language auto
```

Use a smaller multilingual Whisper model:

```bash
sluhach recognize -m whisper-small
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

Force the CPU backend:

```bash
sluhach recognize --cpu-only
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
  `parakeet-tdt-0.6b-v3`, `whisper-small`, `gigaam-v3-e2e-rnnt`) or a path to a
  `.gguf` file or directory
  - Default: configured `model` (`qwen3-asr-1.7b`)
- `-w, --wait int` – seconds of silence before recording stops
  - Default: configured `wait` (`3`)
- `-i, --input string` – microphone input device index, name, or a source alias
  from `sources` (case-insensitive exact name, or a unique substring match).
  Default: configured `input`, or the system default input device when empty
- `-l, --language string` – speech language hint (short code such as `ru` or
  `en`; `auto` autodetects). Default: configured `language` (`ru`). An
  unsupported hint falls back to the model's default/autodetection
- `-t, --type` – live dictation: print each recognized phrase and type it into
  the window that has keyboard focus. Default: configured `typing.enabled`
  (`true`); pass `--type=false` to disable. When typing is unavailable, the
  command falls back to batch recognition
- `--list-inputs` – list available input devices with PortAudio indices, host
  APIs and names, then exit
- `--no-paste` – do not copy recognized text to the clipboard. Defaults to
  `true` when `clip.enabled` is `false`; pass `--no-paste=false` to copy even
  when clipboard copying is disabled in the config
- `--cpu-only` – force the CPU backend (global flag, overrides the configured
  `backend`)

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

If the background service is running (see `sluhach service`), recognition is
performed by the service using its warm model. Without an explicit `-m` flag
the service uses the model it was configured with; `-m` switches the service to
the requested model. Likewise, an explicit `--input` overrides the service's
configured input for that invocation; without it the configured input or the
service's configured input is used. An explicit `--language` overrides the
service's configured language; without it the service's configured language is
used (`ru` by default). When the service is not running, recognition runs
in-process as usual. If the service is already running, it keeps its configured
compute backend.

---

## `service` – background warm-model service

The `service` command manages a background daemon that preloads a GGUF speech
recognition model into memory on start, so the first recognition is warm. After
30 minutes without recognition requests the model is unloaded from memory; the
next request loads it again on demand. The daemon itself keeps running until it
is stopped.

```bash
sluhach service start
sluhach service --model gigaam-v3-e2e-rnnt start
sluhach service --idle-timeout 30m restart
sluhach service --input "Starship/Matisse HD Audio Controller Analog Stereo" start
sluhach service --language auto start
sluhach service --cpu-only start
sluhach service stop
```

Commands:

- `sluhach service start` – start the daemon and preload the model. If the
  service is already running, prints its PID and configured model without
  restarting it.
- `sluhach service stop` – stop the daemon and remove its private runtime
  directory.
- `sluhach service restart` – restart the daemon and apply the current
  configuration file (`model`, `backend`, `input`, `language`,
  `service.idle_timeout`, model directory). Any flags passed explicitly
  (`--model`, `--idle-timeout`, `--input`, `--language`, `--cpu-only`) override
  the corresponding configured values for this restart.

Flags (persistent for all `service` subcommands):

- `-m, --model string` – model name from the catalog or path to a `.gguf`
  file/directory to preload into memory
  - Default: configured `model` (`qwen3-asr-1.7b`)
- `--idle-timeout duration` – unload the model after this idle period
  - Default: configured `service.idle_timeout` (`30m`)
- `-i, --input string` – default microphone input device index, name or source
  alias used by the daemon's recognition requests (empty uses the configured
  input or the system default device)
- `-l, --language string` – default speech language hint for the daemon's
  recognition requests
  - Default: configured `language` (`ru`); use `auto` to autodetect
- `--cpu-only` – force the CPU backend for the daemon (global flag, overrides
  the configured `backend`)

The daemon listens on a private Unix socket in
`<service.runtime_dir>/sluhach-<uid>/` and logs to
`<service.runtime_dir>/sluhach-<uid>/service.log`. Follow the service log with:

```bash
tail -f /tmp/sluhach-$(id -u)/service.log
```

If `service.runtime_dir` is configured, use that path instead of `/tmp`; the
default log directory is `/tmp/sluhach-<uid>/`. If the model cannot be
preloaded, `start` fails and the runtime directory is cleaned up.

---

## `models` – manage speech recognition models

The `models` command groups subcommands for working with GGUF models.

Run without subcommands to see help:

```bash
sluhach models --help
```

Models are installed under `~/.local/share/sluhach/<id>/<filename>.gguf` by
default. Custom models can also be placed manually either as
`<model-dir>/<name>/<file>.gguf` or as a flat `<model-dir>/<file>.gguf` file,
and can be selected with `recognize -m`.

### `models available` – list models available for download

Show models available in the built‑in offline catalog. The catalog is embedded
in the binary and requires no network access.

```bash
sluhach models available
```

It includes ten GGUF models, ordered from best to worst on a mixed
Russian-English IT dictation benchmark (lower WER first, IT-term accuracy as
tie-breaker):

1. `qwen3-asr-1.7b` – default; accurate multilingual model with automatic language detection
2. `whisper-large-v3` – more accurate Whisper for multilingual dictation with a GPU
3. `whisper-large-v3-turbo` – accurate in many languages, slow without a GPU
4. `parakeet-ultra` – accurate multilingual upgrade to Parakeet TDT 0.6B v3
5. `parakeet-tdt-0.6b-v3` – fast and accurate multilingual model
6. `gigaam-v4-e2e-rnnt` – best Russian and English accuracy in a compact model
7. `gigaam-multilingual-v2-e2e-rnnt` – most accurate GigaAM for Russian; covers 21 languages
8. `whisper-small` – wide language support in a relatively small model
9. `gigaam-v3-e2e-rnnt` – fast Russian dictation model
10. `parakeet-unified-en-0.6b` – best all‑around choice for English dictation

The output is a table with:

- `#` – index number
- `Language` – language code or `multilingual`
- `Name` – model name
- `Size` – approximate size of the model
- `Description` – short description

Use the `Name` from this list with `sluhach models load` to download a
particular model.

### `models load` – download a model

Download a catalog GGUF model by name into the local models directory.

```bash
sluhach models load [name]

# Examples
sluhach models load whisper-small
sluhach models load gigaam-v3-e2e-rnnt
```

Notes:

- The model is fetched from Hugging Face (`handy-computer` repositories) with a
  fallback to the Handy mirror (`blob.handy.computer`), with download progress
  shown in the terminal.
- The file is verified against the pinned SHA-256 checksum and installed as
  `<model-dir>/<name>/<filename>.gguf` using a temporary file and atomic rename.
- A file already present in the local Hugging Face cache is copied without
  network access.
- The command is idempotent: if the model is already installed with a valid
  checksum, it succeeds without downloading again.
- If an installed file has a mismatched checksum, the command fails with a hint
  to run `sluhach models remove <name>` and retry.

### `models remove` – remove a model

Remove a previously downloaded or locally placed model from the local models
directory.

```bash
sluhach models remove [name]

# Example
sluhach models remove whisper-small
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

Both catalog/directory layouts (`<model-dir>/<name>/<file>.gguf`) and flat
custom files (`<model-dir>/<file>.gguf`) are listed.

---

## `clear` – remove downloaded models and cached portal token

Remove all locally installed models and the cached xdg-desktop-portal
RemoteDesktop restore token:

```bash
sluhach clear
```

The command deletes every entry in the configured `model_dir` (downloaded
catalog models, custom GGUF files and temporary files) while keeping the
directory itself, and removes
`$XDG_CACHE_HOME/sluhach/portal-restore-token` (`~/.cache/sluhach/portal-restore-token`
by default). The Hugging Face cache is not touched. After clearing, the next
live dictation asks for remote-control permission in xdg-desktop-portal again.

---

## Deviations from AGENTS.md

- **`task build` builds in Docker and `task build:go` builds locally**: the
  project needs cgo, PortAudio and transcribe.cpp libraries, so `build` wraps
  `docker compose` using `Dockerfile.build`, while `build:go` is the shared
  local/Docker build task called inside the container (it depends on `check`,
  so Docker runs the same vet/fmt/fix gate). `release` depends on `build`,
  packages the bundled shared libraries, and publishes the archive with `gh`.
- **CGO is required (`CGO_ENABLED=1`)**, so the binary is not fully static:
  it uses cgo for `portaudio` and `libtranscribe.so`. `LDFLAGS` therefore does
  not include `-extldflags '-static'`; `-tags netgo`, `-trimpath`, `-w`, `-s`,
  `-buildid=` and the `GCFLAGS` from the template are kept.
- **`internal/sluhach` is the wiring package**: it assembles configuration,
  engine, model manager, background service and the CLI command tree. Business
  logic lives in `internal/*` and `pkg/*`.
- **`-l:libstdc++.so.6` instead of `-lstdc++`**: the CGO link line names the
  runtime library explicitly so local builds work with the runtime package alone.
- **transcribe.cpp is linked as a shared library**: the public C headers are
  pinned in `third_party/transcribe/include`; the prebuilt or CMake-built
  libraries live in ignored `third_party/transcribe/lib`.

## Notes

- All recognition runs locally using transcribe.cpp and GGUF models; an internet
  connection is only required when downloading new models (depending on your
  configuration).
- The transcribe.cpp backend is fixed for the lifetime of a process. Changing
  `backend` in the config (or `SLUHACH_BACKEND`) affects new `recognize`
  processes and `service start`/`restart`; use `service restart` to apply a
  different backend to a running service.
- Bluetooth profile switching uses `pactl.command` (default: `pactl` from PATH)
  unless `pactl.enabled` is false. It is applied around each `recognize` call
  (also when the warm service performs the recognition) and restores the
  previous card profile when recognition ends or fails.
- Clipboard support depends on the underlying OS support and may behave
  slightly differently across platforms.
