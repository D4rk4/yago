package searchbenchmark

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestImportJudgedSet(t *testing.T) {
	corpus := []string{
		`{"url":"https://one.example/a","language":"en","title":"Compass","text":"A useful compass reference."}`,
		`{"url":"https://two.example/b","language":"ru","title":"Atlas","text":"A useful atlas reference."}`,
	}
	queries := []string{
		`{"id":"q1","query":"compass orientation","language":"en","origin":"human","judgments":{"https://one.example/a":1,"https://two.example/b":0}}`,
		`{"id":"q2","query":"atlas overview","language":"ru","origin":"human","judgments":{"https://two.example/b":1}}`,
	}
	set, err := ImportJudgedSet(
		strings.NewReader(strings.Join(corpus, "\n")),
		strings.NewReader(strings.Join(queries, "\n")),
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Documents) != 2 || len(set.Queries) != 2 || len(set.Queries[0].Judgments) != 1 {
		t.Fatalf("unexpected imported set: %#v", set)
	}
	if set.Queries[0].Classes[0] != "informational" || set.Queries[0].Origin != "human" ||
		set.Queries[0].Split != "control" {
		t.Fatalf("unexpected imported query metadata: %#v", set.Queries[0])
	}
	if got := strings.Join(set.Queries[1].Classes, ","); got != "informational,multilingual" {
		t.Fatalf("unexpected classes: %s", got)
	}
	if _, err := ValidateJudgedSet(set); err != nil {
		t.Fatal(err)
	}
}

func TestImportRefusesInvalidInput(t *testing.T) {
	validDocument := `{"url":"https://one.example/a","language":"en","title":"A","text":"Useful text."}`
	validQuery := `{"id":"q1","query":"compass orientation","language":"en","origin":"human","judgments":{"https://one.example/a":1}}`
	cases := []struct {
		name, corpus, queries, message string
	}{
		{
			"document unknown field",
			`{"url":"https://one.example/a","language":"en","title":"A","text":"Text.","extra":1}`,
			validQuery,
			"unknown field",
		},
		{
			"query unknown field",
			validDocument,
			strings.Replace(validQuery, `"origin":"human"`, `"origin":"human","extra":1`, 1),
			"unknown field",
		},
		{"invalid document JSON", `{`, validQuery, "document line"},
		{"invalid query JSON", validDocument, `{`, "query line"},
		{"second JSON value", validDocument + ` {}`, validQuery, "document line"},
		{"long document", strings.Repeat("a", maximumLineBytes+1), validQuery, "line"},
		{"long query", validDocument, strings.Repeat("a", maximumLineBytes+1), "line"},
		{
			"invalid label origin",
			validDocument,
			strings.Replace(validQuery, `"human"`, `"generated"`, 1),
			"origin",
		},
		{"invalid grade", validDocument, strings.Replace(validQuery, `:1}}`, `:2}}`, 1), "grade"},
		{
			"missing positive",
			validDocument,
			strings.Replace(validQuery, `:1}}`, `:0}}`, 1),
			"positive",
		},
		{
			"missing identity",
			validDocument,
			strings.Replace(validQuery, `"q1"`, `""`, 1),
			"identity",
		},
		{
			"missing corpus document",
			validDocument,
			strings.Replace(validQuery, `https://one.example/a`, `https://missing.example/a`, 1),
			"corpus",
		},
		{
			"missing unjudged candidate",
			validDocument,
			strings.Replace(validQuery, `:1}}`, `:1,"https://missing.example/b":0}}`, 1),
			"corpus",
		},
		{
			"duplicate imported document",
			validDocument + "\n" + validDocument,
			validQuery,
			"duplicate",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ImportJudgedSet(strings.NewReader(tc.corpus), strings.NewReader(tc.queries))
			if err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("error = %v, want %q", err, tc.message)
			}
		})
	}
}

