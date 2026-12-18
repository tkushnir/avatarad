FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine3.24 AS builder

ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG CI_COMMIT_TAG=""
ARG PRG_VERSION="1.1.0"
ARG CI_PIPELINE_NUMBER=""

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY avatarad ./avatarad
RUN if [ -n "$CI_COMMIT_TAG" ]; then \
		PKG_VERSION="${CI_COMMIT_TAG#v}"; \
	elif [ -n "$CI_PIPELINE_NUMBER" ]; then \
		PKG_VERSION="${PRG_VERSION}.${CI_PIPELINE_NUMBER}"; \
	else \
		PKG_VERSION="${PRG_VERSION}"; \
	fi \
	&& CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
		go build -ldflags "-s -w -X 'main.pkgVersion=${PKG_VERSION}'" -o /out/avatarad ./avatarad/...

FROM alpine:3.25.0

ARG PRG_VERSION="1.1.0"

LABEL org.opencontainers.image.title="avatarad" \
	org.opencontainers.image.description="Gravatar-like LDAP avatar proxy service" \
	org.opencontainers.image.source="https://github.com/tkushnir/avatarad" \
	org.opencontainers.image.licenses="MIT" \
	org.opencontainers.image.version="${PRG_VERSION}" \
	org.opencontainers.image.authors="Timofei Kushnir <timophey@kushnir.msk.ru>, Gemini <gemini@timophey73.info>"

RUN apk add --no-cache ca-certificates \
	&& addgroup -S -g 10001 avatarad \
	&& adduser -S -D -H -u 10001 -G avatarad avatarad

EXPOSE 8080

COPY --from=builder --chmod=0555 /out/avatarad /usr/local/bin/avatarad

USER avatarad

ENTRYPOINT [ "/usr/local/bin/avatarad" ]

HEALTHCHECK --interval=1m --timeout=10s \
	CMD sh -c 'PORT="${LISTEN_ADDR##*:}"; wget -qO- "http://127.0.0.1:${PORT:-8080}/healthz" | grep -q "^OK$"'
