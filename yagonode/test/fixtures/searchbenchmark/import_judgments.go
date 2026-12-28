package searchbenchmark

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

type importedQuery struct {
	ID        string         `json:"id"`
	Query     string         `json:"query"`
	Language  string         `json:"language"`
	Origin    string         `json:"origin"`
	Judgments map[string]int `json:"judgments"`
}

func ImportJudgedSet(corpus, queries io.Reader) (JudgedSet, error) {
	var set JudgedSet
	if err := readLines(corpus, maximumDocuments, "document", func(line []byte) error {
		var document Document
		if err := decodeLine(line, &document); err != nil {
			return err
		}
		set.Documents = append(set.Documents, document)
		return nil
	}); err != nil {
		return JudgedSet{}, err
	}
	documents := make(map[string]bool, len(set.Documents))
	for _, document := range set.Documents {
		documents[document.URL] = true
	}
	if err := readLines(queries, maximumQueries, "query", func(line []byte) error {
		var imported importedQuery
		if err := decodeLine(line, &imported); err != nil {
			return err
		}
		for url := range imported.Judgments {
			if !documents[url] {
				return fmt.Errorf("candidate URL is absent from the corpus")
			}
		}
		query, err := importedJudgment(imported)
		if err != nil {
			return err
		}
		set.Queries = append(set.Queries, query)
		return nil
	}); err != nil {
		return JudgedSet{}, err
	}
	if _, err := ValidateJudgedSet(set); err != nil {
		return JudgedSet{}, err
	}

	return set, nil
}

func readLines(reader io.Reader, limit int, kind string, read func([]byte) error) error {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 4096), maximumLineBytes)
	lines := 0
	for scanner.Scan() {
		lines++
		if lines > limit {
			return fmt.Errorf("%s record limit exceeded", kind)
		}
		if err := read(scanner.Bytes()); err != nil {
			return fmt.Errorf("%s line %d: %w", kind, lines, err)
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("%s line %d exceeds the limit or cannot be read", kind, lines+1)
	}

	return nil
}

func decodeLine(line []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		if bytes.Contains([]byte(err.Error()), []byte("unknown field")) {
			return fmt.Errorf("unknown field")
		}
		return fmt.Errorf("invalid JSON")
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return fmt.Errorf("invalid JSON after the record")
	}

	return nil
}

func importedJudgment(imported importedQuery) (JudgedQuery, error) {
	if imported.ID == "" {
		return JudgedQuery{}, fmt.Errorf("query identity is empty")
	}
	if imported.Origin != "human" {
		return JudgedQuery{}, fmt.Errorf("query label origin is not human")
	}
	judgments := make(map[string]int)
	for url, grade := range imported.Judgments {
		if grade < 0 || grade > 1 {
			return JudgedQuery{}, fmt.Errorf("judgment grade is invalid")
		}
		if grade == 1 {
			judgments[url] = grade
		}
	}
	if len(judgments) == 0 {
		return JudgedQuery{}, fmt.Errorf("query has no positive judgment")
	}
	classes := []string{"informational"}
	if imported.Language != "en" {
		classes = append(classes, "multilingual")
	}

	return JudgedQuery{
		ID: imported.ID, Query: imported.Query, Language: imported.Language,
		Origin: imported.Origin, Split: "control", Classes: classes, Judgments: judgments,
	}, nil
}
