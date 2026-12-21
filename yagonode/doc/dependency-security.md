# Dependency security

Source, package, and container builds require Go 1.26.12. This includes the `net/http`
corrections described in [GO-2026-7037](https://pkg.go.dev/vuln/GO-2026-7037),
[GO-2026-7049](https://pkg.go.dev/vuln/GO-2026-7049), [GO-2026-7051](https://pkg.go.dev/vuln/GO-2026-7051),
and [GO-2026-7052](https://pkg.go.dev/vuln/GO-2026-7052), and the `mime/multipart` correction described in
[GO-2026-7039](https://pkg.go.dev/vuln/GO-2026-7039).
Both container builders pin the same multi-architecture toolchain image. This changes
neither stored data nor wire formats.

The node and crawler pin gRPC v1.83.2. This includes the receive-memory correction for fragmented HTTP/2
streams described in [the upstream gRPC advisory](https://github.com/grpc/grpc-go/security/advisories/GHSA-vp52-pcj8-j9qc).
It also includes the missing-authority-header correction associated with an xDS
routing panic in [GO-2026-6443](https://pkg.go.dev/vuln/GO-2026-6443).

The node and isolated end-to-end test graphs pin x/crypto v0.60.0, which includes the authentication
restriction correction described in [GO-2026-6303](https://pkg.go.dev/vuln/GO-2026-6303)
and removes the unmaintained OpenPGP packages described in [GO-2026-5932](https://pkg.go.dev/vuln/GO-2026-5932).

The node, crawler, crawl contract, and isolated end-to-end test graphs pin x/net v0.64.0. This includes the HTML
text-node coalescing correction described in [GO-2026-6860](https://pkg.go.dev/vuln/GO-2026-6860), the raw-text
namespace rendering correction described in [GO-2026-6866](https://pkg.go.dev/vuln/GO-2026-6866), and the IDNA and
proxy trailer corrections described in [GO-2026-7051](https://pkg.go.dev/vuln/GO-2026-7051) and
[GO-2026-7052](https://pkg.go.dev/vuln/GO-2026-7052).

The node, crawler, and isolated end-to-end test graphs pin klauspost/compress v1.20.2, which includes the dictionary
integer-overflow correction described in [GO-2026-5841](https://pkg.go.dev/vuln/GO-2026-5841) and the two-block
frame panic correction described in [GO-2026-6865](https://pkg.go.dev/vuln/GO-2026-6865). Values the node stored
with the earlier release remain readable, and the earlier release reads values written with this one.

The crawler container pins its existing `libblkid` and `libmount` dependencies
to Alpine `2.42.3-r1`, addressing the util-linux advisories reported against their
earlier package revision. It also pins the existing libexpat library to
`2.11.0-r0`. The earlier `2.10.0-r0` pin corrected the NULL pointer dereference reported as
CVE-2026-117610 and CVE-2026-118370 against `2.9.0-r0`, and refreshes the CA certificates package to `20261020-r0`.
The crawler image pins PCRE2 to `10.49-r0`, addressing CVE-2026-103111 in
its earlier runtime package. [PCRE2 10.49](https://github.com/PCRE2Project/pcre2/releases/tag/pcre2-10.49)
corrects an out-of-bounds write under specific JIT stack conditions; no exploit
in this project's deployment was established. The existing OpenSSL runtime pins
are `3.5.10-r0`, which corrects CVE-2026-107494 and CVE-2026-124709 against
`3.5.9-r1`. Both architectures of the same Alpine release publish this revision.
The crawler image pins musl and musl-utils to `1.2.6-r3`, which corrects the
regcomp integer overflow reported as CVE-2026-107891 against `1.2.6-r2`, and
zlib to `1.4-r0`, which corrects the gz_vacate heap buffer overflow reported as
CVE-2026-85091 against `1.3.2-r0`.

The crawler image pins libxml2 to `2.13.9-r5`. This revision corrects
CVE-2026-86144 against `2.13.9-r2`, and CVE-2026-86138, CVE-2026-86139,
CVE-2026-86140, CVE-2026-86142, CVE-2026-86143, and CVE-2026-11979 against
`2.13.9-r3`.

The crawler image pins BusyBox, `busybox-binsh`, and `ssl_client` to
`1.37.0-r35`. This revision corrects CVE-2026-140044 against `1.37.0-r31`.
It also corrects CVE-2026-38754 and CVE-2026-124747 against `1.37.0-r32`.

The crawler image pins the browser dependencies `dbus-libs` to `1.16.6-r0`,
`sqlite-libs` to `3.54.1-r1`, and `cups-libs` to `2.4.21-r0`. The D-Bus
revision corrects CVE-2026-143951 against `1.16.2-r2`. The SQLite revision
corrects CVE-2026-119373, CVE-2026-119374, and CVE-2026-119379 against
`3.53.4-r0`, and CVE-2026-119586 against `3.54.1-r0`. The CUPS revision
corrects CVE-2026-55453 against `2.4.19-r1`.

Bare-metal installations receive host-library fixes
through their operating system's security updates.

These pins describe the current source tree. A release must contain these pins
to carry the corrections; upgrade both binaries from the same verified release.
Runtime authentication, crawl authorization, and YaCy
wire contracts continue to apply. Source and container scans reject blocking
dependency advisories; the normal verification gate also checks reachable Go
vulnerabilities and node-crawler transport behavior.
