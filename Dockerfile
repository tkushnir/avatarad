FROM alpine:3.25.0

LABEL maintainer="timophey@kushnir.msk.ru"

RUN apk add --no-cache ca-certificates \
	&& addgroup -S -g 10001 avatarad \
	&& adduser -S -D -H -u 10001 -G avatarad avatarad

EXPOSE 8080

COPY --chmod=0555 avatarad.x /usr/local/bin/avatarad

USER avatarad

ENTRYPOINT [ "/usr/local/bin/avatarad" ]

HEALTHCHECK --interval=1m --timeout=10s \
	CMD wget -qO- http://localhost:8080/healthz | grep -q '^OK$'
