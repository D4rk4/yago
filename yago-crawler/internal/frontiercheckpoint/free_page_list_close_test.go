package frontiercheckpoint

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

func capturedFrontierLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	return &output
}

func requireUnlockedFrontierState(t *testing.T, path string) {
	t.Helper()
	database, err := bolt.Open(path, 0o600, frontierStateDatabaseOptions())
	if err != nil {
		t.Fatalf("frontier state stayed open: %v", err)
	}
	if err := database.Close(); err != nil {
		t.Fatalf("close frontier state: %v", err)
	}
}

func TestCloseReportsAFreePageListThatItCannotSave(t *testing.T) {
	path := testCheckpointPath(t)
	writeRawCheckpoint(t, path, initializeSchema)
	database, err := bolt.Open(path, 0o600, &bolt.Options{ReadOnly: true})
	if err != nil {
		t.Fatalf("open read-only frontier state: %v", err)
	}
	checkpoint := &FrontierCheckpoint{database: database}
	refused := database.Update(func(*bolt.Tx) error { return nil })
	output := capturedFrontierLog(t)
	if err := checkpoint.Close(); refused == nil || !errors.Is(err, refused) {
		t.Fatalf("close error = %v", err)
	}
	if !strings.Contains(output.String(), `"level":"WARN"`) ||
		!strings.Contains(output.String(), msgStateFreePageListNotSaved) {
		t.Fatalf("close warning = %q", output.String())
	}
	requireUnlockedFrontierState(t, path)
}

func TestFailedFreePageListSaveStillClosesAndJoinsBothErrors(t *testing.T) {
	path := testCheckpointPath(t)
	writeRawCheckpoint(t, path, initializeSchema)
	database, err := bolt.Open(path, 0o600, frontierStateDatabaseOptions())
	if err != nil {
		t.Fatalf("open frontier state: %v", err)
	}
	saveFailure := errors.New("save failed")
	closeFailure := errors.New("close failed")
	output := capturedFrontierLog(t)
	err = closeFrontierStateDatabaseWithOperations(database, frontierStateCloseOperations{
		saveFreePageList: func(*bolt.DB) error { return saveFailure },
		close: func(database *bolt.DB) error {
			return errors.Join(database.Close(), closeFailure)
		},
	})
	if !errors.Is(err, saveFailure) || !errors.Is(err, closeFailure) {
		t.Fatalf("close error = %v", err)
	}
	if !strings.Contains(output.String(), msgStateFreePageListNotSaved) {
		t.Fatalf("close warning = %q", output.String())
	}
	requireUnlockedFrontierState(t, path)
}

func TestCloseWithoutASaveFailureLogsNoWarning(t *testing.T) {
	output := capturedFrontierLog(t)
	open := openTestCheckpoint(t, testCheckpointPath(t))
	if err := open.Close(); err != nil {
		t.Fatalf("close checkpoint: %v", err)
	}
	closedBelow := openTestCheckpoint(t, testCheckpointPath(t))
	if err := closedBelow.database.Close(); err != nil {
		t.Fatalf("close underlying database: %v", err)
	}
	if err := closedBelow.Close(); err != nil {
		t.Fatalf("close checkpoint after underlying close: %v", err)
	}
	if strings.Contains(output.String(), msgStateFreePageListNotSaved) {
		t.Fatalf("unexpected close warning = %q", output.String())
	}
}

func TestFailedStartupLeaseReleaseSavesTheFreePageList(t *testing.T) {
	path := testCheckpointPath(t)
	checkpoint := openTestCheckpoint(t, path)
	admitFrontierPages(t, checkpoint, "released")
	copyPath := unclosedCopy(t, path)
	releaseFailure := errors.New("release failed")
	database, err := openFrontierStateDatabaseWithStartup(
		copyPath,
		0,
		nil,
		func(_ string, _ time.Duration, operation func() error) error {
			return errors.Join(operation(), releaseFailure)
		},
		bolt.Open,
	)
	if database != nil || !errors.Is(err, releaseFailure) {
		t.Fatalf("database after release failure = %v, %v", database, err)
	}
	if freePageListPage(t, copyPath) == noFreePageList {
		t.Fatal("abandoned open left no free page list")
	}
}

func TestOpenReportsOnlyASlowFrontierState(t *testing.T) {
	cases := []struct {
		name     string
		duration time.Duration
		reports  int
	}{
		{name: "quick", duration: time.Millisecond},
		{name: "threshold", duration: 10 * time.Second},
		{name: "slow", duration: 10*time.Second + time.Millisecond, reports: 1},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			previous := frontierStateOpenClock
			t.Cleanup(func() { frontierStateOpenClock = previous })
			moment := time.Unix(0, 0)
			frontierStateOpenClock = func() time.Time {
				moment = moment.Add(testCase.duration)

				return moment
			}
			output := capturedFrontierLog(t)
			openTestCheckpoint(t, testCheckpointPath(t))
			if reports := strings.Count(
				output.String(),
				msgStateOpenSlow,
			); reports != testCase.reports {
				t.Fatalf("slow open reports = %d, want %d: %q",
					reports, testCase.reports, output.String())
			}
			if testCase.reports > 0 &&
				(!strings.Contains(output.String(), `"level":"WARN"`) ||
					!strings.Contains(output.String(), `"elapsedMs":10001`)) {
				t.Fatalf("slow open warning = %q", output.String())
			}
		})
	}
}

func TestFailedSlowOpenIsNotReportedAsASlowOpen(t *testing.T) {
	previous := frontierStateOpenClock
	t.Cleanup(func() { frontierStateOpenClock = previous })
	moment := time.Unix(0, 0)
	frontierStateOpenClock = func() time.Time {
		moment = moment.Add(time.Minute)

		return moment
	}
	output := capturedFrontierLog(t)
	refused := errors.New("open failed")
	database, err := openFrontierStateDatabaseWithStartup(
		"frontier.db",
		0,
		nil,
		func(_ string, _ time.Duration, operation func() error) error { return operation() },
		func(string, os.FileMode, *bolt.Options) (*bolt.DB, error) { return nil, refused },
	)
	if database != nil || !errors.Is(err, refused) {
		t.Fatalf("failed open = %v, %v", database, err)
	}
	if strings.Contains(output.String(), msgStateOpenSlow) {
		t.Fatalf("failed open reported as slow open: %q", output.String())
	}
}
