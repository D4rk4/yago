package searchbenchmark

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	bleveunicode "github.com/blevesearch/bleve/v2/analysis/tokenizer/unicode"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/stopwords"
)

const ObservationDate = "2026-01-01T00:00:00Z"

const (
	maximumDocuments = 250000
	maximumQueries   = 10000
	maximumLineBytes = 1 << 20
	humanTarget      = 500
)

var queryClasses = []string{
	"navigational", "informational", "technical", "short", "rare", "multilingual",
	"misspelled", "quoted", "version", "fresh", "filtered",
}

type Document struct {
	URL         string `json:"url"`
	Language    string `json:"language"`
	Title       string `json:"title"`
	Text        string `json:"text"`
	PublishedAt string `json:"published_at,omitempty"`
	Cluster     string `json:"cluster,omitempty"`
	Spam        bool   `json:"spam,omitempty"`
}

type JudgedQuery struct {
	ID        string         `json:"id"`
	Query     string         `json:"query"`
	Language  string         `json:"language"`
	Origin    string         `json:"origin"`
	Split     string         `json:"split"`
	Classes   []string       `json:"classes"`
	Judgments map[string]int `json:"judgments"`
}

type JudgedSet struct {
	Documents []Document    `json:"documents"`
	Queries   []JudgedQuery `json:"queries"`
}

type JudgmentSummary struct {
	HumanByClass    map[string]int `json:"human_by_class"`
	MissingByClass  map[string]int `json:"missing_by_class"`
	SharedDocuments int            `json:"shared_documents"`
}

func ValidateJudgedSet(set JudgedSet) (JudgmentSummary, error) {
	summary := JudgmentSummary{HumanByClass: map[string]int{}, MissingByClass: map[string]int{}}
	if len(set.Documents) == 0 || len(set.Documents) > maximumDocuments {
		return summary, fmt.Errorf("document count is outside the limit")
	}
	if len(set.Queries) == 0 || len(set.Queries) > maximumQueries {
		return summary, fmt.Errorf("query count is outside the limit")
	}
	documents := make(map[string]bool, len(set.Documents))
	for _, document := range set.Documents {
		if strings.TrimSpace(document.URL) == "" {
			return summary, fmt.Errorf("document URL is empty")
		}
		if strings.TrimSpace(document.Language) == "" {
			return summary, fmt.Errorf("document language is empty")
		}
		if err := validatePublicationDate(document.PublishedAt); err != nil {
			return summary, err
		}
		if documents[document.URL] {
			return summary, fmt.Errorf("duplicate document URL")
		}
		documents[document.URL] = true
	}
	ids := make(map[string]bool, len(set.Queries))
	judgedSplits := make(map[string]uint8)
	for _, query := range set.Queries {
		if err := validateQuery(query, documents, ids, judgedSplits, &summary); err != nil {
			return summary, err
		}
	}
	if err := validateSplitQueries(set.Queries); err != nil {
		return summary, err
	}
	finishJudgmentSummary(&summary, judgedSplits)
	return summary, nil
}

func finishJudgmentSummary(summary *JudgmentSummary, judgedSplits map[string]uint8) {
	for _, split := range judgedSplits {
		if split == 3 {
			summary.SharedDocuments++
		}
	}
	for _, class := range queryClasses {
		summary.MissingByClass[class] = max(0, humanTarget-summary.HumanByClass[class])
	}
}

func validatePublicationDate(value string) error {
	if value == "" {
		return nil
	}
	published, err := time.Parse(time.RFC3339, value)
	observed, _ := time.Parse(time.RFC3339, ObservationDate)
	if err != nil || published.After(observed) {
		return fmt.Errorf("document publication date is invalid")
	}
	return nil
}

func validateQuery(
	query JudgedQuery,
	documents, ids map[string]bool,
	judgedSplits map[string]uint8,
	summary *JudgmentSummary,
) error {
	if strings.TrimSpace(query.ID) == "" || ids[query.ID] {
		return fmt.Errorf("query identity is empty or duplicated")
	}
	ids[query.ID] = true
	if strings.TrimSpace(query.Query) == "" {
		return fmt.Errorf("query text is empty")
	}
	if strings.TrimSpace(query.Language) == "" {
		return fmt.Errorf("query language is empty")
	}
	if query.Origin != "human" && query.Origin != "synthetic" && query.Origin != "generated" {
		return fmt.Errorf("query label origin is invalid")
	}
	var split uint8
	switch query.Split {
	case "training":
		split = 1
	case "control":
		split = 2
	default:
		return fmt.Errorf("query split is invalid")
	}
	if err := validateClasses(query, summary); err != nil {
		return err
	}
	if len(query.Judgments) == 0 {
		return fmt.Errorf("query judgment is missing")
	}
	for url, grade := range query.Judgments {
		if !documents[url] {
			return fmt.Errorf("judged URL is absent from the corpus")
		}
		if grade < 0 || grade > 30 {
			return fmt.Errorf("judgment grade is outside the range")
		}
		judgedSplits[url] |= split
	}

	return nil
}

func validateClasses(query JudgedQuery, summary *JudgmentSummary) error {
	if len(query.Classes) == 0 {
		return fmt.Errorf("query class is missing")
	}
	classes := make(map[string]bool, len(query.Classes))
	for _, class := range query.Classes {
		if !knownClass(class) || classes[class] {
			return fmt.Errorf("query class is invalid or duplicated")
		}
		classes[class] = true
		if query.Origin == "human" {
			summary.HumanByClass[class]++
		}
	}

	return nil
}

func knownClass(class string) bool {
	for _, known := range queryClasses {
		if class == known {
			return true
		}
	}

	return false
}

func normalizeQuery(query string) string {
	return strings.Join(strings.Fields(strings.Map(unicode.ToLower, query)), " ")
}

func validateSplitQueries(queries []JudgedQuery) error {
	content := make([]string, len(queries))
	for index, query := range queries {
		content[index] = queryContentWords(query.Query)
		for otherIndex, other := range queries[:index] {
			if query.Split != other.Split && (nearQuery(query.Query, other.Query) ||
				content[index] != "" && content[index] == content[otherIndex]) {
				return fmt.Errorf("queries overlap across splits")
			}
		}
	}

	return nil
}

func queryContentWords(query string) string {
	parsed := searchcore.ParseTextQuery(query)
	tokens := bleveunicode.NewUnicodeTokenizer().Tokenize([]byte(strings.Join(parsed.Terms, " ")))
	words := make([]string, 0, len(tokens))
	for _, token := range tokens {
		words = append(words, strings.ToLower(string(token.Term)))
	}
	words = stopwords.ContentTerms(words)
	sort.Strings(words)
	return strings.Join(slices.Compact(words), " ")
}

func nearQuery(left, right string) bool {
	a, b := []rune(normalizeQuery(left)), []rune(normalizeQuery(right))
	if len(a) > len(b) {
		a, b = b, a
	}
	if len(a) == 0 || len(b)-len(a) > 1 {
		return false
	}
	if len(a) == len(b) {
		differences := 0
		for index := range a {
			if a[index] != b[index] {
				differences++
			}
		}
		return differences <= 1
	}
	for index := range a {
		if a[index] != b[index] {
			return string(a[index:]) == string(b[index+1:])
		}
	}

	return true
}
