# syntax=docker/dockerfile:1
# All Borderline images. From the repository root:
#   docker build -f deploy/docker/Dockerfile --target borderline-proxy -t borderline-proxy:dev .
# Targets: borderline, borderline-proxy, borderline-ebpf, borderline-operator.
FROM golang:1.27.5-alpine3.25@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS source
ENV CGO_ENABLED=0 GOFLAGS="-trimpath -ldflags=-s -p=2"
WORKDIR /src
COPY . .

FROM source AS build-borderline
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go build -o /out/ ./cmd/borderline
FROM source AS build-proxy
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go build -o /out/ ./cmd/borderline-proxy
FROM source AS build-ebpf
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go build -o /out/ ./cmd/borderline-ebpf
FROM source AS build-operator
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    cd operator && go build -o /out/borderline-operator .

# Alpine rather than distroless: the operator copies the binary out of this image with cp
# when a test brings its own driver image, and simple drivers need a shell and wget.
FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS borderline
COPY --from=build-borderline /out/borderline /usr/local/bin/
USER 65532:65532
ENTRYPOINT ["borderline"]

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5 AS static

FROM static AS borderline-proxy
COPY --from=build-proxy /out/borderline-proxy /
ENTRYPOINT ["/borderline-proxy"]

# Kubernetes only grants added capabilities to root, so the chart runs this one as user 0.
FROM static AS borderline-ebpf
COPY --from=build-ebpf /out/borderline-ebpf /
ENTRYPOINT ["/borderline-ebpf"]

FROM static AS borderline-operator
COPY --from=build-operator /out/borderline-operator /
ENTRYPOINT ["/borderline-operator"]
