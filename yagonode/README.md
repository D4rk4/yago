# Yago node

The node provides local search, YaCy peer exchange, a public portal, and a
Tavily-compatible API. Local search uses a document store and a full-text index.
The YaCy reverse word index is the peer exchange layer. External web search is
optional and is disabled by default.

## Search conditions

Put a phrase in quotes to require its words in order in one field. Use a minus
before a quoted phrase to exclude that phrase. Punctuation between adjacent
words is allowed. A negative joined token excludes the complete condition, not
its separate words. A sole one-character word remains searchable. Some
lowercase one-character words inside longer queries remain optional and do not
change ranking.

A positive `site:` selects the exact host and its `www.` form. A negative
`-site:` excludes the host family, including subdomains. Bare and `www.` forms
are equivalent for exclusions. Negative `inurl:`, `tld:`, `filetype:`,
`language:`, and `author:` modifiers exclude matching values. Unknown language
does not match a language exclusion. `-near` excludes the word `near`, and
`-/date` is ignored. An unclosed positive quote is not a phrase. An unclosed
negative quote excludes the remaining ordinary words.

Peer and web titles and snippets can confirm required conditions. Eligible peer
page checks can also confirm them from page text. A kept row does not prove that
a negative condition is absent from an unchecked body. A confirmed page can
produce a snippet from a different passage.

A lower-bound total states the minimum number of confirmed matches. Normal
lookahead is not a search failure. An empty conditional window that remains open
does not prove that no matches exist. A stop-word-only phrase can scan the whole
index and reach the search budget. Existing indexes do not need a rebuild for
these conditions.
