# 0044. Alpine browser crawler runtime

Date: 2026-07-11

## Status

Accepted

## Context

The crawler container needs Firefox ESR for its optional Marionette slow path,
CA trust roots for TLS, fonts for stable page rendering, and the `nice` and
`ionice` commands used by its entrypoint. The Debian 13 runtime accumulated
unfixed HIGH and CRITICAL findings in packages unrelated to the static Go
crawler binary, so it could not pass the mandatory image gate.

## Decision

Use the Docker Official Image `alpine:3.24.1`, pinned to manifest digest
`sha256:28bd5fe8b56d1bd048e5babf5b10710ebe0bae67db86916198a6eec434943f8b`,
for the crawler runtime. Install the Alpine v3.24 packages
`firefox-esr=140.12.0-r0`, `ca-certificates=20260611-r0`, and
`font-liberation=2.1.5-r2`. Explicitly select `libcrypto3=3.5.8-r0` and
`libssl3=3.5.8-r0` so browser dependencies cannot retain the vulnerable
OpenSSL 3.5.7 packages inherited from the pinned base. These versions are
available for both release architectures, `amd64` and `arm64`.

Maintenance update, 2026-10-07: the current package pins are
`ca-certificates=20260909-r0`, `libcrypto3=3.5.9-r0`, `libssl3=3.5.9-r0`, and
`pcre2=10.49-r0`. PCRE2 addresses CVE-2026-103111; the OpenSSL revisions replace
pins no longer present in the Alpine package index. The complete pinned package
set resolves on both release architectures. The runtime base and service layout
remain as decided above.

Maintenance update, 2026-10-30: `ca-certificates=20261020-r0` and
`libexpat=2.9.0-r0` replace pins no longer present in the Alpine package index.
libexpat 2.9.0 addresses CVE-2026-102633 and CVE-2026-77214. The complete pinned
package set resolves on both release architectures.

Maintenance update, 2026-11-23: `firefox-esr=153.7.0-r0`,
`libcrypto3=3.5.9-r1`, and `libssl3=3.5.9-r1` replace pins no longer present in
the Alpine package index, and `libxml2=2.13.9-r3` addresses CVE-2026-86144. The
complete pinned package set resolves on both release architectures.

Maintenance update, 2026-12-02: `libcrypto3=3.5.10-r0`, `libssl3=3.5.10-r0`,
`libxml2=2.13.9-r5`, and BusyBox `1.37.0-r32` with `busybox-binsh` and
`ssl_client` address HIGH advisories in the earlier revisions.
`libexpat=2.11.0-r0` replaces a pin no longer present in the Alpine package
index. The complete pinned package set resolves on both release architectures.

Maintenance update, 2026-12-03: `firefox-esr=153.8.0-r0` replaces a pin no
longer present in the Alpine package index. Firefox ESR 153.8 corrects the
high-impact advisories of MFSA 2026-133. The complete pinned package set
resolves on both release architectures.

Maintenance update, 2026-12-11: `dbus-libs=1.16.6-r0` and
`sqlite-libs=3.54.1-r0` address HIGH advisories in the earlier revisions of
these browser dependencies. The complete pinned package set resolves on both
release architectures.

Maintenance update, 2026-12-21: BusyBox `1.37.0-r35` with `busybox-binsh` and
`ssl_client`, `sqlite-libs=3.54.1-r1`, and `cups-libs=2.4.21-r0` address HIGH
advisories in the earlier revisions. `firefox-esr=153.9.0-r0` replaces a pin no
longer present in the Alpine package index. The complete pinned package set
resolves on both release architectures.

Alpine Linux is distributed under multiple open-source licenses. Firefox ESR is
MPL-2.0 with GPL and LGPL components, CA certificates are MPL-2.0 and MIT, and
Liberation fonts are OFL-1.1. The statically linked Go crawler remains unchanged.

## Alternatives

Keeping Debian 13 was rejected because its current package tree fails the
mandatory HIGH/CRITICAL scan with no fixed package versions available. Debian
12 reduces but does not eliminate those findings. Removing Firefox was rejected
because it would remove the container's supported browser fallback. Copying
browser files into a package-less image was rejected because it would hide
vulnerability inventory from scanners.

## Consequences

The crawler keeps the same binary path, non-root UID, entrypoint, Firefox
discovery, browser policy, and operator configuration. The image uses musl and
BusyBox for its runtime utilities, while the crawler itself remains a static
CGO-disabled binary. Package and base updates are explicit source changes and
must pass the image scan and container e2e suite.

## Sources

- [Alpine Docker Official Image](https://hub.docker.com/_/alpine)
- [Alpine Firefox ESR package](https://pkgs.alpinelinux.org/package/v3.24/community/x86_64/firefox-esr)
- [Alpine OpenSSL package](https://pkgs.alpinelinux.org/package/v3.24/main/aarch64/libcrypto3)
- [Alpine Firefox installation](https://wiki.alpinelinux.org/wiki/Firefox)
- [OpenSSL 3.5 vulnerability history](https://www.openssl-library.org/news/vulnerabilities-3.6/)
