package frontiercheckpoint

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

func TestCompactionAdmissionAcceptsAnEmptySourceAndRefusesANegativeSize(t *testing.T) {
	for _, testCase := range []struct {
		size   int64
		copies int
	}{{size: 0, copies: 1}, {size: -1}} {
		copies := 0
		err := copyFrontierStateWithAdmission(
			"source",
			"copy",
			allowFrontierStateMaintenance{},
			frontierStateCompactionFilesystem{
				inspect: func(string) (os.FileInfo, error) {
					return frontierStateSizedInfo{size: testCase.size}, nil
				},
				copy: func(string, string) error {
					copies++

					return nil
				},
			},
		)
		if copies != testCase.copies || (err == nil) != (testCase.copies == 1) {
			t.Fatalf("size %d: copies = %d, error = %v", testCase.size, copies, err)
		}
	}
}

func TestOpenWithoutAMaximumNeverReportsAFullFrontierState(t *testing.T) {
	checkpoint, err := Open(testCheckpointPath(t))
	if err != nil {
		t.Fatalf("open frontier checkpoint: %v", err)
	}
	t.Cleanup(func() { _ = checkpoint.Close() })
	if err := checkpoint.stateGrowth.CheckGrowth(); err != nil {
		t.Fatalf("growth without a maximum = %v", err)
	}
}

func TestFailedCompactionIsReportedAsNotInstalled(t *testing.T) {
	output := capturedFrontierLog(t)
	reportFrontierStateCompaction("frontier.db", 1, frontierStateCompaction{}, errors.New("copy"))
	if !strings.Contains(output.String(), `"installed":false`) {
		t.Fatalf("failed compaction report = %q", output.String())
	}
}

func TestCompactionReportsOnlyReclaimedBytes(t *testing.T) {
	for _, testCase := range []struct {
		after int64
		want  string
	}{{after: 40, want: `"reclaimedBytes":60`}, {after: 130, want: `"reclaimedBytes":0`}} {
		output := capturedFrontierLog(t)
		reportFrontierStateCompaction("frontier.db", 1, frontierStateCompaction{
			beforeBytes: 100,
			afterBytes:  testCase.after,
			installed:   true,
		}, nil)
		if !strings.Contains(output.String(), testCase.want) {
			t.Fatalf("after %d: report = %q", testCase.after, output.String())
		}
	}
}

func TestCompactionReadsASourceThatAnotherReaderHolds(t *testing.T) {
	path := testCheckpointPath(t)
	writeRawCheckpoint(t, path, initializeSchema)
	reader, err := bolt.Open(path, 0o600, &bolt.Options{ReadOnly: true, Timeout: time.Second})
	if err != nil {
		t.Fatalf("open read-only frontier state: %v", err)
	}
	t.Cleanup(func() { _ = reader.Close() })
	if err := copyCompactedFrontierState(path, path+".copy"); err != nil {
		t.Fatalf("compact a source with a reader: %v", err)
	}
}
