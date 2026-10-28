# syntax=docker/dockerfile:1
# Two-stage: build the SPA, then the CGO-free binary with it embedded.

FROM node:22-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/web/dist web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/mibee-bell ./cmd/mibee-bell

FROM alpine:3.20
RUN adduser -D -u 1000 bell && mkdir -p /data && chown bell /data
USER bell
WORKDIR /data
COPY --from=build /out/mibee-bell /usr/local/bin/mibee-bell
VOLUME ["/data"]
EXPOSE 9080
ENTRYPOINT ["mibee-bell"]
CMD ["-config", "/data/config.yaml"]
