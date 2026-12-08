# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183
# relay-media-audio: a static Go CLI and a minimal static ffmpeg on distroless. Base images are pinned by
# digest (Renovate keeps them current); the ffmpeg and LAME sources are pinned by SHA-256.

FROM alpine:3.25@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc AS ffmpeg
RUN apk add --no-cache build-base nasm pkgconf
# Release tarball from ffmpeg.org; its signature was checked against the FFmpeg release key
# FCF986EA15E6E293A5644F10B4322F04D67658D8 when this pin was written.
ADD --checksum=sha256:1a4d394ae63d190a526cd052eb4415c156b5c5e2df37efab41a7de0b8fde2433 \
    https://ffmpeg.org/releases/ffmpeg-9.1.tar.xz /src/ffmpeg.tar.xz
ADD --checksum=sha256:ddfe36cab873794038ae2c1210557ad34857a4b6bdc515785d1da9e175b1da1e \
    https://downloads.sourceforge.net/project/lame/lame/3.100/lame-3.100.tar.gz /src/lame.tar.gz
WORKDIR /src
RUN tar -xf lame.tar.gz && cd lame-3.100 \
    && ./configure --prefix=/opt/lame --enable-static --disable-shared --disable-frontend --build="$(cc -dumpmachine)" \
    && make -j"$(nproc)" && make install
# Only what the pipeline reads and writes (LGPL; no network protocols, no video codecs).
RUN tar -xf ffmpeg.tar.xz && cd ffmpeg-9.1 && ./configure \
      --prefix=/opt/ffmpeg --pkg-config-flags=--static \
      --extra-cflags=-I/opt/lame/include --extra-ldflags="-L/opt/lame/lib -static" --extra-libs=-lm \
      --disable-everything --disable-autodetect --disable-doc --disable-debug --disable-network --disable-ffplay \
      --enable-libmp3lame \
      --enable-protocol=file,pipe \
      --enable-demuxer=mp3,wav,flac,mov,ogg,aac,matroska,pcm_s16le \
      --enable-muxer=mp3,ipod,mp4,wav,flac,null,pcm_s16le,ogg,opus \
      --enable-parser=mpegaudio,aac,flac,opus,vorbis \
      --enable-decoder=mp3,mp3float,flac,aac,opus,vorbis,mjpeg,png,pcm_u8,pcm_s16le,pcm_s16be,pcm_s24le,pcm_s24be,pcm_s32le,pcm_s32be,pcm_f32le,pcm_f64le,pcm_alaw,pcm_mulaw \
      --enable-encoder=libmp3lame,aac,pcm_s16le,flac \
      --enable-bsf=aac_adtstoasc \
      --enable-filter=loudnorm,aformat,aresample,anull,sine,volume \
      --enable-indev=lavfi \
    && make -j"$(nproc)" && make install

FROM --platform=$BUILDPLATFORM golang:1.27.5-trixie@sha256:37686fa81fa4501a1e0256f921bdf0a0bb0a6792a177a3f48800dad698666a3c AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS TARGETARCH VERSION=dev COMMIT=unknown
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
      -ldflags "-s -w -X github.com/gracefulinfra/relay-media-workers/internal/buildinfo.Version=$VERSION -X github.com/gracefulinfra/relay-media-workers/internal/buildinfo.Commit=$COMMIT" \
      -o /out/relay-media-audio ./cmd/relay-media-audio

# `docker build --target test .` runs the tests against the ffmpeg that ships.
FROM golang:1.27.5-trixie@sha256:37686fa81fa4501a1e0256f921bdf0a0bb0a6792a177a3f48800dad698666a3c AS test
COPY --from=ffmpeg /opt/ffmpeg/bin/ffmpeg /opt/ffmpeg/bin/ffprobe /usr/local/bin/
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go test -race -count=1 ./...

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=ffmpeg /opt/ffmpeg/bin/ffmpeg /opt/ffmpeg/bin/ffprobe /usr/local/bin/
COPY --from=build /out/relay-media-audio /usr/local/bin/relay-media-audio
ENV PATH=/usr/local/bin
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/relay-media-audio"]
