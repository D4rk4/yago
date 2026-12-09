package frontiercheckpoint

import (
	"bytes"
	"encoding/binary"
	"fmt"

	bolt "go.etcd.io/bbolt"
)

type pendingPageDepthEntry struct {
	url      string
	sequence uint64
}

type pendingPageDepthScan struct {
	pages    []pendingPageDepthEntry
	after    []byte
	complete bool
	scanned  int
}

func pendingPageURLsBeyondDepth(
	bucket *bolt.Bucket,
	prefix []byte,
	after []byte,
	maximumDepth int,
) (pendingPageDepthScan, error) {
	scan := pendingPageDepthScan{after: after}
	cursor := bucket.Cursor()
	start := prefix
	if after != nil {
		start = append(bytes.Clone(after), 0)
	}
	key, encoded := cursor.Seek(start)
	for key != nil && bytes.HasPrefix(key, prefix) && scan.scanned < pendingPageBudgetBatchSize &&
		len(scan.pages) < pendingPageBudgetBatchSize {
		if len(key) != len(prefix)+8 {
			return pendingPageDepthScan{}, fmt.Errorf(
				"%w: invalid outstanding page key",
				ErrCorruptCheckpoint,
			)
		}
		var page Page
		if err := decodeRow("page", encoded, &page); err != nil {
			return pendingPageDepthScan{}, err
		}
		if err := validatePages([]Page{page}); err != nil {
			return pendingPageDepthScan{}, fmt.Errorf(
				"%w: persisted page is invalid",
				ErrCorruptCheckpoint,
			)
		}
		scan.after = bytes.Clone(key)
		scan.scanned++
		if page.Depth > maximumDepth {
			scan.pages = append(scan.pages, pendingPageDepthEntry{
				url:      page.URL,
				sequence: binary.BigEndian.Uint64(key[len(prefix):]),
			})
		}
		key, encoded = cursor.Next()
	}
	scan.complete = key == nil || !bytes.HasPrefix(key, prefix)

	return scan, nil
}
