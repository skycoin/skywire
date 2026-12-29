FROM golang:1.27.5-alpine AS builder
ARG CGO_ENABLED=0

ENV CGO_ENABLED=${CGO_ENABLED} \
	GO111MODULE=on

COPY /tmp/dmsg /dmsg
WORKDIR /dmsg

# Build dmsg discovery
RUN apk add --no-cache make bash git && \
	make build-deploy

# Build image
FROM alpine:latest

COPY --from=builder /release/dmsg-discovery /usr/local/bin/dmsg-discovery

EXPOSE 9090
STOPSIGNAL SIGINT
ENTRYPOINT [ "dmsg-discovery" ]
