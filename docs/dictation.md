# Dictation

Dictation lets you speak a task or message instead of typing it. The dashboard
sends your speech to your server while you speak, and the server turns it into
text with a speech-to-text engine running on the server itself and returns the
text to the box you were typing in. No audio or text goes to a third party.

Dictation is off until an administrator installs it on the server. Once it is
installed, `server.info` lists the `dictation` and `dictation.live` features
and the dashboard shows a microphone button from its next page load. The server needs no restart.

The engine is NVIDIA's Parakeet TDT 0.6B v2 model, English only, run by
[sherpa-onnx](https://github.com/k2-fsa/sherpa-onnx)'s
`sherpa-onnx-offline-websocket-server` in a Docker container the server
starts on the first clip.

## Using dictation in the dashboard

With dictation installed, a microphone button sits next to **Send** in a
session's message box and in the assistant's, and in the corner of the **New
session** task box. Tap it, speak, and tap it again; or hold it while you speak
and let go. The browser asks for the microphone on the first press. While it
records, the button turns red and shows a level meter and the elapsed time.
Escape, or the **Cancel dictation** button (×) beside it, discards the
recording, and recording stops by itself at 2 minutes.
Words appear about once a second while you speak; the words since your last
pause may still change until the next one, and the rest arrive within about a
second of stopping.

The text goes where your cursor was when you started, replacing any selected
text, and is never sent on its own: read it, edit it, then press **Send**. A
failure shows in a notice above the message box, or below the **New session** task box, as the browser or server reported it, such as
`Microphone: NotAllowedError: Permission denied` when microphone access is
blocked, or the server's `run: sudo cloudfield-server dictation install` when
dictation is not installed. Browsers offer the microphone only on `https` pages
and on `localhost`, so a dashboard opened over plain `http` from another
machine has no microphone.

## Server requirements

| | CPU (default) | GPU (`--gpu`) |
| --- | --- | --- |
| Platform | linux/amd64 or linux/arm64 | linux/amd64 with an NVIDIA GPU and the [NVIDIA Container Toolkit](https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/install-guide.html) |
| Disk | 690 MB in the data directory, 1.2 GB free while installing, and a Debian image of about 100 MB | 1.9 GB in the data directory, 3.1 GB free while installing, and the `nvidia/cuda` CUDA 12 and cuDNN 9 runtime image, several GB |
| Memory | about 0.8 GB while the engine runs and about 1 GB while it decodes, however long the clip and however many people dictate | not measured |
| CPU | one decode at a time on `nproc / 4` cores (1 to 4), at nice 10; about 0.1 CPU-second per second of a recorded clip, and about 0.45 CPU-second per second of live speech, so half a core per person speaking | the engine runs with `--provider=cuda` |

The engine starts only while the host's `MemAvailable` in `/proc/meminfo` is
at least 2 GiB, and its container is capped at 2.5 GiB of memory with no swap.

The project has not yet run `--gpu` on GPU hardware.

## Install

On the server, choose one installer. For the CPU version, run

```sh
sudo cloudfield-server dictation install
```

For a supported NVIDIA GPU on a Docker server, use this command instead.

```sh
sudo cloudfield-server dictation install --gpu
```

Check which model and runtime are installed.

```sh
sudo cloudfield-server dictation status
```

Reload the dashboard and look for the microphone beside **Send**.
The installer, status check and removal command accept `--data-dir` and
`--config` like `serve`.

`install` downloads the two pinned tarballs below
over HTTPS, checks each one's size and SHA-256
before reading it, and keeps only the files the engine runs, in a new
`files-<n>/` directory (`runtime/bin/`, `runtime/lib/` and `model/`) below
`<data-dir>/dictation/` (default `/var/lib/aether/dictation`). It then pulls
the engine's image, pinned by digest, so the first clip does not wait for a
pull. Writing `install.json`, which names the `files-<n>/` directory, publishes
the install; only then is the previous one deleted, so an install that fails
or is interrupted leaves the earlier one working. A running engine is replaced
on the next clip after a new install. Running `install` again with the same
choice does nothing. On amd64 without `--gpu`, it suggests `--gpu` when
`nvidia-smi -L` succeeds.

The server never installs or updates dictation on its own.

## Uninstall

To remove dictation from this server, run

```sh
sudo cloudfield-server dictation remove
```

`remove` deletes `install.json` first, then everything in the directory but `install.lock`.
`install` and `remove` hold that lock while they run, so a second one started
meanwhile fails at once and names it. The image stays in Docker until you
remove it.

## Installation files

| File | SHA-256 | Used for |
| --- | --- | --- |
| [sherpa-onnx-v2.0.1-linux-x64-shared-no-tts.tar.bz2](https://github.com/k2-fsa/sherpa-onnx/releases/download/v2.0.1/sherpa-onnx-v2.0.1-linux-x64-shared-no-tts.tar.bz2) | `b3b095f619059d54914027ff38f8a0a132ea3bbc5df32a212a9743a8bd1467b2` | Engine, amd64 CPU |
| [sherpa-onnx-v2.0.1-linux-aarch64-shared-cpu.tar.bz2](https://github.com/k2-fsa/sherpa-onnx/releases/download/v2.0.1/sherpa-onnx-v2.0.1-linux-aarch64-shared-cpu.tar.bz2) | `a8fc9fb3940d1aa3f83136767742b05068f00253f560d53c4f5aeb75ab4cb350` | Engine, arm64 CPU |
| [sherpa-onnx-v2.0.1-cuda-12.x-cudnn-9.x-onnxruntime1.28.2-linux-x64-gpu.tar.bz2](https://github.com/k2-fsa/sherpa-onnx/releases/download/v2.0.1/sherpa-onnx-v2.0.1-cuda-12.x-cudnn-9.x-onnxruntime1.28.2-linux-x64-gpu.tar.bz2) | `2aa541a65c1e7d921a053283419b70b30c1f6ae0a0f52f64b947ebe88c5f2a77` | Engine, amd64 GPU |
| [sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8.tar.bz2](https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8.tar.bz2) | `6fc4426b54aa549a0019b8a75b8dea59164e71790a37ac56a045ad57f915f714` | Model, CPU |
| [sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-fp16.tar.bz2](https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-fp16.tar.bz2) | `37f67a1a6c942dae27d345ee395fbd19e25ee48996faf70fca25779026054cf0` | Model, GPU |
| `debian:bookworm-slim@sha256:99c0b25c46d0214d5a2091092e7908907dcaecd6a962cde0ac700acee222b6f3` | the digest in the reference | Image, CPU |
| `nvidia/cuda:12.9.1-cudnn-runtime-ubuntu24.04@sha256:d02c4310b6d57ca0b16cd80298bdb33a74187baafe2eccd8a6a16180ddc90802` | the digest in the reference | Image, GPU |

## The engine container

The first clip starts one container, `cloudfield-dictation-<owner>`
(`aether-dictation-<owner>` when an earlier release started it), labelled
`aether.managed=true` and `aether.dictation=<owner>`, where `<owner>` is a
short hash of the dictation directory, so two servers on one Docker daemon
never touch each other's engine. It is removed after 10 minutes without a
clip, when the server stops, and when the same server, restarted, finds one
left over; a clip after the engine died starts a new one. Loading
the model takes a few seconds, so the first clip after a pause is slower; a
live dictation starts the engine on its first call, so the model loads while
you speak. A request that ends while the model loads, or while its clip is
transcribed, leaves the engine running for the next clip.

The engine listens on every interface and has no authentication, so its
container has no network (`--network none`): its port exists only on the
container's own loopback. The container's entrypoint is the `aether-server`
binary, mounted read-only, which starts the engine and relays the Unix socket
`<data-dir>/dictation/sock/engine.sock` (mode `0600`, in a `0700` directory)
to it; the server talks only to that socket. The container also has a
read-only root, every capability dropped, `no-new-privileges`, at most 256
processes, the engine and model mounted read-only, and runs as uid 65534
(`nobody`), or as the server's own uid when the server is not root. `--gpu`
adds every GPU to it.

With `session-runtime vm` ([Sessions in virtual
machines](environments.md#sessions-in-virtual-machines)), the engine runs in
a VM with no network device instead, in the systemd unit
`aether-vm-dictation-<owner>.service`, with the same user, mounts and process
limit, the memory cap, and no swap. Its socket stays inside the VM, on a directory its user
owns; the server listens on `<data-dir>/dictation/sock/engine.sock` itself
once the engine accepts, and relays each connection through the VM's helper.
`cfd-server dictation install` then pulls nothing into Docker: the first
clip builds the VM disk from the engine's image. `--gpu` is refused, since
the VM has no GPU. A server switched to `vm` removes an engine container
Docker still has at its start.

## How a clip is transcribed

The dashboard calls `dictation.transcribe` (`POST /api/v1/dictation.transcribe`
through either [dashboard gateway](local-gateway.md)) with
`{"audio_base64": "<WAV>", "hints": [...]}` and gets `{"text": "..."}`, empty
when the clip has no speech. Any approved member may call it; pending members,
[connectors](connectors.md) and the [assistant](assistant.md) cannot.

The server decodes a clip in pieces of under 10 s, so the engine's memory
stays near 1 GB however long the clip is: while 10 s or more are left, it cuts
at the quietest 0.3 s between 2 s and 9.67 s in. Each piece is padded,
capitalized and joined as in [live dictation](#how-live-dictation-works).

Limits:

- Audio is a RIFF WAV of 16-bit little-endian PCM, mono, 16000 Hz, at most
  120 s (3,840,000 bytes of samples). The dashboard resamples before upload.
  The HTTP body cap for this method is 6 MiB.
- The server transcribes one clip at a time. Four more may wait, each for at
  most 1 minute; each member has at most one transcribing or waiting. A clip has 3 minutes once its turn
  comes, and `cfd gui` waits 4 minutes for the answer.
- `hints` holds at most 200 names, each 1 to 80 bytes: the dashboard sends
  workspace, repository and session names. After transcription, a run of one to
  four words is respelled as a hint only when its letters and digits,
  lowercased and joined, equal the hint's exactly: "sync d" becomes `syncd`,
  "login mounts" becomes `loginMounts`, "api server" becomes `api-server`.
  Nothing approximate is replaced.

## How live dictation works

The dashboard calls `dictation.stream` (`POST /api/v1/dictation.stream`) about
once a second while you speak, with the same callers allowed as
`dictation.transcribe`:

```json
{"session": "<id>", "seq": 0, "audio_base64": "<PCM>", "hints": ["..."]}
```

- `session` is 8 to 64 characters of `A-Z`, `a-z`, `0-9`, `_` and `-`,
  chosen by the dashboard for one dictation. `seq` 0 opens it, starts the
  engine if it is not running and waits until it is ready; each later call
  carries the previous `seq` plus 1. A repeat of the last `seq` gets the same
  answer and its audio is not added twice, so `cfd gui` may resend a call.
  A repeat that arrives after a `final` or `cancel` ended the dictation is
  answered `has ended`; after a `final` the dashboard then transcribes the
  whole recording with `dictation.transcribe`.
- `audio_base64` is raw PCM, 16-bit little-endian, mono, 16000 Hz, with no WAV
  header: the samples after those already sent, at most 44,000 bytes (1.375 s)
  per call. `hints` are read at `seq` 0 only.
- `"more": true` only stores the audio and answers with the text already
  there. `"final": true` decodes what is left and ends the dictation.
  `"cancel": true` ends it with no text.

The answer is `{"committed": "...", "tentative": "..."}`. `committed` is the
whole text so far that will not change; `tentative` is the text since the last
cut and may change in the next answer. The server cuts a dictation's audio
into pieces at pauses: once the open piece is 4 s long, it looks for the
quietest 0.3 s from 2 s in, and cuts there when it is quieter than 0.15 of the
median loudness, or anyway once the piece reaches 10 s. A closed piece is
decoded once and joins `committed`; the open piece is decoded again on each
call. A piece under 3 s is padded to 3 s with silence first: alone, a pause
that short makes the engine write a word nobody said, such as "Okay."; a piece
under 0.25 s is not decoded. A piece that follows a full stop, question mark
or exclamation mark starts with a capital letter: the engine ends most pieces
with a full stop, yet starts one it hears as the middle of a sentence in lower
case. The first call and each call that decodes wait for the same
one-at-a-time slot as `dictation.transcribe`, without its queue limit, so the
engine is checked and restarted only while nothing decodes on it.

Limits: a dictation holds at most 120 s of audio; a member has one dictation
at a time, and a new one replaces the old; at most 16 dictations exist at
once; a dictation with no call for 30 s is dropped.

## Adding a speech backend

`internal/dictation` reaches speech-to-text only through the `Backend`
interface in `service.go`: `Available`, `Transcribe` for a finished clip,
`Open` for a live dictation, which returns a `Live` (`Add`, `Text`, `Finish`,
`Drop`), and `Close`. The local engine is `NewLocal` in `local.go`, and
`internal/server/svc_dictation.go` is the one place that picks it. What
`Service` does above the interface (request checks, sessions, sequence
numbers, the session cap and expiry) stays the same for another backend.

## Errors

| Code | Message starts with | Meaning |
| --- | --- | --- |
| `-32602` | `audio is 48000 Hz; dictation needs 16000 Hz mono PCM16 WAV`, `audio is 130.0 s; ...`, `audio is not a RIFF WAVE file`, `hints has 201 entries` | The request is wrong; the message names the problem. |
| `-32602` | `seq 5 is out of order: dictation session <id> expects seq 4`, `audio would make the dictation 121.0 s long; dictation takes at most 120 s`, `audio_base64 is 58672 bytes; 44000 bytes of audio, the most one call carries, is 58668 in base64` | A live dictation call is wrong; the message names the problem. |
| `-32000` | `dictation session <id> has ended, or the server restarted; start dictating again` | The dictation was finished, cancelled, replaced by a newer one, or idle for 30 s, or the server restarted. |
| `-32004` | `dictation is busy: 16 people are dictating; try again` | Wait for someone to finish. |
| `-32004` | `dictation is not installed: /var/lib/aether/dictation/install.json is missing; run: sudo cloudfield-server dictation install` | Install it. |
| `-32004` | `not enough memory for dictation: the engine needs 2.0 GiB available and MemAvailable is 1.3 GiB` | Free memory, for example by closing sessions, and try again. |
| `-32004` | `start the dictation engine: runtime: ...` | Docker refused the container; the message carries Docker's error. For `--gpu` without the NVIDIA Container Toolkit, Docker reports that it cannot select a device driver with the `gpu` capability. |
| `-32004` | `the dictation engine exited with status N: ...` | The engine failed; the message ends with the last 3 lines of its output. A missing CUDA library shows here. |
| `-32004` | `the dictation engine was killed: out of memory (limit 2.5 GiB)` | The container hit its memory cap. |
| `-32004` | `server is busy: 2 large requests are in progress; try again` or `server is busy: you already have a large request in progress; try again` | Through `cloudfield gui`, a clip over 64 KiB (about 1.5 s of speech) needs one of the two server slots for large requests, one per member, which terminal images and attached files use too; the clip gives its slot back once the server has read it. Try again when one ends. |
| `-32004` | `dictation is busy: 4 requests queued; try again`, `dictation is busy: waited 1m0s and N requests are still queued; try again` or `dictation is busy: you already have a dictation transcribing or queued` | Wait for the queue. |

## Privacy

A clip exists only in the server's memory while its request runs. A live
dictation's audio and text stay in the server's memory for the length of the
dictation, at most 120 s of audio, and are dropped when you stop or cancel, 30 s
after the browser stops calling, and when the server stops. The server
never writes audio to disk, logs it, records it in audit entries (which keep only
ids) or puts it in an error message. The engine runs with
`--log-file=/dev/null` and its container with Docker's `none` log driver: the
server keeps only the engine's last 4 KiB of output in memory, for the error
it reports if the engine fails. The server does not
keep the transcript either; it goes back to your browser, and from there
wherever you put it, such as a task. See [privacy.md](privacy.md#dictation).

## Licences

`cloudfield-server` does not bundle the engine or the model; `install` downloads
them from the sherpa-onnx releases above.

- The model is [NVIDIA Parakeet TDT 0.6B v2](https://huggingface.co/nvidia/parakeet-tdt-0.6b-v2)
  by NVIDIA, under [CC-BY-4.0](https://creativecommons.org/licenses/by/4.0/),
  in the ONNX export sherpa-onnx publishes.
- sherpa-onnx is under the [Apache-2.0](https://github.com/k2-fsa/sherpa-onnx/blob/master/LICENSE)
  licence. Its runtime tarballs include ONNX Runtime, under the MIT licence.
