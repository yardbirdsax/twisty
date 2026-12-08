FROM --platform=$BUILDPLATFORM golang:1.26 AS build
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# No -ldflags API key: the macOS Keychain key used by `make build` is not needed.
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -o /out/twisty ./cmd/twisty

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/twisty /twisty
# Read-only root filesystem friendly: mount a writable volume at /data.
ENV HOME=/data
VOLUME /data
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/twisty"]
# Hosted secrets and config come from the environment or *_FILE mounts;
# without them hosted mode refuses to start.
CMD ["build", "--hosted", "--listen", ":8080", "--cache-dir", "/data/cache", "--diag-dir", "/data/diag"]
