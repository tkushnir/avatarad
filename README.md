# avatarad
Gravatar-like LDAP avatar proxy service

[![Build Status](https://woodpecker.timophey73.info/api/badges/2/status.svg)](https://woodpecker.timophey73.info/repos/2)

Sources can be found at https://github.com/tkushnir/avatarad

Docker hub project is here https://hub.docker.com/r/timophey73/avatarad

Currently only OpenLDAP servers are supported, but you may try it with MS AD.

Gravatar URL format (`/avatar/<hash>`) is compatible with the service:
- Both **MD5** (32 lowercase hex characters) and **SHA-256** (64 lowercase hex characters) e-mail hashes are supported.
- Optional file extensions in the URL (e.g. `/avatar/<hash>.jpg` or `/avatar/<hash>.png`) are accepted.
- Only the `s` / `size` query parameter is taken into account (`s` takes precedence over `size`): it sets the output image width in pixels while preserving aspect ratio (default: `80`, max: `2048`; `0` keeps the original image dimensions). All other Gravatar query parameters are ignored.

## usage (docker)

Simple way to use the `avatarad` service is to run the docker command:

```shell
docker run --rm \
    -e LDAP_SERVER_FQDN=ldap.example.org \
    -e LDAP_BIND_USER=cn=admin,dc=example,dc=org \
    -e LDAP_BIND_PASSWORD=S3cr3t \
    -e LDAP_USER_BASE=ou=users,dc=example,dc=org \
    -p 8080:8080 \
    timophey73/avatarad
```

If your LDAP server uses a certificate issued by a private/internal CA (certificate verification is enabled by default via `LDAP_SSL=true` and `LDAP_VERIFY_CERT=true`), mount the CA certificate file into the container and point `LDAP_SSL_CACERT_FILE` to it:

```shell
docker run --rm \
    -v /path/to/ca.crt:/ca.crt:ro \
    -e LDAP_SSL_CACERT_FILE=/ca.crt \
    -e LDAP_SERVER_FQDN=ldap.example.org \
    -e LDAP_BIND_USER=cn=admin,dc=example,dc=org \
    -e LDAP_BIND_PASSWORD=S3cr3t \
    -e LDAP_USER_BASE=ou=users,dc=example,dc=org \
    -p 8080:8080 \
    timophey73/avatarad
```

Also one can use `docker-compose.yml` for this purpose:

```yaml
services:
  server:
    image: timophey73/avatarad
    restart: always
    ports:
    - 8080:8080
    environment:
      LDAP_SERVER_FQDN: ldap.example.org
      LDAP_BIND_USER: cn=admin,dc=example,dc=org
      LDAP_BIND_PASSWORD: S3cr3t
      LDAP_USER_BASE: ou=users,dc=example,dc=org
```

After that you could access the URL in your browser (change the IP-address):

```
http://192.168.1.1:8080/avatar/00000000000000000000000000000000?s=200
```

If you need to access the `avatarad` service with SSL (HTTPS), you should use proxy service (nginx, ha-proxy, traefik or similar). No support for incoming HTTPS is planned in the `avatarad` service (it always listens on HTTP `:8080`).

Currently there are some neat features supported:

healthz (checks HTTP server liveness on `:8080` only; does not query the LDAP server):
```
# curl -fsS http://192.168.1.1:8080/healthz; echo
OK
```

version:
```
# curl -fsS http://192.168.1.1:8080/version
{"version":"0.5.0.13"}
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
- `GRAVATAR_ENABLED` (optional, default: `false`) – whether to try fetching avatars from Gravatar service when not found in LDAP (known LDAP users without a photo are never forwarded to Gravatar)
- `GRAVATAR_URL` (optional, default: `https://secure.gravatar.com/avatar`) – base URL for Gravatar service (`http://` or `https://`; redirects are disabled)
- `LISTEN_ADDR` (optional, default: `:8080`) – HTTP listen address (e.g. `127.0.0.1:8080`)
- `ALLOW_MD5` (optional, default: `true`) – whether legacy MD5 e-mail hashes are accepted (set to `false` to enforce SHA-256 only)
- `VERSION_ENDPOINT_ENABLED` (optional, default: `true`) – whether `/version` endpoint is enabled (set to `false` to return `404`)
- `DEBUG` (optional, default: `false`) – enable verbose per-request cache trace logging to `stderr`

## how it works

- **Startup, background refresh & LDAP errors:** On startup, `avatarad` synchronously connects to the LDAP server and preloads user avatars into an immutable in-memory snapshot (`atomic.Pointer` for lock-free reads). If the initial LDAP connection, bind, or search fails at startup, the service terminates immediately. While running, a background worker periodically refreshes the LDAP snapshot (every 15 minutes) without blocking HTTP traffic; transient LDAP errors are recovered without stopping the daemon.
- **Lookup order:**
  1. Look up the pre-rendered `(hash, size)` response in the sharded in-memory LRU cache (bounded to 4096 entries / 64 MiB).
  2. On a render-cache miss (coalesced via `singleflight`), look up the userpic in the lock-free LDAP snapshot (indexed by both MD5 and SHA-256 hashes of `LDAP_EMAIL_ATTRIBUTE`).
  3. If the userpic is not in LDAP and `GRAVATAR_ENABLED=true`, `avatarad` requests it from `GRAVATAR_URL` (coalesced via `singleflight`, using a pooled HTTP client with a 3-second timeout).
  4. If Gravatar is disabled (`GRAVATAR_ENABLED=false`) or does not have an avatar for the hash, the built-in default avatar is used.
- **In-memory cache, 30-minute TTL & HTTP caching:** Source avatars (from LDAP, Gravatar, and negative-cached default avatars) and rendered `(hash, size)` responses are cached **in memory only** (never written to disk) in bounded LRU structures with a **30-minute TTL**. Responses include `ETag` and `Cache-Control: public, max-age=1800` headers and support `If-None-Match` (`304 Not Modified`) as well as `GET` and `HEAD` requests.
- **Image formats:** Only **JPEG** and **PNG** images are supported (other formats such as GIF or WebP will fail decoding). An extension in the request URL (such as `.jpg` or `.png`) does not convert the image format — the response `Content-Type` (`image/jpeg` or `image/png`) always matches the source image format.
