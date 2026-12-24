# syntax=docker/dockerfile:1
# Builds riftd with the browser client baked in. Nothing here deploys.
#   docker build -t rift-arena .
#   docker run --rm -p 127.0.0.1:8080:8080 rift-arena

FROM node:22-bookworm-slim AS client
WORKDIR /src/client
COPY client/package.json client/package-lock.json ./
RUN npm ci
COPY client/ ./
# The client tests read the server's golden files.
COPY server/internal/core/domain/testdata/ /src/server/internal/core/domain/testdata/
COPY server/internal/core/domain/wire/testdata/ /src/server/internal/core/domain/wire/testdata/
RUN npm test && npm run build

FROM golang:1.25-bookworm AS server
WORKDIR /src/server
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/riftd ./cmd/riftd \
 && mkdir -p /out/data/replays

FROM gcr.io/distroless/static-debian12:nonroot AS runtime
COPY --from=server /out/riftd /riftd
COPY --from=client /src/client/dist /client
# Replays live on a mounted volume in production. The directory is created
# owned by the runtime user so an anonymous Docker volume is writable.
COPY --from=server --chown=65532:65532 /out/data /data
VOLUME ["/data"]
EXPOSE 8080/tcp 7777/udp
USER nonroot:nonroot
# Inside a container the listener must be on all interfaces; outside one,
# riftd defaults to 127.0.0.1. Metrics stay on 9091, which is not published.
# Add flags with `docker run ... rift-arena -flag value`.
ENTRYPOINT ["/riftd", "-addr", "0.0.0.0:8080", "-debug-addr", ":9091", "-static", "/client", "-replays", "/data/replays"]

# Fly.io mounts volumes owned by root, so the Fly target runs as root. Each
# Fly Machine is its own Firecracker microVM, not a container sharing a host
# kernel with other tenants. fly.toml selects this target.
FROM runtime AS fly
USER root:root