func validSet() JudgedSet {
	return JudgedSet{
		Documents: []Document{
			{URL: "https://one.example/a", Language: "en", Text: "A reference."},
			{URL: "https://two.example/b", Language: "en", Text: "A different reference."},
		},
		Queries: []JudgedQuery{
			{
				ID:        "one",
				Query:     "compass orientation",
				Language:  "en",
				Origin:    "human",
				Split:     "training",
				Classes:   []string{"informational"},
				Judgments: map[string]int{"https://one.example/a": 1},
			},
			{
				ID:        "two",
				Query:     "atlas reference",
				Language:  "en",
				Origin:    "synthetic",
				Split:     "control",
				Classes:   []string{"technical"},
				Judgments: map[string]int{"https://two.example/b": 1},
			},
		},
	}
}

func TestValidateJudgedSet(t *testing.T) {
	set := validSet()
	summary, err := ValidateJudgedSet(set)
	if err != nil {
		t.Fatal(err)
	}
	if summary.HumanByClass["informational"] != 1 ||
		summary.MissingByClass["informational"] != 499 ||
		summary.MissingByClass["technical"] != 500 ||
		summary.SharedDocuments != 0 {
		t.Fatalf("unexpected summary: %#v", summary)
	}
	set.Queries[1].Judgments["https://one.example/a"] = 1
	summary, err = ValidateJudgedSet(set)
	if err != nil || summary.SharedDocuments != 1 {
		t.Fatalf("shared document warning = %#v, %v", summary, err)
	}
}

func TestValidatePublicationObservation(t *testing.T) {
	set := validSet()
	for _, tc := range []struct {
		date    string
		refused bool
	}{
		{"2025-12-31T23:59:59Z", false},
		{"2026-01-01T00:00:00Z", false},
		{"2026-01-01T00:00:01Z", true},
		{"invalid", true},
		{"", false},
	} {
		set.Documents[0].PublishedAt = tc.date
		_, err := ValidateJudgedSet(set)
		if (err != nil) != tc.refused {
			t.Errorf("publication %q: error = %v, refused = %t", tc.date, err, tc.refused)
		}
	}
}

func TestValidateRefusesInvalidJudgments(t *testing.T) {
	cases := []struct {
		name, message string
		change        func(*JudgedSet)
	}{
		{"empty corpus", "document", func(s *JudgedSet) { s.Documents = nil }},
		{"empty queries", "query", func(s *JudgedSet) { s.Queries = nil }},
		{
			"duplicate URL",
			"duplicate",
			func(s *JudgedSet) { s.Documents = append(s.Documents, s.Documents[0]) },
		},
		{"empty URL", "URL", func(s *JudgedSet) { s.Documents[0].URL = "" }},
		{
			"empty document language",
			"language",
			func(s *JudgedSet) { s.Documents[0].Language = "" },
		},
		{"duplicate ID", "identity", func(s *JudgedSet) { s.Queries[1].ID = s.Queries[0].ID }},
		{"empty query", "query", func(s *JudgedSet) { s.Queries[0].Query = " " }},
		{"empty language", "language", func(s *JudgedSet) { s.Queries[0].Language = "" }},
		{"unknown origin", "origin", func(s *JudgedSet) { s.Queries[0].Origin = "" }},
		{"unknown split", "split", func(s *JudgedSet) { s.Queries[0].Split = "test" }},
		{"missing class", "class", func(s *JudgedSet) { s.Queries[0].Classes = nil }},
		{
			"unknown class",
			"class",
			func(s *JudgedSet) { s.Queries[0].Classes = []string{"unknown"} },
		},
		{
			"duplicate class",
			"class",
			func(s *JudgedSet) { s.Queries[0].Classes = []string{"technical", "technical"} },
		},
		{"missing judgment", "judgment", func(s *JudgedSet) { s.Queries[0].Judgments = nil }},
		{
			"unknown document",
			"corpus",
			func(s *JudgedSet) { s.Queries[0].Judgments = map[string]int{"https://missing.example/": 1} },
		},
		{
			"negative grade",
			"grade",
			func(s *JudgedSet) { s.Queries[0].Judgments["https://one.example/a"] = -1 },
		},
		{
			"large grade",
			"grade",
			func(s *JudgedSet) { s.Queries[0].Judgments["https://one.example/a"] = 31 },
		},
		{
			"identical across splits",
			"split",
			func(s *JudgedSet) { s.Queries[1].Query = "  COMPASS   ORIENTATION  " },
		},
		{
			"near duplicate across splits",
			"split",
			func(s *JudgedSet) { s.Queries[1].Query = "compass orientations" },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			set := validSet()
			tc.change(&set)
			_, err := ValidateJudgedSet(set)
			if err == nil ||
				!strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.message)) {
				t.Fatalf("error = %v, want %q", err, tc.message)
			}
		})
	}
	set := validSet()
	set.Queries[1].Query = "compass orientations"
	set.Queries[1].Split = "training"
	if _, err := ValidateJudgedSet(set); err != nil {
		t.Fatalf("near queries in one split: %v", err)
	}
}

