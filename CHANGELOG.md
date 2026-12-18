# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [1.1.0] - 2026-12-18

This interim release is published specifically to address Go standard library vulnerabilities present in Go `1.27.4` builds (upgraded to Go `1.27.5`), and also includes the backwards-compatible Gravatar improvements already merged into `main`.

### Added
- Support for Gravatar query parameters `d=404`/`default=404` (returns `404 Not Found` when no avatar is found) and `f=y`/`forcedefault=y` (forces default behavior without LDAP or Gravatar lookup).
- Native support for `d=blank`/`default=blank` generating and caching a transparent PNG image of the requested size without external Gravatar calls.
- Native support for `d=identicon`/`default=identicon` generating and caching deterministic 4×4 geometric identicon PNGs with 4-fold rotational symmetry without external Gravatar calls.
- Native support for `d=mp`/`d=mm` (`default=mp`/`default=mm`) using a unified embedded Mystery Person silhouette PNG (`default.png`, replacing `default.jpg`) without external Gravatar calls.
- Proxying of non-native Gravatar built-in generators (`monsterid`, `wavatar`, `retro`, `robohash`, `initials` with URL-encoded `initials`/`name`, `color`) to `GRAVATAR_URL` when `GRAVATAR_ENABLED=true`, with extended `extCache`/`renderCache` keying and local fallback to `default.png` when disabled or unavailable.

### Changed
- Unified zero-allocation avatar query parameter parsing (`s`/`size`, `d`/`default`, `f`/`forcedefault`, `r`/`rating`, `initials`, `name`) with last-value precedence.
- Extended render cache keys, `singleflight` keys, and per-hash cache invalidation to support additional Gravatar parameters (`default`, `rating`, `initials`, `name`) and output formats.

### Fixed
- Added `Cache-Control: no-store` to `404 Not Found` responses for `?d=404` / `?default=404` requests caused by transient Gravatar errors or rate limiting so proxies and clients do not cache temporary failures.

### Security
- Upgraded Go toolchain to `1.27.5` to address Go standard library vulnerabilities.

## [1.0.0] - 2026-12-10

### Added
- Structured logging via Go standard library `log/slog` (`LOG_LEVEL` and `LOG_FORMAT`, with backwards-compatible `DEBUG=true` support).
- Readiness probe endpoint `/readyz` verifying LDAP snapshot presence and freshness within `CACHE_TTL`.
- Opt-in Prometheus metrics endpoint `/metrics` (`METRICS_ENDPOINT_ENABLED=true`) with zero external dependencies.
- Configurable runtime parameters via environment variables: `CACHE_TTL`, `CACHE_MAX_ENTRIES`, `CACHE_MAX_BYTES`, `MAX_CONCURRENT_RENDERS`, `MAX_CONCURRENT_GRAVATAR`.
- Multi-architecture container image builds (`linux/amd64`, `linux/arm64`) with OCI labels and dynamic `HEALTHCHECK` port handling.
- Race detector (`-race`) enabled in Woodpecker CI test step.
- Microsoft Active Directory configuration guide and SemVer `v1.x` compatibility policy in `README.md`.

### Changed
- Fatal startup and server errors now log cleanly without a panic stack trace and exit with status code `1`.
- Tagged releases (`v*`) now embed clean SemVer versions in `/version` without the CI pipeline number suffix.
- Optimized daemon memory footprint, LDAP paging & snapshot deduplication, hot-path query parsing, and buffer pooling.
- Increased unit and integration test coverage of package `avatarad` to ≥ 98%.

## [0.6.0] - 2026-12-09

### Added
- Graceful shutdown on `SIGINT` and `SIGTERM`.
- Isolated negative cache and outbound token-bucket rate limiter (`GRAVATAR_RPS`) for Gravatar requests.
- Automated Docker Hub image publishing workflow on `v*` git tags in Woodpecker CI.

### Security
- Hardened TLS (`MinVersion: TLS 1.2`), HTTP security headers (`X-Content-Type-Options`, `X-Frame-Options`, `Content-Security-Policy`), and input hash validation.
- Protected against DoS/OOM via bounded sharded LRU caches, image dimension/size limits, and concurrency semaphores.
- Protected `singleflight` and negative Gravatar cache against caller context cancellation and transient upstream errors.
- Hardened `Dockerfile` (unprivileged `avatarad` user, read-only container compatibility) and ephemeral CI test certificates.

## [0.5.0] - 2026-12-08

### Changed
- Upgraded Go toolchain to `1.27.4`, Alpine base image to `3.25.0`, and `golangci-lint` to `v2.15.0`.
- Replaced deprecated `nfnt/resize` with `golang.org/x/image/draw` (`CatmullRom`) for avatar resizing.
- Optimized concurrency for high load (> 1000 RPS) using lock-free `atomic.Pointer` LDAP snapshots, sharded LRU caches, `singleflight`, and `ETag`/`If-None-Match` support.

## [0.4.0] - 2025-04-11

### Added
- Support for SHA-256 hashes.
- Caching of missing avatars when no avatar is found in LDAP or Gravatar.

### Changed
- Upgraded Go toolchain to `1.24.2` and `golangci-lint` to `v2.0.2`.
- Updated `golangci-lint` configuration.

## [0.3.1] - 2022-02-20

### Changed
- Improved test coverage.

## [0.3.0] - 2022-02-20

### Added
- Support for PNG avatars with a transparent background when cached from Gravatar.
- Automatic cache removal of a user's avatar when the user is removed from LDAP.
- Automatic cache updates over time when an avatar changes in LDAP.
- Concurrent request handling via mutex synchronization.

## [0.2.0] - 2022-02-18

### Added
- Full compatibility with Gravatar URLs.
- Avatar resizing.
- Startup scan of LDAP to preload and cache all available avatars.
- LDAP-first avatar lookup.
- Avatar caching from Gravatar.
- Hardcoded default fallback avatar when no avatar is found in LDAP or Gravatar.
