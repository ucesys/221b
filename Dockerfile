# syntax=docker/dockerfile:1

# The browser app and the server build on the build machine's platform and
# cross-compile, so a multi-platform image needs no emulation.

# Tags here, for builds on a laptop; CI passes these pinned to digests, from
# hack/base-images.env, so a release is built from images it can name.
ARG NODE_IMAGE=node:24-alpine
ARG GO_IMAGE=golang:1.26.12
ARG RUN_IMAGE=gcr.io/distroless/static-debian13:nonroot

# The browser app.
FROM --platform=$BUILDPLATFORM ${NODE_IMAGE} AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
# Sherlock's UI actions, the one list the server and the app share.
COPY server/internal/sherlock/ui_actions.json /src/server/internal/sherlock/ui_actions.json
RUN npm run build

# The server, with the browser app embedded.
FROM --platform=$BUILDPLATFORM ${GO_IMAGE} AS server
WORKDIR /src/server
COPY server/go.mod server/go.sum ./
RUN go mod download
# The build's version and commit come after the download: an argument declared
# before it changes the step's cache key, so every commit fetched every module again.
ARG VERSION=dev
ARG COMMIT=unknown
ARG TARGETOS=linux
ARG TARGETARCH
COPY server/ ./
COPY --from=web /src/web/dist/ ./internal/ui/dist/
# The chart's version, which the account menu shows with the commit (RB-58).
COPY deploy/helm/221b/Chart.yaml /src/Chart.yaml
RUN chart=$(sed -n 's/^version: *//p' /src/Chart.yaml | tr -d '"') && \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
      -ldflags "-s -w -X github.com/ucesys/221b/server/internal/version.Version=${VERSION} -X github.com/ucesys/221b/server/internal/version.Commit=${COMMIT} -X github.com/ucesys/221b/server/internal/version.Chart=${chart}" \
      -o /out/221b ./cmd/221b

# Distroless: no shell, no package manager, runs as user 65532.
FROM ${RUN_IMAGE}
LABEL org.opencontainers.image.source="https://github.com/ucesys/221b" \
      org.opencontainers.image.description="221B, a Kubernetes cluster console" \
      org.opencontainers.image.licenses="Apache-2.0"
COPY --from=server /out/221b /221b
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/221b"]
