# Code-scanning review

This review covers the 21 open CodeQL alerts reported for `main` on December 3, 2026.
The analyzed source commit was `34cbc2ff8ab6662e406c7798b32d91997a2a4a31`.
The analyzer version was CodeQL 2.27.6 with the default query suite.

## Operator impact

Outbound node peer and seedlist HTTPS now verifies certificate chains and endpoint names.
This change does not alter crawler profile TLS policy.
An HTTPS seedlist with an untrusted or mismatched certificate fails.
Install the required certificate authority in the operating system trust store for a private certificate chain.
The certificate must also match the endpoint hostname or IP address.
Existing peer retries can still use advertised HTTP endpoints, including after certificate errors.
A peer with a self-signed certificate can therefore receive requests over plaintext HTTP instead of HTTPS.
Passive network observers can read those HTTP requests.
An attacker who disrupts HTTPS can also cause this existing fallback.
HTTPS preference does not require encryption or authenticate the YaCy peer identity.
This change retains the opportunistic transport policy for YaCy compatibility.

Broker-internal concurrency values outside the existing contract limits use the existing defaults before unsigned conversion.
Valid values remain unchanged.
The environment loader continues to reject invalid operator settings.
Suggestion timeout values are capped before duration conversion.
Extreme positive values now receive the existing ten-second maximum instead of immediate expiry.

## Outbound request controls

| Alerts | Assessment | Verification |
| --- | --- | --- |
| 2 | HTTPS certificate verification was disabled. The peer and seedlist clients now require trusted certificates with matching endpoint names. | `TestPreferredPeerClientsVerifyCertificates` accepts a trusted certificate and refuses untrusted certificates and incorrect names. `TestUntrustedPeerCertificateFallsBackToHTTP` preserves the documented HTTP fallback. |
| 12–15 | False positives. The node connects through its egress guard, which checks the resolved address before each connection. Environment proxies are disabled. | `TestAssembledEgressRejectsLoopbackAndIgnoresProxy` exercises all four assembled request surfaces. `TestAssembledEgressChecksRedirectsAndDNSChanges` tests allowed content, refused redirects, and changed DNS answers. |

The four request surfaces are seedlist refresh, fetch-on-extract, favicon retrieval, and image retrieval.
Private destinations are denied unless the operator enables LAN access or an applicable private CIDR allowlist entry.
Those opt-ins apply to the shared client, including fetch-on-extract and the image proxies.
Loopback and link-local destinations remain denied with either opt-in.
Redirects use the same connection guard.
The guard checks the concrete connection address, not only an earlier hostname lookup.

The assembled tests observe the production guard without replacing its decision.
They confirm that forbidden destinations and configured environment proxies receive no requests.
Allowed seedlist, extract, and image content remains usable.
The DNS test changes an answer between requests, not during a connection attempt.
The favicon test proves loopback and changed-DNS refusal, but does not exercise successful favicon retrieval or favicon redirects.
Existing favicon tests cover successful retrieval separately.
The allowed-origin test requires a private IPv4 interface and ran without skipping during this review.

## Portal script preservation

Alert 1 identified incomplete script-tag recognition in the visual editor.
The correction recognizes HTML tag delimiters, quoted attributes, and noncanonical closing tags.
Script blocks remain outside the visual canvas and return to the code editor byte-for-byte.
Custom elements with names that start with `script-` remain ordinary content.
This preservation step is not an HTML sanitizer.

The JavaScript regression tests exercise the actual designer script.
Local Chromium and Firefox checks confirm canvas isolation and exact source restoration.
CodeQL JavaScript reanalysis reports no alerts.
The initial correction retained a browser delay for repeated incomplete script starts.
A separate correction replaces that path with bounded source scanning, body splitting, and marker restoration.
Incomplete scripts or ambiguous markup keep the form in code mode without changing the template or CSS.

## Input bounds