func TestSplitContentWordOverlap(t *testing.T) {
	cases := []struct {
		name, first, second, split string
		refused                    bool
	}{
		{"reordered content", "the compass and atlas", "atlas compass", "control", true},
		{"punctuation and case", "Compass, atlas", "ATLAS the COMPASS", "control", true},
		{"repeated words", "compass atlas compass", "atlas compass", "control", true},
		{"distinct content", "compass and atlas", "atlas and charts", "control", false},
		{"same split", "compass and atlas", "atlas compass", "training", false},
		{"empty content", "and the", "for the", "control", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			set := validSet()
			set.Queries[0].Query = tc.first
			set.Queries[1].Query = tc.second
			set.Queries[1].Split = tc.split
			_, err := ValidateJudgedSet(set)
			if (err != nil) != tc.refused {
				t.Fatalf("error = %v, refused = %t", err, tc.refused)
			}
		})
	}
}

func TestSyntheticConstruction(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "synthetic.json"))
	if err != nil {
		t.Fatal(err)
	}
	var set JudgedSet
	if err := json.Unmarshal(data, &set); err != nil {
		t.Fatal(err)
	}
	if len(set.Documents) < 110 || len(set.Documents) > 250 {
		t.Fatalf("document count = %d", len(set.Documents))
	}
	for _, document := range set.Documents {
		words := len(strings.Fields(document.Text))
		if words < 25 || words > 120 {
			t.Errorf("document %q has %d words", document.URL, words)
		}
	}
	for _, query := range set.Queries {
		positive, negative := false, false
		for _, grade := range query.Judgments {
			positive = positive || grade > 0
			negative = negative || grade == 0
		}
		if !positive || !negative {
			t.Errorf("query %q lacks a positive or hard negative", query.ID)
		}
	}
}

func TestImportRecordLimit(t *testing.T) {
	document := `{"url":"https://one.example/a","language":"en","title":"A","text":"Text."}` + "\n"
	_, err := ImportJudgedSet(
		strings.NewReader(strings.Repeat(document, maximumDocuments+1)),
		strings.NewReader(""),
	)
	if err == nil || !strings.Contains(err.Error(), "limit") {
		t.Fatalf("record limit error = %v", err)
	}
}

func TestSyntheticSet(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "synthetic.json"))
	if err != nil {
		t.Fatal(err)
	}
	var set JudgedSet
	if err := json.Unmarshal(data, &set); err != nil {
		t.Fatal(err)
	}
	summary, err := ValidateJudgedSet(set)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, query := range set.Queries {
		if query.Origin != "synthetic" {
			t.Fatalf("query %q origin = %q", query.ID, query.Origin)
		}
		for _, class := range query.Classes {
			counts[class]++
		}
	}
	for _, class := range queryClasses {
		if counts[class] < 10 || summary.MissingByClass[class] != 500 {
			t.Errorf(
				"class %s: %d queries, %d missing",
				class,
				counts[class],
				summary.MissingByClass[class],
			)
		}
	}
}

func TestImportErrorsDoNotExposeInput(t *testing.T) {
	_, err := ImportJudgedSet(strings.NewReader(`{"private":"secret"}`), strings.NewReader(""))
	if err == nil || strings.Contains(fmt.Sprint(err), "secret") {
		t.Fatalf("unsafe error: %v", err)
	}
}
