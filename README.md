# relay-media-workers

Container images and Argo WorkflowTemplates for Relay's heavy media steps: probe, encode, transcribe (faster-whisper), and package.

Part of **Relay**, a cloud-agnostic podcast network platform built as a portfolio project.
The build is driven by a prompt series; see the prompt index (`prompts/00-INDEX.md` in the planning
workspace) and the architecture decisions in
[relay-contracts/adr](https://github.com/gracefulinfra/relay-contracts/tree/main/adr).

## Status

**P1-06** adds `relay-media-audio`, the audio pipeline worker: probe and validate, loudness analysis, MP3 and
M4A encoding, waveform, and checksummed packaging. See [docs/audio.md](docs/audio.md). Transcription (Python,
faster-whisper) arrives with P1-07.

## Quickstart

Prerequisites: Docker, Go, and `make`; `make test` also needs `ffmpeg` and `ffprobe` (see
[relay-contracts/docs/version-matrix.md](https://github.com/gracefulinfra/relay-contracts/blob/main/docs/version-matrix.md)).

```bash
git clone https://github.com/gracefulinfra/relay-media-workers.git
cd relay-media-workers
make test-image
make image
```

| Target | What it does |
| --- | --- |
| `make test` | `go test -race ./...` with the ffmpeg on your PATH |
| `make test-image` | The same tests in Docker against the shipped ffmpeg |
| `make lint` | `golangci-lint run` with `gosec`, `errorlint`, `revive` |
| `make vuln` | `govulncheck ./...` |
| `make build` | Builds the binary into `bin/` |
| `make image` | Builds `relay-media-audio` for your platform |

## CI

`.github/workflows/ci.yml` runs `lint`, `test`, and `vuln` on every PR and push. The `image` job builds
`linux/amd64` and `linux/arm64` images on PRs without pushing. On `main` it pushes
`ghcr.io/gracefulinfra/relay-media-audio:<git-sha>`, signs the image with cosign keyless, and attaches a syft SPDX SBOM
as a signed attestation. See
[relay-contracts/docs/ci.md](https://github.com/gracefulinfra/relay-contracts/blob/main/docs/ci.md)
for how to verify it.
