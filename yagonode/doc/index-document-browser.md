# Index document browser

Open **Admin → Index**.
The document browser shows up to 50 stored documents.
Use **URL contains** or **Domain** to filter the list.
The displayed rows are sorted by their indexing time.
A sampled list is not a complete list of matching documents.

## Scan limits

Each browse has a one-second budget for scan admission and cooperative document scanning.
An earlier request deadline takes precedence.
An unfiltered browse stops when it has 50 documents.
A filtered browse also has a document-visit limit.
The browser marks a list as sampled when that limit stops the scan.

A background document scan can hold the shared scan admission.
The browser waits only within its budget instead of waiting for that complete scan.
The background scan continues.

## Unavailable and partial results

If scanning fails or its budget expires, the browser shows an unavailable notice.
Documents collected before the failure remain visible as a partial list.
An unavailable list does not mean that no documents match.
An empty sampled list states that no matches were found in the scanned sample.
Documents outside that sample can still match.
A completed empty scan shows **No documents match** without an unavailable notice.

Refresh the page to try again.
Use a more specific filter when a sampled list does not contain the required document.

## Timing limits

The browse budget does not set a deadline for the complete Index page.
Other Index sections collect their own data.
An operating-system storage operation that does not observe cancellation can exceed the browse budget.
