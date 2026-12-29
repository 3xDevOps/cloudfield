# Dictate a task or message
If you use the dashboard, speak in English and check the text before sending it.

## Using dictation in the dashboard

Your browser streams audio to your Cloudfield server while you speak.
The text replaces your selection. Clear the selection to keep it.

- **Local** runs on your server. If you already use local dictation,
  adding another option leaves that choice in place.
- **Hosted** requires your permission. Your server sends speech through
  the operator’s relay to Deepgram in the US. The relay checks your
  GitHub account and membership and tracks audio usage. Review
  [where the data goes](privacy.md#dictation) before recording.

Your browser saves your choice for this member and server when site storage
is available. You can review or reset it in dictation options. The dashboard asks again before
using a different hosted provider or accepting changed terms. If you
choose **Local** or reset your choice while the dashboard can’t identify
the server, you’ll need to approve hosted dictation again for the same
signed-in account at that address.

If the browser can’t confirm a **Local** choice or a reset, it warns you
that the change applies only in this tab. Saving a choice for this member
and server in another tab can replace it. An earlier choice may return
after you reload. Check **Dictation options** before recording. If the
server was unidentified when you saw the warning, check each server at
that address. Saving a choice for one server applies only to that server.

If the browser can’t confirm a **Hosted** choice, the dashboard leaves
the microphone off. Check your current choice before trying again.

1. On your computer, open **New session** over HTTPS or localhost.
   Look for **Dictate** in the task box. If it's missing, update the
   dashboard or ask the administrator about [local dictation](#install).
2. Tap **Dictate**, grant microphone access and speak. Check that the
   timer and level meter respond. Words after your last pause can change.
3. Tap again to stop. Recording stops automatically at two minutes.
   Check the text at your cursor. Edit it before choosing **Launch**.

You can also hold and release the microphone beside **Send** in a session
or the Assistant. Dictation never sends by itself. To discard a recording,
choose **Cancel dictation** or press Escape in the box.
Canceling can’t recall audio already processed.

In a session, hosted live words stay in the active box until you stop
or the recording is interrupted. Only the words you keep can then be
shared, according to your draft settings. Tentative and canceled words
stay out.

If the message box closes before hosted dictation finishes, you lose
the preview, including confirmed words. This happens when you leave
a session, close the Assistant or a request replaces the message box
while it waits for your answer. Clicking outside the box keeps the
preview. If you leave the session during local dictation, the composer
restores the original text and selection.

In the task box, confirmed words are saved as you speak. An interruption
keeps those words and drops the tentative ones. Canceling restores the
original task. Check the text before starting another recording.

## Server requirements

Hosted dictation needs a current GitHub sign-in and approved membership.
You don’t need to install an engine or supply a speech service key.

The requirements and install commands below are for **local dictation**.
Administrators need Linux amd64 or arm64 for CPU transcription.
Keep at least 2 GiB in `MemAvailable` for startup. Plan for this much
free space during installation, plus room for any existing installation.

| Engine | Archive downloads | Free space in the data directory | Extra space for the image |
| --- | ---: | ---: | ---: |
| CPU | About 510 MB | 1.2 GB | About 100 MB |
| NVIDIA GPU on amd64 with Docker | About 1.51 GB | 3.1 GB | Several GB for CUDA |

## Install

**Before installing on CPU**, check the [model download issue](https://github.com/cloudfield-ai/cloudfield/issues/2284).
The published archive changed. A fresh install stops at `size mismatch`
until the download matches the installer. Keep a working installation.

Installation enables transcription for members with view access.
It downloads the engine and model. On the server, run

```sh
sudo cloudfield-server dictation install
sudo cloudfield-server dictation status
```

Look for `Dictation installed` or `Dictation is already installed`,
then `installed in` with the model, runtime, `cpu` and image.
Reload the dashboard and dictate a test phrase. The first recording
starts the engine and can take longer. No server restart is needed.

## Uninstall

Removal disables only local dictation. It deletes the manifest first
and clears the installation directory except `install.lock`. Docker keeps
the image. On the server, run

```sh
sudo cloudfield-server dictation remove
```

Check for `removed the install in` and the expected directory.

## Installation files

| Choice | Effect |
| --- | --- |
| `--config`, `--data-dir` | Use the same values as the service for install, status and removal. Default location is `/var/lib/cloudfield/dictation`. |
| Reinstall | Cloudfield checks archive sizes and SHA-256 before extraction. It switches `install.json` to the new `files-<n>/` only after preparation succeeds. The next clip uses the new engine. The same selection skips installation. Updates are manual. |
| NVIDIA GPU | Docker on linux/amd64 only. Install the NVIDIA Container Toolkit for CUDA 12 and cuDNN 9. This exposes **all GPUs** to the engine. Run `sudo cloudfield-server dictation install --gpu` on the server. Check status for `cuda`. |

| File | SHA-256 required by the installer | Used for |
| --- | --- | --- |
| [sherpa-onnx-v2.0.1-linux-x64-shared-no-tts.tar.bz2](https://github.com/k2-fsa/sherpa-onnx/releases/download/v2.0.1/sherpa-onnx-v2.0.1-linux-x64-shared-no-tts.tar.bz2) | `b3b095f619059d54914027ff38f8a0a132ea3bbc5df32a212a9743a8bd1467b2` | Engine, amd64 CPU |
| [sherpa-onnx-v2.0.1-linux-aarch64-shared-cpu.tar.bz2](https://github.com/k2-fsa/sherpa-onnx/releases/download/v2.0.1/sherpa-onnx-v2.0.1-linux-aarch64-shared-cpu.tar.bz2) | `a8fc9fb3940d1aa3f83136767742b05068f00253f560d53c4f5aeb75ab4cb350` | Engine, arm64 CPU |
| [sherpa-onnx-v2.0.1-cuda-12.x-cudnn-9.x-onnxruntime1.28.2-linux-x64-gpu.tar.bz2](https://github.com/k2-fsa/sherpa-onnx/releases/download/v2.0.1/sherpa-onnx-v2.0.1-cuda-12.x-cudnn-9.x-onnxruntime1.28.2-linux-x64-gpu.tar.bz2) | `2aa541a65c1e7d921a053283419b70b30c1f6ae0a0f52f64b947ebe88c5f2a77` | Engine, amd64 GPU |
| [sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8.tar.bz2](https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8.tar.bz2) | `6fc4426b54aa549a0019b8a75b8dea59164e71790a37ac56a045ad57f915f714` | Model, CPU |
| [sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-fp16.tar.bz2](https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-fp16.tar.bz2) | `37f67a1a6c942dae27d345ee395fbd19e25ee48996faf70fca25779026054cf0` | Model, GPU |
| `debian:bookworm-slim@sha256:99c0b25c46d0214d5a2091092e7908907dcaecd6a962cde0ac700acee222b6f3` | the digest in the reference | Image, CPU |
| `nvidia/cuda:12.9.1-cudnn-runtime-ubuntu24.04@sha256:d02c4310b6d57ca0b16cd80298bdb33a74187baafe2eccd8a6a16180ddc90802` | the digest in the reference | Image, GPU |

## The engine container

The speech engine has no authentication. Keep it offline. Cloudfield
uses `<data-dir>/dictation/sock/engine.sock` and never needs a public port.

| Runtime | Isolation and lifecycle |
| --- | --- |
| Both | Read-only runtime and model, non-root user (65534 for a root server), 256 processes, 2.5 GiB without swap. One decode at a time at nice 10 with a quarter of the CPUs, bounded to 1–4 threads. The engine stops after ten idle minutes or server shutdown. Startup clears leftovers for this installation. |
| Docker | Install pulls the pinned image. `cloudfield-dictation-<owner>` uses a hash of the directory. Find the container by its label `cloudfield.dictation=<owner>`. No network, read-only root, all capabilities dropped, no new privileges. Socket mode 0600 in a 0700 directory. |
| Virtual machine | First use builds the disk from the image. The VM has no network device. The server relays the socket through the guest helper. No GPU. |

## Privacy

With **Deepgram**, Cloudfield sends audio through the operator’s
dictation relay for US processing. It uses a fixed list of public terms,
not names from your projects. Don’t dictate secrets. See
[what the relay receives](privacy.md#dictation).

With **local dictation**, Cloudfield keeps audio and live results in
memory, outside server logs and audit bodies. A clip ends with its
request. Live data expires on stop, cancellation, replacement, server
shutdown or 30 seconds without calls. The engine logs to `/dev/null`.
Docker logging is off. The server retains the last 4 KiB of engine
output in memory for diagnostics. Sending the text makes it part of
your task or message. See [privacy](privacy.md#dictation).

## How a clip is transcribed

Approved members can use the [gateway](local-gateway.md). Connectors
and the Assistant cannot call these methods. Check `server.info` for
`dictation` and `dictation.live`. The `dictation.local` feature indicates
an installed local engine. Servers predating the provider flags offer
only local transcription.

For local dictation, omit `provider` or send `local`. Omit `terms_version`.

For hosted dictation, first read current gateway capabilities and fresh
`server.info` on the same connection. A local gateway must also report
`dictation_binding` as true. A direct gateway (`gateway=server`) needs
matching server information and capabilities. Skip hosted dictation for
unknown gateways, incomplete information or a missing `dictation_server_id`.

Check for `dictation.deepgram.versioned` in `server.info.features` and
integer `dictation_terms_version` 2. Before requesting microphone access,
show the matching disclosure and get explicit acceptance for the selected
server and member unless they already accepted that version for this pair.

Send all four fields on every hosted clip, stream opening, chunk, final
and Cancel request.

- Set `provider` to `deepgram`.
- Send the accepted `terms_version` as the integer 2.
- Copy `server.info.dictation_server_id` exactly into `expected_server_id`.
- Copy `member.id` exactly into `expected_member_id`.

These IDs do not authorize requests. Withhold audio and text during a
switch or incomplete refresh. Never replay hosted audio. If an early
Cancel is refused and the same opening later succeeds, you may send
one more Cancel with no audio.

Supply a fresh `session` for a hosted clip, with the same format
as a stream. Don’t include hints. Neither method switches providers on
failure or sends audio to Deepgram without an explicit request.

| POST method | Request and response |
| --- | --- |
| `/api/v1/dictation.transcribe` | `audio_base64` holds RIFF WAV, mono 16 kHz little-endian PCM16, up to 120 seconds. HTTP body limit 6 MiB. Read `text` (empty for silence). |
| Local queue | One active clip and four waiting up to one minute. One per member including queued clips. Processing timeout three minutes. |
| Optional local `hints` | Up to 200 names of 1–80 bytes. The dashboard supplies workspace, repository and session names. One to four words match only by identical letters and digits after case folding and joining. |

## How live dictation works

| POST `/api/v1/dictation.stream` | Value |
| --- | --- |
| `session` | 8–64 ASCII letters, digits, underscores or hyphens. Locally: one stream per member, 16 total. Starting another replaces yours. |
| `seq` | Start at 0 with optional local hints. Increment by one. Only a local stream may retry the latest sequence while open. |
| `audio_base64` | New samples only, same PCM format without WAV header. Maximum 44,000 decoded bytes per call and 120 seconds total. |
| Flags | `more` indicates more samples will follow. `final` finishes transcription and ends. `cancel` discards. Only local dictation retries a failed stream as a clip. |
| Output | Keep `committed` and replace `tentative` as speech continues. |

## Errors

| Error or prefix | Recovery |
| --- | --- |
| `Your browser couldn't confirm your dictation choice.` | Allow site storage and check that it has space. Check the account, server and current choice before confirming again. |
| `Your browser couldn’t confirm the save.` | Allow site storage and free space if needed. Open **Dictation options**. To retry Local, select **Local server** if both options appear, then press **Save choice**. To retry a reset, press **Reset now**. If the warning persists, save your work, update the dashboard and reload. Check your choice before recording. |
| `Check the selected server and account before dictating.` | Reload the dashboard and check the server and account. Choose hosted dictation again if asked. |
| `Microphone: NotAllowedError` | Allow microphone access on HTTPS or localhost. |
| `dictation is not installed` | Install it in the service's data directory. |
| `size mismatch` or `checksum mismatch for` | Check the download against the table above. Keep verification enabled. Retry when the archive and installer match. |
| `another dictation install or remove holds` | Wait for the lock holder to finish. |
| `not enough memory for dictation` | Free memory and retry. |
| `start the dictation engine:` or `the dictation engine exited with status` | Check the runtime error and last output lines. For missing CUDA support, reinstall without `--gpu`. |
| `the dictation engine was killed: out of memory (limit 2.5 GiB)` | Check the installed runtime and report repeated failures. |
| `dictation is busy:` | Wait for the previous request or another speaker to finish. |
| `dictation session <id> has ended` | Start a fresh stream. |
| `audio is not a RIFF WAVE file`, `seq 5 is out of order`, `hints has 201 entries` | Correct the format, sequence or hint count above. |

## Licences

The installer downloads [NVIDIA Parakeet TDT 0.6B v2](https://huggingface.co/nvidia/parakeet-tdt-0.6b-v2)
([CC BY 4.0](https://creativecommons.org/licenses/by/4.0/)) and
[sherpa-onnx](https://github.com/k2-fsa/sherpa-onnx/blob/master/LICENSE)
(Apache 2.0, with ONNX Runtime under MIT).
