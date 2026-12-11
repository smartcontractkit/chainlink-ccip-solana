# syntax=docker/dockerfile:1.7
FROM golang:1.27.1-alpine AS builder
WORKDIR /build

RUN apk --no-cache add git

COPY go.mod go.sum ./
COPY contracts/gobindings/v2/go.mod contracts/gobindings/v2/go.sum ./contracts/gobindings/v2/

RUN --mount=type=cache,target=/go/pkg/mod,id=ccv-go-mod \
    go mod download

COPY . .

# Version and commit of this repository (not chainlink-ccv) for the version_total metric; CI sets them.
ARG VERSION=unset
ARG COMMIT_SHA=unset

RUN --mount=type=cache,target=/root/.cache/go-build,id=ccv-go-build \
    --mount=type=cache,target=/go/pkg/mod,id=ccv-go-mod \
    CGO_ENABLED=0 go build \
    -ldflags="-s -w -X github.com/smartcontractkit/chainlink-ccv/common/static.Version=${VERSION} -X github.com/smartcontractkit/chainlink-ccv/common/static.Sha=${COMMIT_SHA}" \
    -o /bin/executor ./cmd/executor

FROM alpine:latest
RUN apk --no-cache add ca-certificates
COPY --from=builder /bin/executor /bin/
CMD ["/bin/executor"]
