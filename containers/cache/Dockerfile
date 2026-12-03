FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS builder

RUN apk add --no-cache git

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -buildvcs=true -ldflags "-s -w" -o runner-cache ./cmd/runner-cache && \
    mkdir /cache

FROM scratch

LABEL org.opencontainers.image.source=https://github.com/meshcloud/building-block-runner

COPY --from=alpine:3.24.4@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=builder /app/runner-cache /app/runner-cache
COPY --from=builder --chown=2000:2000 /cache /cache

USER 2000:2000
EXPOSE 8080
ENTRYPOINT ["/app/runner-cache", "-dir", "/cache"]
