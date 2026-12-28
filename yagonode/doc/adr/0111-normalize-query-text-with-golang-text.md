# 0111. Normalize query text with golang.org/x/text

Date: 2026-12-28

## Status

Accepted

## Context

A quoted phrase, a joined word, or an exact technical term must match the same text in another Unicode form.
A page can contain a letter with a combining mark, and the query can contain the composed letter.
A page can also contain full-width letters or digits.
The Go standard library has no Unicode normalization.
The node already links `golang.org/x/text` through its index and its host name conversion.

## Decision

Use `golang.org/x/text/unicode/norm` as a direct dependency of `yagonode`.
Convert the query condition and the compared text to the NFKC form before the comparison.
Keep the pinned version `v0.44.0`, which was an indirect dependency before.
Permit the package only in the component that compares query text.

## Alternatives considered

- Compare the text without normalization. A query then misses equal words in another Unicode form.
- Write a conversion table in this repository. The table needs an update for each Unicode version.
- Use the token filters of the search index. They remove punctuation that exact technical terms need.

## Consequences

The module graph and the pinned version do not change.
The node binary already contains the package.
A new version of the package can change the normalization of new Unicode characters.
Stored documents and index entries keep their original text.

## References

- [Unicode Standard Annex 15](https://unicode.org/reports/tr15/)
- [Go package norm](https://pkg.go.dev/golang.org/x/text/unicode/norm)
