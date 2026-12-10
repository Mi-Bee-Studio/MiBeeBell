# The CGO-free binary with the committed web/dist embedded — the same SPA
# bundle the release binaries carry (goreleaser builds from the committed
# tree too), so no Node toolchain or npm registry is needed here. The Go
# build cross-compiles on the build host (no emulation); only the small
# runtime stage runs per target platform. No `# syntax=` line on purpose:
# the built-in frontend covers everything used here, and pulling the
# external frontend image fails behind many registry mirrors.

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS TARGETARCH TARGETVARIANT
ARG VERSION=dev
# regional mirror if proxy.golang.org is slow: --build-arg GOPROXY=https://goproxy.cn,direct
ARG GOPROXY=https://proxy.golang.org,direct
WORKDIR /src
COPY go.mod go.sum ./
RUN GOPROXY=$GOPROXY go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH GOARM=${TARGETVARIANT#v} \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/mibee-bell ./cmd/mibee-bell

FROM alpine:3.20
# tzdata: the digest and relative times follow render.timezone; without the
# zone database a named zone silently falls back to UTC. ca-certificates:
# most channels are HTTPS.
# regional package mirror for source builds: --build-arg ALPINE_MIRROR=https://mirrors.aliyun.com
ARG ALPINE_MIRROR=
RUN if [ -n "$ALPINE_MIRROR" ]; then \
      sed -i "s#https\?://dl-cdn.alpinelinux.org#${ALPINE_MIRROR}#" /etc/apk/repositories; \
    fi && \
    apk add --no-cache tzdata ca-certificates && \
    adduser -D -u 1000 bell && mkdir -p /data && chown bell /data
USER bell
WORKDIR /data
COPY --from=build /out/mibee-bell /usr/local/bin/mibee-bell
VOLUME ["/data"]
EXPOSE 9080
# The probe stays inside the container (the host's :9080 may belong to
# something else when the port is remapped).
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:9080/healthz || exit 1
ENTRYPOINT ["mibee-bell"]
CMD ["-config", "/data/config.yaml"]