| Alerts | Assessment | Verification |
| --- | --- | --- |
| 3, 6 | Internal concurrency validation lacked upper bounds. Both values now remain within 1–256 before unsigned conversion. CodeQL still reports these checked conversions. | `TestCrawlerControlDefaultsBoundConcurrency` covers valid boundaries, defaulting, and integer overflow. |
| 4, 5 | False positives. Existing process-rate and redirect bounds apply before unsigned conversion. | `TestCrawlerControlDefaultsNormalizeBootstrapValues` and `TestLoadCrawlConfigRejectsInvalidCrawlerRuntimeSettings`. |
| 7 | False positive. Request validation limits search chunks to 1–3 and extract or crawl chunks to 1–5. | `TestSearchEndpointRejectsBadRequests`, `TestExtractReferenceOptionValidation`, and `TestCrawlReferenceOptionValidation`. |
| 8 | False positive. Search result allocation accepts only 0–20 results. Zero results remain valid. | `TestResponseResultsRejectsBadLimit`, `TestSearchEndpointHandlesEmptyResultLimit`, and `TestSearchEndpointDistinguishesIncompleteEmptySearch`. |
| 9–11 | False positives. Crawl validation rejects nonpositive limits and caps positive limits at 200 before allocation. | `TestCrawlAcceptsBareHostAndCapsLargePositiveLimit`, `TestCrawlOptionsAndErrors`, and `TestMapRetainsOnlyTwoHundredBoundedURLs`. |
| 16 | False positive. Request headers, callback length, suggestion quantity, stored queries, and indexed titles bound the JSONP allocation. The conservative encoded size is below 1 MB. | `TestBuildServerBoundsRequestResources`, `TestSanitizeCallbackAcceptsOnlyBareIdentifiers`, `TestSuggestCountClampsToUpstreamBounds`, and `TestIndexSuggesterTruncatesLongTitle`. |

The suggestion-timeout regression is separate from alert 16.
`TestSuggestTimeoutClampsToUpstreamBounds` proves that normal values remain unchanged and extreme values receive the maximum.

## Cryptography

| Alerts | Assessment | Verification |
| --- | --- | --- |
| 17 | RC4 is weak. The read-only PDF reader retains it for existing PDF Standard Security files. It does not create encrypted documents. | `TestReadPDFDecryptsEmptyUserPasswordFixtures` and `TestReadPDFRefusesEncryptedFixturesItCannotOpen`. |
| 18, 19 | The password-hashing claim is a false positive. MD5 processes fixed empty-password padding and PDF security entries as the format requires. | `TestPDFDecryptedBodyRefusesHostileEncryptionDictionaries` and the encrypted PDF fixture tests. |
| 20 | False positive. SHA-256 verifies 32-byte cryptographically random session tokens and API-key secrets. Administrator passwords use salted Argon2id separately. | `TestAPIKeyStoreAuthenticateRejectsWrongSecret`, `TestAPIKeyStoreAuthenticateSucceedsWithoutTouchingLastUsed`, `TestHashAndVerifyPassword`, and `TestHashPasswordDistinctSalts`. |
| 21 | The password-hashing claim is a false positive. MD5 derives PDF object keys, including AES-128 object keys, as the format requires. | `TestPDFObjectKeyFollowsTheObjectNumberAndGeneration` and `TestPDFStandardSecurityDecryptedFollowsTheCryptMethod`. |

Encrypted PDFs must open with an empty user password and permit text extraction.
Documents that require a password or forbid extraction remain unreadable.
Unencrypted documents remain unchanged.
Legacy PDF encryption does not provide modern confidentiality.
Replacing the prescribed algorithms would break file compatibility without improving stored credential security.

## Verification

CodeQL 2.27.6 reanalysis reports zero JavaScript alerts and 19 Go alerts.
The script-tag and disabled-certificate-check alerts no longer occur.
The remaining Go alerts match the individual assessments above.
No new CodeQL finding was introduced.

`make verify` passes with Go 1.26.11 and `LC_ALL=C`.
All seven modules retain exact 100% statement coverage.
The gate includes race tests, deterministic test order shuffling, bounded fuzz tests, static checks, vulnerability checks, and builds.
The initial review used C ordering to prevent a locale-only difference in the NilAway comparison.
The diagnostic baseline remains unchanged.

The local node and crawler container test suites pass.
They cover Java YaCy interoperability, backup restoration, crawl ingestion, and independent node and crawler restarts.
Trivy 0.72.0 reports no HIGH or CRITICAL findings in the source or either candidate image.
Semgrep 1.168.0 reports no findings across the repository scan.
Chromium 148 and Firefox ESR 140.12 confirm the portal editor behavior.
The Node 24.15.0 regression command is `node --test yagonode/internal/adminui/portal_designer_test.js`.

## Review policy

No CodeQL rule is disabled by this change.
A retained alert requires an individual disposition with its supporting evidence.
The operator approved retention of RC4 for read-only legacy PDF compatibility.

## References

- [GitHub: Resolve code-scanning alerts](https://docs.github.com/en/code-security/how-tos/manage-security-alerts/manage-code-scanning-alerts/resolve-alerts)
- [Go TLS configuration](https://pkg.go.dev/crypto/tls#Config)
- [OWASP: SSRF prevention](https://cheatsheetseries.owasp.org/cheatsheets/Server_Side_Request_Forgery_Prevention_Cheat_Sheet.html)
- [ISO 32000-1, sections 7.6.2–7.6.3](https://opensource.adobe.com/dc-acrobat-sdk-docs/pdfstandards/PDF32000_2008.pdf)
- [OWASP: Server-side session token storage](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html#server-side-session-token-storage)
