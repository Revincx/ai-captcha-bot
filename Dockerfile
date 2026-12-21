# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.26.11-alpine3.24 AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY prompts/ ./prompts/

ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" \
    go build -mod=readonly -trimpath -ldflags="-s -w" -o /out/ai-captcha-bot ./cmd/bot \
    && mkdir -p /runtime/data

FROM scratch AS binary
COPY --from=build /out/ai-captcha-bot /ai-captcha-bot

FROM alpine:3.24
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build --chown=10001:10001 /runtime/ /app/
COPY --from=binary /ai-captcha-bot /usr/local/bin/ai-captcha-bot

WORKDIR /app
USER 10001:10001
EXPOSE 8080 8081
ENTRYPOINT ["/usr/local/bin/ai-captcha-bot"]
CMD ["-config", "/app/config.yaml"]
