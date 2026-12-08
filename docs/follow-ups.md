# Follow-ups

Out-of-scope work noticed while implementing a slice. Add an entry instead of doing the work.
Format: `- [ ] (<prompt that found it>) <what> — <why it matters>`.

- [ ] (P0-01) Add the Python (faster-whisper) toolchain to CI (ruff, pytest, pip-audit). The ffmpeg image is done (P1-06). Owner: P1-07.
- [ ] (P0-01) Run actionlint (with shellcheck) in CI. It currently runs only locally. Candidate: a shared reusable workflow. Owner: P1-19 or earlier.
- [ ] (P1-06) Video masters are rejected by the probe with a clear reason. Upload accepts video types, so Phase 2 must add the video path before the admin app offers it.
- [ ] (P1-06) The `ffmpeg` and LAME pins are manual: Renovate does not see them. Check ffmpeg.org security releases when bumping, and re-verify the signature.
- [ ] (P1-06) Every step downloads the master again. If large masters make that slow, share a volume between the steps of one workflow.
