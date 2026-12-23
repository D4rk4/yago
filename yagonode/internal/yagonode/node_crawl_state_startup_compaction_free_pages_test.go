package yagonode

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	largeCrawlStateRows     = 1536
	roomyCrawlStateMaximum  = int64(4) << 30
	largeCrawlStateMinBytes = int64(64) << 20
)

func TestStartupCompactsLargeMostlyFreeCrawlStateBelowMaximum(t *testing.T) {
	path := filepath.Join(t.TempDir(), crawlBrokerStateFileName)
	writeCrawlRuntimeStateRows(t, path, largeCrawlStateRows, largeCrawlStateRows)
	before := requireLargeCrawlState(t, path)
	original := readCrawlRuntimeStateFile(t, path)

	disabled, err := compactCrawlRuntimeState(path, 0)
	if err != nil || disabled.installed {
		t.Fatalf("disabled maximum = %+v, %v", disabled, err)
	}
	if !bytes.Equal(original, readCrawlRuntimeStateFile(t, path)) {
		t.Fatal("disabled maximum changed the crawl state")
	}

	var output concurrentLogCapture
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	state, err := openCrawlRuntimeStateStorage(
		path,
		newCrawlStateGrowthAdmission(path, roomyCrawlStateMaximum, nil),
	)
	if err != nil {
		t.Fatalf("open mostly free crawl state: %v", err)
	}
	if err := state.Close(); err != nil {
		t.Fatalf("close crawl state: %v", err)
	}
	if after := crawlStateFileSize(t, path); after >= before {
		t.Fatalf("mostly free crawl state kept %d of %d bytes", after, before)
	}
	report := requireCompletedCrawlStateCompactionReport(t, output.String())
	if report.freePageShare < 0.5 || report.freePageShare >= 1 {
		t.Fatalf("reported free page share = %v", report.freePageShare)
	}
	if !report.freePageMeasured {
		t.Fatal("free page measure not reported")
	}
	if value := readRetainedCrawlRuntimeState(t, path); !bytes.Equal(value, []byte("live")) {
		t.Fatalf("retained value = %q", value)
	}
}

func TestStartupKeepsSmallMostlyFreeCrawlState(t *testing.T) {
	path := filepath.Join(t.TempDir(), crawlBrokerStateFileName)
	bloatCrawlRuntimeState(t, path)
	if size := crawlStateFileSize(t, path); size >= largeCrawlStateMinBytes {
		t.Fatalf("small crawl state fixture has %d bytes", size)
	}

	requireUnchangedCrawlState(t, path)
}

func TestStartupCompactionFreePageBoundaries(t *testing.T) {
	const floor = largeCrawlStateMinBytes
	for _, test := range []struct {
		name         string
		fileBytes    int64
		freeBytes    int64
		maximum      int64
		measured     bool
		installed    bool
		share        float64
		measuredFlag bool
	}{
		{"half free at floor", floor, floor / 2, roomyCrawlStateMaximum, true, true, 0.5, true},
		{"under half free", floor, floor/2 - 1, roomyCrawlStateMaximum, true, false, 0, true},
		{"under floor", floor - 1, floor - 1, roomyCrawlStateMaximum, false, false, 0, false},
		{"disabled maximum", floor, floor, 0, false, false, 0, false},
		{"maximum at floor skips the measure", floor, floor, floor, false, true, 0, false},
		{"maximum over floor skips the measure", floor + 1, floor / 2, floor + 1, false, true, 0, false},
		{"under maximum and floor", 7, 7, 8, false, false, 0, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			filesystem := crawlStateFreePageFilesystem(test.fileBytes, test.freeBytes, nil)
			measure := filesystem.measureFreePageBytes
			measured := false
			filesystem.measureFreePageBytes = func(path string) (int64, error) {
				measured = true

				return measure(path)
			}
			result, err := compactCrawlRuntimeStateWithFilesystem(
				crawlBrokerStateFileName,
				test.maximum,
				filesystem,
			)
			if err != nil || result.installed != test.installed {
				t.Fatalf("compaction = %+v, %v", result, err)
			}
			if measured != test.measured {
				t.Fatalf("free pages measured = %t, want %t", measured, test.measured)
			}
			if result.freePageMeasured != test.measuredFlag {
				t.Fatalf(
					"result.freePageMeasured = %t, want %t",
					result.freePageMeasured,
					test.measuredFlag,
				)
			}
			if result.installed && result.freePageShare != test.share {
				t.Fatalf("free page share = %v, want %v", result.freePageShare, test.share)
			}
		})
	}
}

func TestStartupCompactionMeasureFailureLeavesSizeTrigger(t *testing.T) {
	const floor = largeCrawlStateMinBytes
	var output concurrentLogCapture
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	filesystem := crawlStateFreePageFilesystem(floor, floor, errors.New("measure refused"))

	below, err := compactCrawlRuntimeStateWithFilesystem(
		crawlBrokerStateFileName,
		roomyCrawlStateMaximum,
		filesystem,
	)
	if err != nil || below.installed {
		t.Fatalf("compaction below maximum = %+v, %v", below, err)
	}
	if !below.freePageMeasured {
		t.Fatalf("measure attempt not recorded: %+v", below)
	}
	if !strings.Contains(output.String(), msgCrawlStateFreePageMeasureFailed) ||
		!strings.Contains(output.String(), `"level":"WARN"`) ||
		!strings.Contains(output.String(), "measure refused") {
		t.Fatalf("measure failure report = %q", output.String())
	}
	reached, err := compactCrawlRuntimeStateWithFilesystem(
		crawlBrokerStateFileName,
		floor,
		filesystem,
	)
	if err != nil || !reached.installed {
		t.Fatalf("compaction at maximum = %+v, %v", reached, err)
	}
	if reached.freePageMeasured {
		t.Fatalf("size trigger skipped the measure: %+v", reached)
	}
}

