package recrawlfrontier

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestFailedScheduleClearPreservesObservationWatermark(t *testing.T) {
	for _, test := range []struct {
		name  string
		at    time.Time
		id    string
		clear bool
	}{
		{"older time", testBase.Add(-time.Second), "z", false},
		{"lower ID", testBase, "a", false},
		{"equal", testBase, "middle", true},
		{"higher ID", testBase, "z", true},
		{"newer time", testBase.Add(time.Second), "a", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			checkFailedScheduleClear(t, test.at, test.id, test.clear)
		})
	}
}

func checkFailedScheduleClear(t *testing.T, at time.Time, id string, clear bool) {
	t.Helper()
	frontier, engine := boundFrontier(t)
	if err := frontier.BindHTTPValidators(
		t.Context(),
		validatedPageURL,
		usableBinding(),
		testBase,
		"middle",
	); err != nil {
		t.Fatal(err)
	}
	before := readAdaptiveRecord(t, engine, validatedPageURL)
	raw := storedScheduleBytes(t, engine)
	if err := frontier.ClearFailedScheduleValidators(
		t.Context(),
		validatedPageURL,
		at,
		id,
	); err != nil {
		t.Fatal(err)
	}
	if !clear {
		if after := storedScheduleBytes(t, engine); !bytes.Equal(after, raw) {
			t.Fatalf("older failure changed schedule: %s", after)
		}
		return
	}
	after := readAdaptiveRecord(t, engine, validatedPageURL)
	before.ValidatorBinding = nil
	if after != before {
		t.Fatalf("cleared schedule = %+v, want %+v", after, before)
	}
	cleared := storedScheduleBytes(t, engine)
	if err := frontier.ClearFailedScheduleValidators(
		t.Context(),
		validatedPageURL,
		at,
		id,
	); err != nil {
		t.Fatal(err)
	}
	if after := storedScheduleBytes(t, engine); !bytes.Equal(after, cleared) {
		t.Fatalf("repeated clear changed schedule: %s", after)
	}
}

func TestFailedScheduleClearPreservesLegacyBindingWatermark(t *testing.T) {
	frontier, engine := legacyBoundFrontier(t)
	before := readAdaptiveRecord(t, engine, validatedPageURL)
	raw := storedScheduleBytes(t, engine)
	if err := frontier.ClearFailedScheduleValidators(
		t.Context(),
		validatedPageURL,
		testBase.Add(-time.Second),
		"z",
	); err != nil {
		t.Fatal(err)
	}
	if after := storedScheduleBytes(t, engine); !bytes.Equal(after, raw) {
		t.Fatalf("older failure changed legacy schedule: %s", after)
	}
	if err := frontier.ClearFailedScheduleValidators(
		t.Context(),
		validatedPageURL,
		testBase.Add(time.Hour),
		"new",
	); err != nil {
		t.Fatal(err)
	}
	after := readAdaptiveRecord(t, engine, validatedPageURL)
	before.ObservedAt = before.ValidatorBinding.ObservedAt
	before.ValidatorBinding = nil
	if after != before || !after.ObservedAt.Equal(testBase) || after.ObservationID != "" {
		t.Fatalf("cleared legacy schedule = %+v, want %+v", after, before)
	}
}

func TestFailedScheduleClearDoesNotCreateSchedule(t *testing.T) {
	frontier, engine := openCtrlFrontier(t)
	if err := frontier.ClearFailedScheduleValidators(
		t.Context(),
		validatedPageURL,
		testBase,
		"new",
	); err != nil {
		t.Fatal(err)
	}
	if len(engine.buckets[recordBucket]) != 0 {
		t.Fatalf("clear created a schedule: %v", engine.buckets[recordBucket])
	}
}

func TestFailedScheduleClearReportsStorageErrors(t *testing.T) {
	t.Run("read", func(t *testing.T) {
		frontier, engine := boundFrontier(t)
		engine.seed(recordBucket, hashKey(t, validatedPageURL), []byte("not json"))
		err := frontier.ClearFailedScheduleValidators(
			t.Context(),
			validatedPageURL,
			testBase,
			"new",
		)
		if err == nil || !strings.Contains(err.Error(), "read recrawl record") {
			t.Fatalf("read error = %v", err)
		}
	})
	t.Run("write", func(t *testing.T) {
		frontier, engine := boundFrontier(t)
		before := storedScheduleBytes(t, engine)
		engine.failPut[recordBucket] = true
		err := frontier.ClearFailedScheduleValidators(
			t.Context(),
			validatedPageURL,
			testBase,
			"new",
		)
		if err == nil || !strings.Contains(err.Error(), "write recrawl record") {
			t.Fatalf("write error = %v", err)
		}
		if after := storedScheduleBytes(t, engine); !bytes.Equal(after, before) {
			t.Fatalf("failed clear changed schedule: %s", after)
		}
	})
}
