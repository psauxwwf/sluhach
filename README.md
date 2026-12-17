# sluhach

Simple speech‑to‑text CLI tool based on [Vosk](https://alphacephei.com/vosk/).

`sluhach` records audio from your default microphone, recognizes speech locally
using Vosk models, copies recognized text to the clipboard, and shows desktop
notifications about recording status. It also includes simple commands to
manage local and remote models and a background service that keeps a model warm
in memory.

## Features

- Record from the default microphone and convert speech to text
- Fully local recognition using Vosk models (no external API calls)
- Automatic stop after a period of silence
- Print recognized text to the terminal
- Optional copying of recognized text to the system clipboard
- Desktop notifications on recording start and finish
- Optional background service that keeps a model warm in memory and unloads it
  after 30 minutes of inactivity
- Manage Vosk models (list, load/download, remove, show available)

## Dependencies and build

Build requirements (Fedora example):

```bash
sudo dnf install golang gcc gcc-c++ cmake pkgconf-pkg-config portaudio-devel \
    vulkan-loader-devel vulkan-headers spirv-headers-devel glslc vulkan-tools \
    wget unzip curl binutils
```

`vulkan-tools` is optional and only useful for checking the Vulkan setup;
transcribe.cpp still runs on its CPU backend when Vulkan is unavailable.

Versions are pinned where possible: transcribe.cpp `0.6.0`, Go 1.26 in `go.mod`
(the local toolchain may be newer). The public
transcribe.cpp headers are committed under `third_party/transcribe/include`;
sources, build output and shared libraries live in ignored
`third_party/transcribe/{src,build,lib}`.

Fetch the transcribe.cpp shared libraries (`libtranscribe.so` and all
`libggml*.so` backend modules) before building Go code:

```bash
task transcribe:native  # download the official Linux x86_64 cpu-vulkan build
task transcribe:lib     # or build from source with CMake (TRANSCRIBE_VULKAN=ON/OFF)
```

Both tasks are idempotent and skip downloading or rebuilding when
`third_party/transcribe/lib/libtranscribe.so` already exists. `task build`
depends on `transcribe:native`, so no C++ compiler or CMake is required for a
local build. Set `task transcribe:lib TRANSCRIBE_VULKAN=OFF` for a CPU-only
CMake build.

The Vosk header and shared library (`vosk_api.h`, `libvosk.so`) are not tracked
in Git and are temporarily still expected in the repository root for local
builds until the migration to transcribe.cpp is complete. Both files are covered
by `.gitignore`. If only the model files are needed, `task vosk.model`
downloads the default models.

If `portaudio` is not registered in the system pkg-config path, point
`PKG_CONFIG_PATH` at its `.pc` file when running `go` or `task` commands.

## Build and check

All build and check commands are Taskfile tasks:

```bash
task check   # go vet, go fmt, go fix
task test    # task check + go test + go test -race
task build   # task setup, task check, transcribe:native, build ./bin/sluhach
```

`task build` produces `./bin/sluhach`. The binary links dynamically against
`libtranscribe.so`, `libggml*.so`, `libportaudio.so` and, until the migration is
complete, `libvosk.so`. `CGO_CFLAGS`/`CGO_LDFLAGS` point the compiler and linker
at `third_party/transcribe/include` and `third_party/transcribe/lib` (and
temporarily at the repository root for Vosk); the binary's RUNPATH includes
`$ORIGIN` and `third_party/transcribe/lib`, so it also finds libraries placed
next to it.

## Install

```bash
task build
sudo install -Dm755 bin/sluhach /usr/local/bin/sluhach
sudo cp -a third_party/transcribe/lib/lib*.so* /usr/local/lib/
sudo cp -a libvosk.so /usr/lib/
sudo ldconfig
```

## Configuration

`sluhach` reads its runtime settings from the environment:

- `XDG_SESSION_TYPE` – required desktop session type.
- `SLUHACH_MODEL_DIR` – optional models directory. Default:
  `~/.local/share/sluhach` (created on start).
- `HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY` – standard proxy variables used when
  downloading models.

Local models live in `~/.local/share/sluhach` by default. The background
service stores its private socket and log in `/tmp/sluhach-<uid>/`. No secrets
are stored in the repository; `.env.example` contains local example values and
`.env` is ignored if you source one locally.

## Basic Usage

Run `sluhach` without arguments to see the built‑in help:

```bash
sluhach --help
```

The main functionality is exposed via three top‑level commands:

- `sluhach reco` – record from the microphone and recognize speech
- `sluhach model` – manage speech recognition models
- `sluhach service` – manage the background warm-model service

---

## `reco` – record and recognize speech

The `reco` command records from the default microphone and recognizes speech
using a selected Vosk model.

By default it:

- Uses the `vosk-model-small-ru-0.22` model
- Stops recording after several seconds of silence (configurable)
- Prints the recognized text to the terminal
- Copies the recognized text to the clipboard

Aliases:

- `sluhach reco`
- `sluhach r`

### Examples

Record from the microphone, recognize speech and copy text to the clipboard:

```bash
sluhach reco
```

Use an English model:

```bash
sluhach reco -m vosk-model-en-us-0.22
```

Wait up to 8 seconds of silence before stopping recording:

```bash
sluhach reco -w 8
```

Print the recognized text only (do not copy to clipboard):

```bash
sluhach reco --no-paste
```

### Flags

- `-m, --model string` – model name to use
  - Default: `vosk-model-small-ru-0.22`
- `-w, --wait int` – seconds of silence before recording stops
  - Default: `5`
- `--no-paste` – do not copy recognized text to the clipboard

During recording, `sluhach` prints a message indicating that it is listening
and waiting for silence to stop. When recognition finishes, you will see the
recognized text in the terminal and, unless `--no-paste` is used, a message
confirming that the text was copied to the clipboard. Desktop notifications
are also shown for recording start and finish.

If the background service is running (see `sluhach service`), recognition is
performed by the service using its warm model. Without an explicit `-m` flag
the service uses the model it was configured with; `-m` switches the service to
the requested model. When the service is not running, recognition runs
in-process as usual.

---

## `service` – background warm-model service

The `service` command manages a background daemon that preloads a speech
recognition model into memory on start, so the first recognition is warm. After
30 minutes without recognition requests the model is unloaded from memory; the
next request loads it again on demand. The daemon itself keeps running until it
is stopped.

```bash
sluhach service start
sluhach service --model vosk-model-ru-0.42 start
sluhach service --idle-timeout 30m restart
sluhach service stop
```

Commands:

- `sluhach service start` – start the daemon and preload the model. If the
  service is already running, prints its PID and configured model without
  restarting it.
- `sluhach service stop` – stop the daemon and remove its private runtime
  directory.
- `sluhach service restart` – restart the daemon. Options from the previous run
  are preserved unless `--model` or `--idle-timeout` is passed explicitly.

Flags (persistent for all `service` subcommands):

- `-m, --model string` – model to preload into memory
  - Default: `vosk-model-small-ru-0.22`
- `--idle-timeout duration` – unload the model after this idle period
  - Default: `30m`

The daemon listens on a private Unix socket in `/tmp/sluhach-<uid>/` and logs
to `/tmp/sluhach-<uid>/service.log`. If the model cannot be preloaded, `start`
fails and the runtime directory is cleaned up.

---

## `model` – manage speech recognition models

The `model` command groups subcommands for working with Vosk models.

Aliases:

- `sluhach model`
- `sluhach m`

Run without subcommands to see help:

```bash
sluhach model --help
```

### `model list` – list installed models

Show models that are already downloaded and available locally.

```bash
sluhach model list
```

This inspects the local models directory and prints a table with:

- `#` – index number
- `Name` – model name
- `Path` – filesystem path to the model

### `model load` – download a model

Download and unpack a Vosk model by name into the local models directory.

```bash
sluhach model load [name]

# Examples
sluhach model load vosk-model-small-ru-0.22
sluhach model load vosk-model-en-us-0.22
```

Notes:

- The model archive is fetched from a configured base URL and extracted into
  the local models directory.
- If the model is already present, the command returns an error.

### `model remove` – remove a model

Remove a previously downloaded model from the local models directory.

```bash
sluhach model remove [name]

# Example
sluhach model remove vosk-model-small-ru-0.22
```

Only local files are deleted; no remote resources are affected.

### `model avail` – list models available for download

Show models that are available for download from the remote repository.

```bash
sluhach model avail
```

The output is a table with:

- `#` – index number
- `Lang` – language code
- `Name` – model name
- `Size` – approximate size of the model
- `Desc` – short description

Use the `Name` from this list with `sluhach model load` to download a
particular model.

---

## Deviations from AGENTS.md

- **CGO is required (`CGO_ENABLED=1`)**, so the binary is not fully static:
  it uses cgo for `portaudio`, `libtranscribe.so` and temporarily `libvosk.so`.
  `LDFLAGS` therefore does not include `-extldflags '-static'`; `-tags netgo`,
  `-trimpath`, `-w`, `-s`, `-buildid=` and the `GCFLAGS` from the template are
  kept.
- **`internal/sluhach` is the wiring package**: it assembles configuration,
  engine, model manager, background service and the CLI command tree. Business
  logic lives in `internal/*` and `pkg/*`.
- **Temporary Vosk wiring** until the migration is complete: `Taskfile.yml`
  keeps repository-root `-I`/`-L`/rpath flags for `vosk_api.h`/`libvosk.so`.
  The CGO link line uses `-l:libstdc++.so.6` instead of `-lstdc++` so local
  builds work with the runtime package alone.

## Notes

- All recognition runs locally using Vosk models; an internet connection is
  only required when downloading new models (depending on your configuration).
- Clipboard and notifications depend on the underlying OS support and may
  behave slightly differently across platforms.
