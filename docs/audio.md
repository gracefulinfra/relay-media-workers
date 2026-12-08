# relay-media-audio

One subcommand per workflow step. Each reads from and writes to S3 by key and prints a JSON result
(`--result-file` writes it too). The WorkflowTemplates that call them live in
[relay-infra](https://github.com/gracefulinfra/relay-infra).

| Command | Does | Result |
| --- | --- | --- |
| `probe` | Downloads the master, checks its size and SHA-256, reads the headers, decodes every frame | format, codec, duration, sample rate, channels, bitrate |
| `loudness` | EBU R128 first pass (-16 LUFS stereo, -19 mono) | measurement and target |
| `encode --name mp3\|m4a` | MP3 128 kbps CBR or AAC 96 kbps M4A, 44.1 kHz; `--normalize` applies the second pass | key, bytes, SHA-256, MIME, duration |
| `waveform` | Up to 1800 peaks (0-100) as JSON | key, bytes, SHA-256 |
| `package` | HEADs every requested output: length, Content-Type, Cache-Control | inventory and per-file facts |
| `report` | Signs and posts the job callback (relay-api `docs/jobs.md`) | |

`encode` and `waveform` do nothing (`{}`) when `--outputs` does not ask for their name. Every write sets
`Cache-Control: public, max-age=31536000, immutable`.

## Exit codes

| Code | Meaning | Workflow |
| --- | --- | --- |
| 0 | done | |
| 1 | the step failed (storage, tool, changed master) | retried |
| 3 | the input is not usable audio; the reason has already been reported to the job | not retried |

`report` always exits 0, so an undelivered callback never fails a workflow.

Rejected: unreadable files, any decoder error, zero or unknown duration, sample rates outside 8-192 kHz, more
than 8 channels, codecs other than MP3, PCM, FLAC, AAC and Opus, and real video streams (cover art is fine).

## Environment

`RELAY_S3_ENDPOINT`, `RELAY_S3_ACCESS_KEY_ID`, `RELAY_S3_SECRET_ACCESS_KEY`, `RELAY_S3_BUCKET`
(`relay-media`), `RELAY_S3_REGION`, `RELAY_S3_PATH_STYLE`; `RELAY_CALLBACK_URL`, `RELAY_CALLBACK_KEY`,
`RELAY_CALLBACK_EXPIRES`, `RELAY_JOB_ATTEMPT`, `RELAY_JOB_ID`.

ffmpeg is restricted to the `file` and `pipe` protocols and is built without networking, so a crafted input
cannot make a worker fetch anything.

## Test fixtures

`internal/audio/testdata` holds short generated tones, a speech clip made with macOS `say`, and two damaged
files. Regenerate the golden values with `go test ./internal/audio -run Golden -update`.