func TestStartupCompactionDoesNotInstallWhenSourceShrinksBelowFloor(t *testing.T) {
	const floor = largeCrawlStateMinBytes
	filesystem := crawlStateFreePageFilesystem(floor, floor, nil)
	inspect := filesystem.inspect
	filesystem.inspect = func(path string) (os.FileInfo, error) {
		_, err := inspect(path)
		if err != nil {
			return nil, err
		}

		return crawlStateSizedFileInfo{size: floor - 1}, nil
	}
	result, err := compactCrawlRuntimeStateWithFilesystem(
		crawlBrokerStateFileName,
		roomyCrawlStateMaximum,
		filesystem,
	)
	if err != nil || result.installed {
		t.Fatalf("compaction after the source shrank = %+v, %v", result, err)
	}
}

func TestMeasureCrawlRuntimeStateFreePageBytesReportsOpenFailure(t *testing.T) {
	freeBytes, err := measureCrawlRuntimeStateFreePageBytes(
		filepath.Join(t.TempDir(), "missing.db"),
	)
	if !errors.Is(err, os.ErrNotExist) || freeBytes != 0 {
		t.Fatalf("measure of missing crawl state = %d, %v", freeBytes, err)
	}
}

func TestCrawlStateCompactionReportsUnmeasuredFreePages(t *testing.T) {
	var output concurrentLogCapture
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	reportCrawlStateCompaction(
		crawlBrokerStateFileName,
		8,
		crawlStateCompaction{
			installed:        true,
			beforeBytes:      8,
			afterBytes:       8,
			freePageShare:    0,
			freePageMeasured: false,
		},
		nil,
	)
	if report := requireCompletedCrawlStateCompactionReport(
		t,
		output.String(),
	); report.freePageMeasured {
		t.Fatalf("size trigger reported a measure: %+v", report)
	}

	reportCrawlStateCompaction(
		crawlBrokerStateFileName,
		largeCrawlStateMinBytes,
		crawlStateCompaction{
			installed:        true,
			beforeBytes:      largeCrawlStateMinBytes,
			afterBytes:       1,
			freePageShare:    0,
			freePageMeasured: true,
		},
		nil,
	)
	if report := requireCompletedCrawlStateCompactionReport(
		t,
		output.String(),
	); !report.freePageMeasured {
		t.Fatalf("failed measure not reported as measured: %+v", report)
	}
}

func crawlStateFreePageFilesystem(
	fileBytes int64,
	freeBytes int64,
	measureFailure error,
) crawlStateCompactionFilesystem {
	return crawlStateCompactionFilesystem{
		remove: func(string) error { return os.ErrNotExist },
		inspect: func(string) (os.FileInfo, error) {
			return crawlStateSizedFileInfo{size: fileBytes}, nil
		},
		measureFreePageBytes: func(string) (int64, error) { return freeBytes, measureFailure },
		copy:                 func(string, string) error { return nil },
		replace:              func(string, string) error { return nil },
		syncDirectory:        func(string) error { return nil },
	}
}

type crawlStateCompactionLogReport struct {
	freePageShare    float64
	freePageMeasured bool
}

func requireCompletedCrawlStateCompactionReport(
	t *testing.T,
	logOutput string,
) crawlStateCompactionLogReport {
	t.Helper()
	var reports []crawlStateCompactionLogReport
	for line := range strings.Lines(logOutput) {
		var report struct {
			Message          string  `json:"msg"`
			FreePageShare    float64 `json:"freePageShare"`
			FreePageMeasured bool    `json:"freePageMeasured"`
		}
		if err := json.Unmarshal([]byte(line), &report); err != nil {
			t.Fatalf("decode log line %q: %v", line, err)
		}
		if report.Message == msgCrawlStateCompacted {
			reports = append(reports, crawlStateCompactionLogReport{
				freePageShare:    report.FreePageShare,
				freePageMeasured: report.FreePageMeasured,
			})
		}
	}
	if len(reports) == 0 {
		t.Fatalf("no completed compaction report in %q", logOutput)
	}

	return reports[len(reports)-1]
}

func requireLargeCrawlState(t *testing.T, path string) int64 {
	t.Helper()
	size := crawlStateFileSize(t, path)
	if size < largeCrawlStateMinBytes {
		t.Fatalf("large crawl state fixture has %d bytes", size)
	}

	return size
}

func requireUnchangedCrawlState(t *testing.T, path string) {
	t.Helper()
	original := readCrawlRuntimeStateFile(t, path)
	var output concurrentLogCapture
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	result, err := compactCrawlRuntimeState(path, roomyCrawlStateMaximum)
	if err != nil || result.installed {
		t.Fatalf("compaction = %+v, %v", result, err)
	}
	if strings.Contains(output.String(), msgCrawlStateFreePageMeasureFailed) {
		t.Fatalf("successful measure reported a failure: %q", output.String())
	}
	if !bytes.Equal(original, readCrawlRuntimeStateFile(t, path)) {
		t.Fatal("crawl state changed")
	}
}
