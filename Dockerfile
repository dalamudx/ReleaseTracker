# syntax=docker/dockerfile:1.7

FROM --platform=$BUILDPLATFORM node:24-alpine AS frontend-builder
WORKDIR /app/frontend
COPY frontend/package*.json frontend/.npmrc ./
RUN --mount=type=cache,target=/root/.npm npm ci
COPY frontend/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS backend-builder
WORKDIR /src/backend-go
COPY backend-go/go.mod backend-go/go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY backend-go/ ./
ARG TARGETOS=linux
ARG TARGETARCH=amd64
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w" -mod=readonly -o /out/releasetracker ./cmd/releasetracker

FROM alpine:3.21 AS tools
ARG TARGETARCH=amd64
ARG DBMATE_VERSION=2.32.0
ARG DBMATE_SHA256_AMD64=3b92413ef9b7d9b86981a39f8d0dbbaf03e0a07fc8db256480db6ab55915a787
ARG DBMATE_SHA256_ARM64=ca1a30f52835600b27e43dfb9b3610e7d84ef8802c53821756f3c2de1fc667a0
ARG HELM_VERSION=3.17.3
ARG HELM_SHA256_AMD64=ee88b3c851ae6466a3de507f7be73fe94d54cbf2987cbaa3d1a3832ea331f2cd
ARG HELM_SHA256_ARM64=7944e3defd386c76fd92d9e6fec5c2d65a323f6fadc19bfb5e704e3eee10348e
RUN set -e; \
    case "${TARGETARCH}" in \
      amd64) DBMATE_SHA256="${DBMATE_SHA256_AMD64}"; HELM_SHA256="${HELM_SHA256_AMD64}" ;; \
      arm64) DBMATE_SHA256="${DBMATE_SHA256_ARM64}"; HELM_SHA256="${HELM_SHA256_ARM64}" ;; \
      *) echo "Unsupported TARGETARCH: ${TARGETARCH}" >&2; exit 1 ;; \
    esac; \
    apk add --no-cache curl tar && \
    curl -fsSL -o /usr/local/bin/dbmate "https://github.com/amacneil/dbmate/releases/download/v${DBMATE_VERSION}/dbmate-linux-${TARGETARCH}" && \
    echo "${DBMATE_SHA256}  /usr/local/bin/dbmate" | sha256sum -c - && \
    curl -fsSL -o /tmp/helm.tar.gz "https://get.helm.sh/helm-v${HELM_VERSION}-linux-${TARGETARCH}.tar.gz" && \
    echo "${HELM_SHA256}  /tmp/helm.tar.gz" | sha256sum -c - && \
    tar -xz -C /tmp -f /tmp/helm.tar.gz && \
    mv "/tmp/linux-${TARGETARCH}/helm" /usr/local/bin/helm && \
    chmod 0755 /usr/local/bin/dbmate /usr/local/bin/helm

FROM alpine:3.21
LABEL org.opencontainers.image.description="A lightweight, configurable release tracking and update orchestration tool" \
      org.opencontainers.image.authors="dalamudx"
RUN set -e; for i in 1 2 3 4 5; do \
        apk add --no-cache ca-certificates tzdata && break; \
        if [ "$i" = 5 ]; then exit 1; fi; \
        sleep 2; \
    done; \
    mkdir -p /app/backend/data /app/backend/dbmate/migrations /app/backend/static
WORKDIR /app/backend
COPY --from=tools /usr/local/bin/dbmate /usr/local/bin/dbmate
COPY --from=tools /usr/local/bin/helm /usr/local/bin/helm
COPY --from=backend-builder /out/releasetracker /usr/local/bin/releasetracker
COPY backend/dbmate/migrations ./dbmate/migrations
COPY --from=frontend-builder /app/frontend/dist ./static
ENV GIN_MODE=release \
    RELEASETRACKER_SERVER_MODE=full \
    RELEASETRACKER_LISTEN_ADDR=0.0.0.0:8000 \
    RELEASETRACKER_STATIC_DIR=/app/backend/static \
    DBMATE_MIGRATIONS_DIR=/app/backend/dbmate/migrations
EXPOSE 8000
HEALTHCHECK --interval=30s --timeout=3s --start-period=60s --retries=3 \
    CMD ["/usr/local/bin/releasetracker", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/releasetracker"]
CMD ["serve"]
