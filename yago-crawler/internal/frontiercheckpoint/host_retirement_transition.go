package frontiercheckpoint

import (
	"bytes"
	"context"
	"fmt"

	bolt "go.etcd.io/bbolt"
)

const retirementPagesPerTransaction = 256

type retiredHostTransition struct {
	provenance []byte
	prefix     []byte
	hosts      []string
}

type hostPageRemoval struct {
	provenance []byte
	prefix     []byte
	host       string
	generation uint64
	pageURLs   []string
}

func (checkpoint *FrontierCheckpoint) validateHostPages(
	ctx context.Context,
	provenance []byte,
	prefix []byte,
	host string,
	pageURLs []string,
) error {
	return checkpoint.readTransaction(ctx, func(transaction *bolt.Tx) error {
		record, err := requiredRunRecord(transaction, provenance)
		if err != nil {
			return err
		}
		buckets, err := loadCheckpointBuckets(transaction)
		if err != nil {
			return err
		}
		return validateHostPagesInTransaction(buckets, prefix, host, pageURLs, record.Pending)
	})
}

func validateHostPagesInTransaction(
	buckets checkpointBuckets,
	prefix []byte,
	host string,
	pageURLs []string,
	pending uint64,
) error {
	found := uint64(0)
	seen := make(map[string]struct{}, len(pageURLs))
	for _, pageURL := range pageURLs {
		if _, duplicate := seen[pageURL]; duplicate {
			continue
		}
		seen[pageURL] = struct{}{}
		row, present, err := findOutstandingPage(buckets, prefix, pageURL)
		if err != nil {
			return err
		}
		if !present {
			continue
		}
		if row.page.Host != host {
			return fmt.Errorf("%w: outstanding page identity mismatch", ErrCorruptCheckpoint)
		}
		found++
	}
	if found > pending {
		return fmt.Errorf("%w: dropped pages exceed pending total", ErrCorruptCheckpoint)
	}

	return nil
}

func (checkpoint *FrontierCheckpoint) removeHostPagesInChunks(
	ctx context.Context,
	removal hostPageRemoval,
) error {
	for start := 0; start < len(removal.pageURLs); start += retirementPagesPerTransaction {
		end := min(start+retirementPagesPerTransaction, len(removal.pageURLs))
		chunk := removal
		chunk.pageURLs = removal.pageURLs[start:end]
		current, err := checkpoint.removeHostPagesChunk(
			ctx,
			chunk,
		)
		if err != nil || !current {
			return err
		}
	}

	return nil
}

func (checkpoint *FrontierCheckpoint) removeHostPagesChunk(
	ctx context.Context,
	removal hostPageRemoval,
) (bool, error) {
	current := false
	err := checkpoint.boundedWriteTransaction(ctx, func(transaction *bolt.Tx) error {
		current = false
		record, err := requiredRunRecord(transaction, removal.provenance)
		if err != nil {
			return err
		}
		buckets, err := loadCheckpointBuckets(transaction)
		if err != nil {
			return err
		}
		hostState, err := readHostRecord(buckets.hosts, removal.prefix, removal.host)
		if err != nil {
			return err
		}
		if hostState.Generation != removal.generation || !hostState.Retired {
			return nil
		}
		current = true
		removed, err := removeHostPages(
			buckets,
			removal.prefix,
			removal.host,
			removal.pageURLs,
		)
		if err != nil {
			return err
		}
		if removed > record.Pending {
			return fmt.Errorf("%w: dropped pages exceed pending total", ErrCorruptCheckpoint)
		}
		record.Pending -= removed
		markCompletion(&record, buckets.pages, removal.prefix)

		return writeRunRecord(transaction, removal.provenance, record)
	})

	return current, err
}

func (checkpoint *FrontierCheckpoint) resumeRetiredHostTransitions(ctx context.Context) error {
	transitions, err := checkpoint.retiredHostTransitions(ctx)
	if err != nil {
		return err
	}
	for _, transition := range transitions {
		if err := checkpoint.resumeRetiredHostTransition(ctx, transition); err != nil {
			return err
		}
	}

	return nil
}

func (checkpoint *FrontierCheckpoint) retiredHostTransitions(
	ctx context.Context,
) ([]retiredHostTransition, error) {
	transitions := make([]retiredHostTransition, 0)
	err := checkpoint.readTransaction(ctx, func(transaction *bolt.Tx) error {
		var readErr error
		transitions, readErr = readRetiredHostTransitions(transaction)

		return readErr
	})

	return transitions, err
}

func readRetiredHostTransitions(transaction *bolt.Tx) ([]retiredHostTransition, error) {
	runs, err := schemaBucket(transaction, runsBucket)
	if err != nil {
		return nil, err
	}
	hosts, err := schemaBucket(transaction, hostsBucket)
	if err != nil {
		return nil, err
	}
	transitions := make([]retiredHostTransition, 0)
	err = runs.ForEach(func(provenance, encoded []byte) error {
		found, err := retiredHostTransitionsForRun(hosts, provenance, encoded)
		if err != nil {
			return err
		}
		transitions = append(transitions, found...)

		return nil
	})
	if err != nil {
		return nil, wrapDatabaseError("iterate frontier checkpoint runs", err)
	}

	return transitions, nil
}

func retiredHostTransitionsForRun(
	hosts *bolt.Bucket,
	provenance []byte,
	encoded []byte,
) ([]retiredHostTransition, error) {
	var record runRecord
	if err := decodeRow("run", encoded, &record); err != nil {
		return nil, err
	}
	if record.Completed || record.Cancelled || record.Deleting {
		return nil, nil
	}
	prefix, err := provenancePrefix(provenance)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid run provenance", ErrCorruptCheckpoint)
	}
	retiredHosts := make([]string, 0)
	cursor := hosts.Cursor()
	for key, value := cursor.Seek(prefix); key != nil && bytes.HasPrefix(key, prefix); key, value = cursor.Next() {
		if len(key) == len(prefix) {
			return nil, fmt.Errorf("%w: empty host row", ErrCorruptCheckpoint)
		}
		var hostState hostRecord
		if err := decodeRow("host state", value, &hostState); err != nil {
			return nil, err
		}
		if hostState.Retired && !hostState.RetirementScanned {
			retiredHosts = append(retiredHosts, string(key[len(prefix):]))
		}
	}
	if len(retiredHosts) == 0 {
		return nil, nil
	}

	return []retiredHostTransition{{
		provenance: bytes.Clone(provenance),
		prefix:     bytes.Clone(prefix),
		hosts:      retiredHosts,
	}}, nil
}
