# avatarad
Gravatar-like LDAP avatar proxy service

[![Build Status](https://woodpecker.timophey73.info/api/badges/2/status.svg)](https://woodpecker.timophey73.info/repos/2)
[![Go Reference](https://pkg.go.dev/badge/github.com/tkushnir/avatarad.svg)](https://pkg.go.dev/github.com/tkushnir/avatarad)
[![Go Version](https://img.shields.io/github/go-mod/go-version/tkushnir/avatarad)](https://github.com/tkushnir/avatarad/blob/main/go.mod)
[![License](https://img.shields.io/github/license/tkushnir/avatarad)](https://github.com/tkushnir/avatarad/blob/main/LICENSE)
[![Docker Image Size](https://img.shields.io/docker/image-size/timophey73/avatarad/latest)](https://hub.docker.com/r/timophey73/avatarad)

Sources can be found at https://github.com/tkushnir/avatarad

Docker hub project is here https://hub.docker.com/r/timophey73/avatarad

Currently only OpenLDAP servers are supported, but you may try it with MS AD.

Gravatar URL format (`/avatar/<hash>`) is compatible with the service:
- Both **MD5** (32 lowercase hex characters) and **SHA-256** (64 lowercase hex characters) e-mail hashes are supported.
- Optional file extensions in the URL (e.g. `/avatar/<hash>.jpg` or `/avatar/<hash>.png`) are accepted.
- Both short and full Gravatar query parameter names (`s`/`size`, `d`/`default`, `f`/`forcedefault`, `r`/`rating`, as well as `initials` and `name`) are parsed using last-value-wins precedence for duplicate or aliased parameters:
  - `s` / `size`: sets the output image width in pixels while preserving aspect ratio (default: `80`, max: `2048`; `0` keeps the original image dimensions).
  - `d=404` / `default=404`: returns HTTP `404 Not Found` instead of the built-in default avatar when no avatar is found (or when forced via `f=y`); includes `Cache-Control: no-store` when `404` is returned due to a transient Gravatar error or rate limit.
  - `d=blank` / `default=blank`: natively generates and returns a transparent PNG image of the requested size (`Content-Type: image/png`) when no avatar is found (or when forced via `f=y`), without calling Gravatar.
  - `d=identicon` / `default=identicon`: natively generates and returns a deterministic 4×4 geometric identicon PNG with 4-fold rotational symmetry based on the e-mail hash (`Content-Type: image/png`) when no avatar is found (or when forced via `f=y`), without calling Gravatar.
  - `d=mp` / `d=mm` / `default=mp` / `default=mm`: natively returns the built-in Mystery Person silhouette PNG (`default.png`, also used as the default fallback when `d` is omitted) scaled to the requested size (`Content-Type: image/png`) when no avatar is found (or when forced via `f=y`), without calling Gravatar.
  - `d=monsterid` / `wavatar` / `retro` / `robohash` / `initials` / `color`: when `GRAVATAR_ENABLED=true` and no avatar is found in LDAP/Gravatar (or when forced via `f=y`), forwarded to `GRAVATAR_URL` (with `initials` and `name` URL-encoded for `d=initials`) and cached in `extCache`/`renderCache`; falls back to built-in `default.png` when `GRAVATAR_ENABLED=false` or on upstream errors.
  - `f=y` / `forcedefault=y`: forces the default avatar behavior even when a user avatar exists in LDAP or Gravatar (returns `404 Not Found` when combined with `d=404`, a transparent PNG when combined with `d=blank`, a geometric identicon when combined with `d=identicon`, the Mystery Person silhouette when combined with `d=mp`/`d=mm`, or forwards the forced generator to Gravatar for `monsterid`/`wavatar`/`retro`/`robohash`/`initials`/`color` when `GRAVATAR_ENABLED=true`).

## usage (docker)

Simple way to use the `avatarad` service is to put credentials into a restricted env file (`chmod 600 avatarad.env`) using a dedicated read-only LDAP bind account and run the docker command:

```shell
docker run --rm \
    --read-only \
    --cap-drop=ALL \
    --security-opt=no-new-privileges \
    --env-file ./avatarad.env \
    -e LDAP_SERVER_FQDN=ldap.example.org \
    -e LDAP_BIND_USER=cn=avatarad-ro,dc=example,dc=org \
    -e LDAP_USER_BASE=ou=users,dc=example,dc=org \
    -p 127.0.0.1:8080:8080 \
    timophey73/avatarad
```

If your LDAP server uses a certificate issued by a private/internal CA (certificate verification is enabled by default via `LDAP_SSL=true` and `LDAP_VERIFY_CERT=true`), mount the CA certificate file into the container and point `LDAP_SSL_CACERT_FILE` to it:

```shell
docker run --rm \
    --read-only \
    --cap-drop=ALL \
    --security-opt=no-new-privileges \
    -v /path/to/ca.crt:/ca.crt:ro \
    --env-file ./avatarad.env \
    -e LDAP_SSL_CACERT_FILE=/ca.crt \
    -e LDAP_SERVER_FQDN=ldap.example.org \
    -e LDAP_BIND_USER=cn=avatarad-ro,dc=example,dc=org \
    -e LDAP_USER_BASE=ou=users,dc=example,dc=org \
    -p 127.0.0.1:8080:8080 \
    timophey73/avatarad
```

Also one can use `docker-compose.yml` for this purpose:

```yaml
services:
  server:
    image: timophey73/avatarad
    restart: always
    read_only: true
    cap_drop:
      - ALL
    security_opt:
      - no-new-privileges:true
    ports:
      - "127.0.0.1:8080:8080"
    env_file:
      - ./avatarad.env # contains LDAP_BIND_PASSWORD=... (chmod 600)
    environment:
      LDAP_SERVER_FQDN: ldap.example.org
      LDAP_BIND_USER: cn=avatarad-ro,dc=example,dc=org
      LDAP_USER_BASE: ou=users,dc=example,dc=org
```

After that you could access the URL in your browser (change the IP-address):

```
http://192.168.1.1:8080/avatar/00000000000000000000000000000000?s=200
```

If you need to access the `avatarad` service with SSL (HTTPS), you should use proxy service (nginx, ha-proxy, traefik or similar). No support for incoming HTTPS is planned in the `avatarad` service (it listens on HTTP, defaulting to `:8080`, configurable via `LISTEN_ADDR`).

Currently there are some neat features supported:

healthz (checks HTTP server liveness on `:8080` only; does not query the LDAP server):
```
# curl -fsS http://192.168.1.1:8080/healthz; echo
OK
```

readyz (checks that the LDAP avatar snapshot is loaded and within `CACHE_TTL`; returns `503 Service Unavailable` otherwise):
```
# curl -fsS http://192.168.1.1:8080/readyz; echo
OK
```

metrics (opt-in Prometheus text exposition format, enabled via `METRICS_ENDPOINT_ENABLED=true`):
```
# curl -fsS http://192.168.1.1:8080/metrics
```

version:
```
# curl -fsS http://192.168.1.1:8080/version
{"version":"1.1.0"}
```

## available options

Currently the `avatarad` service is configured through environment variables. No command line options and no plans for them.

- `LDAP_SERVER_FQDN` (**required**) – fully qualified domain name of the LDAP server
- `LDAP_PORT` (optional, default: `636`) – TCP port the LDAP server listens on (typically `636` for `ldaps://` and `389` for `ldap://`)
- `LDAP_SSL_CACERT_FILE` (optional) – path to root CA certificate file (PEM)
- `LDAP_SSL` (optional, default: `true`) – whether SSL should be used to connect to the LDAP server (`ldaps://`). Takes precedence over `LDAP_TLS`
- `LDAP_TLS` (optional, default: `false`) – whether StartTLS should be used (`ldap://` + StartTLS). Requires `LDAP_SSL=false` (e.g. `LDAP_SSL=false`, `LDAP_TLS=true`, `LDAP_PORT=389`); for plain unencrypted `ldap://`, set both `LDAP_SSL=false` and `LDAP_TLS=false`
- `LDAP_VERIFY_CERT` (optional, default: `true`) – whether the LDAP server SSL/TLS certificate should be verified
- `LDAP_BIND_USER` (**required**) – LDAP manager user dn (e.g. `cn=admin,dc=example,dc=org`)
- `LDAP_BIND_PASSWORD` (**required**) – LDAP manager password
- `LDAP_USER_BASE` (**required**) – LDAP subtree holding user accounts (e.g. `ou=People,dc=example,dc=org`)
- `LDAP_USER_FILTER` (optional, default: `(objectclass=inetOrgPerson)`) – filter users accounts
- `LDAP_AVATAR_ATTRIBUTE` (optional, default: `jpegPhoto`) – user avatar binary attribute (must contain JPEG or PNG image data)
- `LDAP_EMAIL_ATTRIBUTE` (optional, default: `mail`) – user E-mail attribute (multi-valued supported; trimmed and lowercased before hashing per Gravatar specification)
- `GRAVATAR_ENABLED` (optional, default: `false`) – whether to try fetching avatars from Gravatar service when not found in LDAP
- `GRAVATAR_URL` (optional, default: `https://secure.gravatar.com/avatar`) – base URL for Gravatar service (`http://` or `https://`; redirects are disabled)
- `GRAVATAR_RPS` (optional, default: `30`) – maximum outbound requests per second to Gravatar (`0` disables rate limiting)
- `LISTEN_ADDR` (optional, default: `:8080`) – HTTP listen address (e.g. `127.0.0.1:8080`)
- `ALLOW_MD5` (optional, default: `true`) – whether legacy MD5 e-mail hashes are accepted (set to `false` to enforce SHA-256 only)
- `VERSION_ENDPOINT_ENABLED` (optional, default: `true`) – whether `/version` endpoint is enabled (set to `false` to return `404`)
- `METRICS_ENDPOINT_ENABLED` (optional, default: `false`) – whether `/metrics` Prometheus endpoint is enabled (returns `404` when `false`)
- `CACHE_TTL` (optional, default: `30m`) – TTL for in-memory caches and freshness threshold for `/readyz` (background LDAP refresh runs every `CACHE_TTL / 2`)
- `CACHE_MAX_ENTRIES` (optional, default: `4096`) – maximum number of entries in each bounded in-memory LRU cache
- `CACHE_MAX_BYTES` (optional, default: `67108864`) – maximum memory size in bytes for `renderCache` and `extCache` (default: 64 MiB)
- `MAX_CONCURRENT_RENDERS` (optional, default: `16`) – maximum number of concurrent image decode/resize/encode operations
- `MAX_CONCURRENT_GRAVATAR` (optional, default: `16`) – maximum number of concurrent outbound HTTP requests to Gravatar
- `LOG_LEVEL` (optional, default: `info`, or `debug` when `DEBUG=true` and `LOG_LEVEL` is unset) – structured log level written to `stderr` (`debug`, `info`, `warn`, `error`)
- `LOG_FORMAT` (optional, default: `text`) – structured log output format (`text` or `json`)
- `DEBUG` (optional, default: `false`) – backward-compatible shorthand to enable `debug` log level (verbose per-request cache trace logging to `stderr`) when `LOG_LEVEL` is not explicitly set

## how it works

- **Startup, logging, background refresh & LDAP errors:** On startup, `avatarad` validates configuration, initializes structured logging (`log/slog` to `stderr`), and synchronously connects to the LDAP server to preload user avatars into an immutable in-memory snapshot (`atomic.Pointer` for lock-free reads). If configuration validation, initial LDAP loading, or HTTP server startup fails, the error is logged without a panic stack trace and the process exits with status code `1`. While running, a background worker periodically refreshes the LDAP snapshot (every `CACHE_TTL / 2`, 15 minutes by default) without blocking HTTP traffic; transient LDAP errors are recovered without stopping the daemon. On `SIGINT` or `SIGTERM`, the service performs a graceful shutdown.
- **Lookup order:**
  1. Look up the pre-rendered `(hash, size)` response in the sharded in-memory LRU cache (bounded by `CACHE_MAX_ENTRIES` / `CACHE_MAX_BYTES`, default 4096 entries / 64 MiB).
  2. On a render-cache miss (coalesced via `singleflight`), look up the userpic in the lock-free LDAP snapshot (indexed by both MD5 and SHA-256 hashes of `LDAP_EMAIL_ATTRIBUTE`).
  3. If the userpic is not in LDAP and `GRAVATAR_ENABLED=true`, `avatarad` requests it from `GRAVATAR_URL` (coalesced via `singleflight`, using a pooled HTTP client with a 3-second timeout).
  4. If Gravatar is disabled (`GRAVATAR_ENABLED=false`) or does not have an avatar for the hash (or when `f=y` / `forcedefault=y` is set), the built-in Mystery Person silhouette PNG (`default.png`, used both when `d` is omitted and for `d=mp` / `d=mm` / `default=mp` / `default=mm`) is used — or a natively generated transparent PNG (`d=blank` / `default=blank`), geometric identicon PNG (`d=identicon` / `default=identicon`), proxied Gravatar generator (`monsterid`, `wavatar`, `retro`, `robohash`, `initials` with `initials`/`name`, `color` when `GRAVATAR_ENABLED=true`), or HTTP `404 Not Found` (`d=404` / `default=404`) is returned.
- **In-memory cache, configurable TTL & HTTP caching:** Source avatars (from LDAP, Gravatar, and negative-cached default avatars) and rendered `(hash, size)` responses are cached **in memory only** (never written to disk) in bounded LRU structures with a configurable TTL (`CACHE_TTL`, default **30 minutes**). Responses include `ETag` and `Cache-Control: public, max-age=1800` headers and support `If-None-Match` (`304 Not Modified`) as well as `GET` and `HEAD` requests.
- **Image formats:** Only **JPEG** and **PNG** images are supported (other formats such as GIF or WebP will fail decoding). An extension in the request URL (such as `.jpg` or `.png`) does not convert the image format — the response `Content-Type` (`image/jpeg` or `image/png`) always matches the source image format.

## security recommendations

- **Least-privilege LDAP account:** Use a dedicated read-only service DN with read access restricted solely to `LDAP_EMAIL_ATTRIBUTE` and `LDAP_AVATAR_ATTRIBUTE` under `LDAP_USER_BASE` (never use an LDAP admin DN).
- **Secret handling:** Provide `LDAP_BIND_PASSWORD` via a `0600` `--env-file` or orchestrator secret mechanism rather than passing `-e LDAP_BIND_PASSWORD=...` on the command line or committing passwords to compose files.
- **Network exposure & user enumeration:** Gravatar-compatible `/avatar/<hash>` endpoints are unauthenticated by design. Expose `avatarad` only on an internal network or behind a TLS-terminating reverse proxy with rate limiting (binding to `127.0.0.1:8080` when co-located with a proxy).
- **Container hardening:** The multi-architecture image (`linux/amd64`, `linux/arm64`) runs as an unprivileged user (`avatarad`, UID `10001`) with `ca-certificates` installed and requires no writable filesystem — run with `--read-only`, `--cap-drop=ALL`, and `--security-opt=no-new-privileges`.

## Microsoft Active Directory

OpenLDAP is the primary CI-tested directory server for `avatarad` 1.0. Microsoft Active Directory is compatible via standard LDAPv3 paged searches (`page size = 500`, below AD's default `MaxPageSize = 1000`), using `thumbnailPhoto` as the avatar attribute:

```shell
docker run --rm \
    --read-only \
    --cap-drop=ALL \
    --security-opt=no-new-privileges \
    --env-file ./avatarad.env \
    -e LDAP_SERVER_FQDN=ad.example.org \
    -e LDAP_BIND_USER='CN=avatarad-ro,OU=ServiceAccounts,DC=example,DC=org' \
    -e LDAP_USER_BASE='OU=Users,DC=example,DC=org' \
    -e LDAP_USER_FILTER='(&(objectClass=user)(objectCategory=person))' \
    -e LDAP_AVATAR_ATTRIBUTE=thumbnailPhoto \
    -e LDAP_EMAIL_ATTRIBUTE=mail \
    -p 127.0.0.1:8080:8080 \
    timophey73/avatarad
```

## versioning & compatibility

Starting with `v1.0.0`, `avatarad` follows [Semantic Versioning 2.0.0](https://semver.org/):
- The HTTP API (`/avatar/<hash>`, `/healthz`, `/readyz`, `/version`, `/metrics`) and all documented environment variables are covered by backwards-compatibility guarantees within the `v1.x` release line.
- Breaking changes to HTTP endpoints, default security posture, or environment variable names/semantics require a major version bump (`v2.0.0`).
- See [CHANGELOG.md](CHANGELOG.md) for the full release history.
