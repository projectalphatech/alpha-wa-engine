# alpha-wa-engine: manager mode on :3100, data in /data.
#   docker build -t alpha-wa-engine .                   # distroless, ~20 MB
#   docker build --target ffmpeg -t alpha-wa-engine:ffmpeg .  # + ffmpeg for stickers, GIFs and voice notes
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
COPY third_party third_party
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/alpha-wa-engine . && mkdir /out/data

FROM alpine:3.22 AS ffmpeg
RUN apk add --no-cache ffmpeg ca-certificates tzdata && adduser -D -u 65532 nonroot
COPY --from=build /out/alpha-wa-engine /usr/local/bin/alpha-wa-engine
COPY --from=build --chown=65532:65532 /out/data /data
USER 65532
ENV HOME=/data ALPHA_WA_LISTEN=0.0.0.0
VOLUME /data
EXPOSE 3100
ENTRYPOINT ["alpha-wa-engine", "--manager", "--data", "/data"]

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/alpha-wa-engine /usr/local/bin/alpha-wa-engine
COPY --from=build --chown=65532:65532 /out/data /data
ENV HOME=/data ALPHA_WA_LISTEN=0.0.0.0
VOLUME /data
EXPOSE 3100
ENTRYPOINT ["alpha-wa-engine", "--manager", "--data", "/data"]
