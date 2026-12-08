package frontiercheckpoint

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"

	bolt "go.etcd.io/bbolt"
)

var errRetiredHostPassUnchanged = errors.New("retired host pass chunk is unchanged")

type retiredHostPass struct {
	transition retiredHostTransition
	after      uint64
	done       bool
}

type retiredHostPassChunk struct {
	hosts    map[string]hostRecord
	pageURLs map[string][]string
	cursor   uint64
	atEnd    bool
}

func (checkpoint *FrontierCheckpoint) resumeRetiredHostTransition(
	ctx context.Context,
	transition retiredHostTransition,
) error {
	pass := retiredHostPass{transition: transition}
	for !pass.done {
		if err := checkpoint.resumeRetiredHostPassChunk(ctx, &pass); err != nil {
			return err
		}
	}

	return nil
}

func (checkpoint *FrontierCheckpoint) resumeRetiredHostPassChunk(
	ctx context.Context,
	pass *retiredHostPass,
) error {
	err := checkpoint.boundedWriteTransaction(ctx, pass.apply)
	if errors.Is(err, errRetiredHostPassUnchanged) {
		return nil
	}

	return err
}

func (pass *retiredHostPass) apply(transaction *bolt.Tx) error {
	record, found, err := readRunRecord(transaction, pass.transition.provenance)
	if err != nil {
		return err
	}
	if !found || record.Completed || record.Cancelled || record.Deleting {
		pass.done = true

		return errRetiredHostPassUnchanged
	}
	buckets, err := loadCheckpointBuckets(transaction)
	if err != nil {
		return err
	}
	chunk, err := pass.scan(buckets, record.NextSequence)
	if err != nil {
		return err
	}
	pass.after = chunk.cursor
	pass.done = chunk.atEnd
	if !chunk.changesState() {
		return errRetiredHostPassUnchanged
	}
	if err := removeRetiredHostPassPages(
		buckets,
		pass.transition.prefix,
		chunk,
		&record,
	); err != nil {
		return err
	}
	markCompletion(&record, buckets.pages, pass.transition.prefix)

	return writeRunRecord(transaction, pass.transition.provenance, record)
}

func (pass *retiredHostPass) scan(
	buckets checkpointBuckets,
	nextSequence uint64,
) (retiredHostPassChunk, error) {
	hosts := make(map[string]hostRecord, len(pass.transition.hosts))
	start := uint64(math.MaxUint64)
	for _, host := range pass.transition.hosts {
		hostState, err := readHostRecord(buckets.hosts, pass.transition.prefix, host)
		if err != nil {
			return retiredHostPassChunk{}, err
		}
		if !hostState.Retired || hostState.RetirementScanned {
			continue
		}
		if hostState.RetirementCursor > nextSequence {
			return retiredHostPassChunk{}, fmt.Errorf(
				"%w: host retirement cursor exceeds run sequence",
				ErrCorruptCheckpoint,
			)
		}
		hosts[host] = hostState
		start = min(start, hostState.RetirementCursor)
	}
	if len(hosts) == 0 {
		return retiredHostPassChunk{cursor: pass.after, atEnd: true}, nil
	}
	pageURLs, cursor, atEnd, err := retiredHostPageChunk(
		buckets.pages,
		pass.transition.prefix,
		hosts,
		max(start, pass.after),
	)

	return retiredHostPassChunk{
		hosts:    hosts,
		pageURLs: pageURLs,
		cursor:   cursor,
		atEnd:    atEnd,
	}, err
}

func (chunk retiredHostPassChunk) changesState() bool {
	return len(chunk.pageURLs) > 0 || (chunk.atEnd && len(chunk.hosts) > 0)
}

func removeRetiredHostPassPages(
	buckets checkpointBuckets,
	prefix []byte,
	chunk retiredHostPassChunk,
	record *runRecord,
) error {
	removed := uint64(0)
	for host, pageURLs := range chunk.pageURLs {
		hostRemoved, err := removeHostPages(buckets, prefix, host, pageURLs)
		if err != nil {
			return err
		}
		removed += hostRemoved
	}
	if removed > record.Pending {
		return fmt.Errorf("%w: retired host pages exceed pending total", ErrCorruptCheckpoint)
	}
	record.Pending -= removed
	for host, hostState := range chunk.hosts {
		hostState.RetirementCursor = chunk.cursor
		hostState.RetirementScanned = chunk.atEnd
		if err := writeHostRecord(buckets.hosts, prefix, host, hostState); err != nil {
			return err
		}
	}

	return nil
}

func retiredHostPageChunk(
	pages *bolt.Bucket,
	prefix []byte,
	hosts map[string]hostRecord,
	after uint64,
) (map[string][]string, uint64, bool, error) {
	if after == math.MaxUint64 {
		return nil, after, true, nil
	}
	cursor := pages.Cursor()
	key, encoded := cursor.Seek(sequenceRowKey(prefix, after+1))
	pageURLs := make(map[string][]string)
	last := after
	scanned := 0
	for key != nil && bytes.HasPrefix(key, prefix) && scanned < retirementPagesPerTransaction {
		if len(key) != len(prefix)+8 {
			return nil, 0, false, fmt.Errorf(
				"%w: invalid outstanding page key",
				ErrCorruptCheckpoint,
			)
		}
		var page Page
		if err := decodeRow("page", encoded, &page); err != nil {
			return nil, 0, false, err
		}
		if err := validatePages([]Page{page}); err != nil {
			return nil, 0, false, fmt.Errorf("%w: persisted page is invalid", ErrCorruptCheckpoint)
		}
		last = binary.BigEndian.Uint64(key[len(prefix):])
		if _, retired := hosts[page.Host]; retired {
			pageURLs[page.Host] = append(pageURLs[page.Host], page.URL)
		}
		scanned++
		key, encoded = cursor.Next()
	}

	return pageURLs, last, key == nil || !bytes.HasPrefix(key, prefix), nil
}
