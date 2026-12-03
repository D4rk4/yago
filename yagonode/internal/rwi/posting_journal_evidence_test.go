package rwi

import (
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestPostingJournalZeroObservationTimeRemainsUnchanged(t *testing.T) {
	journal, engine := newJournalTest(t, journalLimitsForTest())
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	revision.Identity.ObservedAt = time.Time{}
	appendJournalTest(t, journal, revision, true)
	reopened := openJournalTest(t, engine, journalLimitsForTest())
	if found, err := reopened.Lookup(
		t.Context(),
		revision.Identity,
		revision.Fingerprint,
	); !found ||
		err != nil {
		t.Fatalf("zero-time lookup = %t, %v", found, err)
	}
	if got := journalRecordTest(t, reopened, revision.Identity.Owner).Revisions[0].Revision.Identity.ObservedAt; !got.IsZero() {
		t.Fatalf("zero time changed to %v", got)
	}
}

func TestPostingJournalRejectsPropertyCountBeforeSorting(t *testing.T) {
	limits := journalLimitsForTest()
	limits.recordBytes = 8192
	journal, _ := newJournalTest(t, limits)
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	for index := range 128 {
		revision.Postings[0].Properties[fmt.Sprintf("%05d", index)] = ""
	}
	if err := journal.Eligible(revision); err != nil {
		t.Fatalf("eligible properties: %v", err)
	}
	for index := 128; index < 40000; index++ {
		revision.Postings[0].Properties[fmt.Sprintf("%05d", index)] = ""
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	err := journal.Eligible(revision)
	runtime.ReadMemStats(&after)
	if !errors.Is(err, ErrPostingJournalIneligible) {
		t.Fatalf("oversized properties = %v", err)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 128<<10 {
		t.Fatalf("oversized properties allocated %d bytes before refusal", allocated)
	}
}

func TestPostingJournalRejectsOversizedPropertyKey(t *testing.T) {
	limits := journalLimitsForTest()
	journal, _ := newJournalTest(t, limits)
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	revision.Postings[0].Properties[strings.Repeat("z", limits.recordBytes)] = ""
	if inserted, err := journal.Append(
		t.Context(),
		revision,
	); inserted ||
		!errors.Is(err, ErrPostingJournalIneligible) {
		t.Fatalf("oversized property key = %t, %v", inserted, err)
	}
	if status := journalStatusTest(t, journal); status != (PostingJournalStatus{}) {
		t.Fatalf("oversized property changed status = %+v", status)
	}
	delete(revision.Postings[0].Properties, strings.Repeat("z", limits.recordBytes))
	appendJournalTest(t, journal, revision, true)
}

func TestPostingJournalEligibilityReservesProgressBytes(t *testing.T) {
	limits := journalLimitsForTest()
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	baseline, _ := newJournalTest(t, limits)
	appendJournalTest(t, baseline, revision, true)
	exact := journalStatusTest(t, baseline).Bytes
	for _, short := range []bool{false, true} {
		limits.recordBytes = exact
		if short {
			limits.recordBytes--
		}
		journal, _ := newJournalTest(t, limits)
		err := journal.Eligible(revision)
		if short {
			if !errors.Is(err, ErrPostingJournalIneligible) {
				t.Fatalf("one-byte-short eligibility = %v", err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("exact eligibility = %v", err)
		}
		appendJournalTest(t, journal, revision, true)
	}
}

func TestPostingJournalRevisionCountHeaderChargeAndRetirement(t *testing.T) {
	for _, budget := range []string{"global", "owner"} {
		t.Run(budget, func(t *testing.T) {
			assertPostingJournalRevisionCountHeader(t, budget)
		})
	}
}

func assertPostingJournalRevisionCountHeader(t *testing.T, budget string) {
	t.Helper()
	limits := journalLimitsForTest()
	limits.revisions = 130
	limits.bytes = 8 << 20
	limits.recordBytes = 8 << 20
	first := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	first.Postings = nil
	raw, err := (postingJournalCodec{limits: limits}).Encode(postingJournalRecord{
		Revisions: []postingJournalEntry{{Revision: first}},
	})
	if err != nil {
		t.Fatal(err)
	}
	perRevision := len(raw) - 2 + postingJournalStaleReserve
	want127 := 2 + 127*perRevision
	want128 := 3 + 128*perRevision
	if budget == "global" {
		limits.bytes = want128
	} else {
		limits.recordBytes = want128
	}
	journal, engine := newJournalTest(t, limits)
	for index := 1; index <= 128; index++ {
		revision := first
		revision.Identity.ObservedAt = first.Identity.ObservedAt.AddDate(0, 0, index-1)
		appendJournalTest(t, journal, revision, true)
		if index == 127 && journalStatusTest(t, journal).Bytes != want127 {
			t.Fatalf("127 revision charge = %+v, want %d", journalStatusTest(t, journal), want127)
		}
	}
	if status := journalStatusTest(t, journal); status.Revisions != 128 || status.Bytes != want128 {
		t.Fatalf("128 revision charge = %+v, want %d", status, want128)
	}
	over := first
	over.Identity.ObservedAt = first.Identity.ObservedAt.AddDate(0, 0, 128)
	if inserted, err := journal.Append(
		t.Context(),
		over,
	); inserted ||
		!errors.Is(err, ErrPostingJournalFull) {
		t.Fatalf("append over exact budget = %t, %v", inserted, err)
	}
	completeJournalHeadTest(t, journal, first.Identity.Owner)
	before := journalRecordTest(t, journal, first.Identity.Owner)
	assertJournalRetirementTest(
		t,
		journal,
		first.Identity.Owner,
		journalConfirmationFunc(confirmJournalRevision),
		true,
	)
	after := journalRecordTest(t, journal, first.Identity.Owner)
	if status := journalStatusTest(
		t,
		journal,
	); status.Revisions != 127 ||
		status.Bytes != want127 ||
		!reflect.DeepEqual(after.Revisions, before.Revisions[1:]) {
		t.Fatalf("retired suffix charge = %+v, want %d", status, want127)
	}
	reopened := openJournalTest(t, engine, limits)
	if status := journalStatusTest(
		t,
		reopened,
	); status.Revisions != 127 ||
		status.Bytes != want127 ||
		!reflect.DeepEqual(journalRecordTest(t, reopened, first.Identity.Owner), after) {
		t.Fatalf("reopened suffix charge = %+v, want %d", status, want127)
	}
}
