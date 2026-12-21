# mirror.gcr.io (same digest as Docker Hub): consumers can't docker login before the runner builds this.
# Builds on the build host's platform and cross-compiles, so arm64 needs no emulation.
FROM --platform=$BUILDPLATFORM mirror.gcr.io/library/golang:1.27.5-alpine3.24@sha256:73ccbb50bd7aee45389a12248d61e76f144a841429551fd6208201b535b09868 AS builder
WORKDIR /src
ENV CGO_ENABLED=0 GOFLAGS=-mod=vendor GOPROXY=off GOTOOLCHAIN=local
COPY . .
ARG TARGETOS TARGETARCH
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -buildvcs=false -ldflags="-s -w" -o /out/app .

# Root variant: GitHub requires the default user for Docker actions.
FROM gcr.io/distroless/static-debian13:latest@sha256:4c2cd1dee442c9a99924a378c7c126fac8fef14771579ef567c3f2bdd7a5122a
COPY --from=builder /out/app /app
ENTRYPOINT ["/app"]
