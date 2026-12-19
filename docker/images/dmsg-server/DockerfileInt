FROM golang:1.27.5-alpine AS builder
ARG CGO_ENABLED=0

ENV CGO_ENABLED=${CGO_ENABLED} \
	GO111MODULE=on

COPY /tmp/dmsg /dmsg
WORKDIR /dmsg

# Build dmsg server
RUN apk add --no-cache bash make git && \
	make build-deploy

# Build image
FROM alpine:latest

COPY --from=builder /release/dmsg-server /usr/local/bin/dmsg-server

STOPSIGNAL SIGINT

ENTRYPOINT [ "dmsg-server" ]
