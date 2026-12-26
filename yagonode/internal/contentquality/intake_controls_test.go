package contentquality

import (
	"fmt"
	"strings"
	"testing"
)

type qualityExample struct {
	name string
	text string
}

func usefulQualityExamples() []qualityExample {
	return []qualityExample{
		{"reference note", "The valve opens at 12 kPa and closes after cooling."},
		{
			"technical table",
			"Port 443 TLS 1.3 #1042 2026-03-04 120 480 960 #1043 2026-03-05 180 360 720",
		},
		{"product card", "Copper washer M8, inside diameter 8.4 mm, pack of 20."},
		{
			"discussion",
			"The first answer cites the manual. The second answer corrects the voltage.",
		},
		{"repeated natural phrase", "The chart shows the river level and the river temperature."},
		{"english", "A short reference describes how the motor restarts after a power failure."},
		{
			"russian",
			"Насос включается после проверки давления и отключается при остановке двигателя.",
		},
		{
			"incomplete dictionary",
			"Metsän puut kasvavat hitaasti, mutta keväällä linnut palaavat rannalle.",
		},
		{"changelog", "Release #1001 repairs #1002. Issue #1003 tracks #1004 and #1005."},
		{"long technical vocabulary", strings.Join(uniqueTechnicalWords(), " ")},
		{"structured catalog", structuredCatalog()},
		{"changing administrative entries", changingAdministrativeEntries()},
		{"symbolic reference", "C++ operator -> maps input #2 to output ≥ 4."},
	}
}

func structuredCatalog() string {
	var text strings.Builder
	for index := range 12 {
		fmt.Fprintf(&text, "Reference series item %d records the measured pressure. ", index)
	}
	return text.String()
}

func changingAdministrativeEntries() string {
	var text strings.Builder
	for index := range 12 {
		fmt.Fprintf(&text, "The committee approved proposal number %d for the district. ", index)
	}
	return text.String()
}

func uniqueTechnicalWords() []string {
	words := make([]string, 60)
	for index := range words {
		words[index] = fmt.Sprintf("component%02d", index)
	}
	return words
}

func junkQualityExamples() []qualityExample {
	return []qualityExample{
		{"empty", ""},
		{"whitespace", "  \n\t "},
		{"punctuation", "... — !!!"},
		{"placeholder", "lorem ipsum dolor sit amet consectetur adipiscing elit"},
		{"repeated word", strings.Repeat("harbor ", 30)},
		{"short repeated pair", "harbor beacon harbor beacon harbor beacon harbor beacon"},
		{"repeated cells", "beacon beacon beacon beacon beacon beacon beacon beacon"},
		{"stuffing without function words", strings.Repeat("vector tensor matrix ", 25)},
		{"stuffing with function words", strings.Repeat("the vector and the tensor ", 20)},
		{"repeated block", strings.Repeat("A blue lamp marks the northern end of the pier. ", 8)},
		{"mixed case and punctuation", "Harbor beacon HARBOR BEACON harbor, beacon! Harbor beacon"},
	}
}

func TestIntakeQualityControls(t *testing.T) {
	for _, example := range usefulQualityExamples() {
		t.Run("useful/"+example.name, func(t *testing.T) {
			if rule := RejectionRule(example.text); rule != "" {
				t.Errorf("useful page refused by %s", rule)
			}
		})
	}
	for _, example := range junkQualityExamples() {
		t.Run("junk/"+example.name, func(t *testing.T) {
			if rule := RejectionRule(example.text); rule == "" {
				t.Error("junk page was admitted")
			}
		})
	}
}

func TestRepeatedJunkWithTitleAndFooterIsRefused(t *testing.T) {
	for _, example := range junkQualityExamples()[4:] {
		t.Run(example.name, func(t *testing.T) {
			text := "Notice " + example.text + " Contact."
			if rule := RejectionRule(text); rule != "repeated-ngram" {
				t.Fatalf("repeated junk rule = %q", rule)
			}
		})
	}
}

func TestStructuredPagesWithRepeatedSectionsAreAdmitted(t *testing.T) {
	var constant, zeros strings.Builder
	for index := range 12 {
		fmt.Fprintf(
			&constant,
			"Station %d records a steady pressure of %d units. ",
			index,
			30+index,
		)
		fmt.Fprintf(&zeros, "Station %d reports 0 0 0 0 0 0 0 0 0 0. ", index)
	}
	chorus := "The lantern shines across the water tonight. "
	poem := "A quiet harbor rests beneath the clouds. " + chorus +
		"A distant vessel sounds its evening bell. " + chorus +
		"The morning brings a new and gentle wind. " + chorus +
		"The crew returns to watch the rising tide. " + chorus
	quotation := naturalParagraph + " " + strings.Repeat(chorus, 4) + naturalParagraph
	for _, example := range []qualityExample{
		{"structured catalog", structuredCatalog()},
		{"constant column", constant.String()},
		{"zero values", zeros.String()},
		{"repeated chorus", poem},
		{"quoted repeated block", quotation},
	} {
		t.Run(example.name, func(t *testing.T) {
			if rule := RejectionRule(example.text); rule != "" {
				t.Fatalf("structured page refused by %q", rule)
			}
		})
	}
}

func TestRepetitionRequiresDominantRepeatedContent(t *testing.T) {
	for _, tc := range []struct {
		name        string
		text        string
		wantRefused bool
	}{
		{"natural pair twice", "The river level and the river temperature both change.", false},
		{"two identical sentences", "The door opens now. The door opens now.", false},
		{"short repeated pair", "harbor beacon harbor beacon harbor beacon harbor beacon", true},
		{"mixed case and punctuation", "Harbor beacon HARBOR BEACON harbor, beacon! Harbor beacon", true},
		{"non-Latin repeated pair", "Берег маяк БЕРЕГ МАЯК берег, маяк! Берег маяк", true},
		{"unsegmented text", "日本語の文章です。", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := RejectionRule(tc.text) != ""; got != tc.wantRefused {
				t.Fatalf("refused = %v, want %v", got, tc.wantRefused)
			}
		})
	}
}

func TestShortRepeatedTableCellsRemainAdmissible(t *testing.T) {
	for _, tc := range []struct {
		name string
		text string
		want string
	}{
		{"four cells with title", "Record: " + strings.Repeat("pass ", 4), ""},
		{"five cells with three-word title", "District inspection record " + strings.Repeat("operational ", 5), ""},
		{"seven identical cells", strings.Repeat("operational ", 7), ""},
		{"eight identical cells", strings.Repeat("operational ", 8), "repeated-ngram"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := RejectionRule(tc.text); got != tc.want {
				t.Fatalf("rule = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPlaceholderQuotationDoesNotRefuseAUsefulPage(t *testing.T) {
	text := "The typography manual explains a placeholder example in a layout. " +
		"A designer can change the font, column width, and spacing. " +
		"This sample shows the visual shape of a paragraph without a meaning. " +
		"lorem ipsum dolor sit amet consectetur adipiscing elit"
	if rule := RejectionRule(text); rule != "" {
		t.Fatalf("manual refused by %q", rule)
	}
}

func TestQualityControlMeasurements(t *testing.T) {
	for name, examples := range map[string][]qualityExample{
		"useful": usefulQualityExamples(),
		"junk":   junkQualityExamples(),
	} {
		rules := map[string]int{}
		for _, example := range examples {
			rule := RejectionRule(example.text)
			if rule == "" {
				rule = "admitted"
			}
			rules[rule]++
		}
		t.Logf("%s n=%d outcomes=%v", name, len(examples), rules)
	}
}
