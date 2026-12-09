package documentstore

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/memvault"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

var (
	benchmarkStoredDocument        Document
	benchmarkStoredDocumentInlinks storedDocumentInlinks
)

func BenchmarkStoredDocumentInlinksRead(b *testing.B) {
	for _, size := range []int{50 << 10, 150 << 10, 400 << 10} {
		b.Run(fmt.Sprintf("%dKiB", size>>10), func(b *testing.B) {
			storage, documents, targetURL := benchmarkStoredDocumentVault(b, size)
			b.Run("full", func(b *testing.B) {
				benchmarkFullDocumentRead(b, storage, documents, targetURL)
			})
			b.Run("inlinks", func(b *testing.B) {
				benchmarkInlinksDocumentRead(b, storage, documents, targetURL)
			})
			b.Run("summary", func(b *testing.B) {
				benchmarkInlinkSummaryRead(b, storage, documents, targetURL)
			})
		})
	}
}

func benchmarkStoredDocumentVault(b *testing.B, size int) (*vault.Vault, documentVault, string) {
	b.Helper()
	storage, err := memvault.Open(0)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = storage.Close() })
	_, receiver, err := Open(storage)
	if err != nil {
		b.Fatal(err)
	}
	document := benchmarkAnchorDocument(size)
	if _, err := receiver.Receive(context.Background(), []Document{document}); err != nil {
		b.Fatal(err)
	}
	return storage, receiver.(documentVault), document.NormalizedURL
}

func benchmarkFullDocumentRead(
	b *testing.B,
	storage *vault.Vault,
	documents documentVault,
	targetURL string,
) {
	b.Helper()
	err := storage.View(context.Background(), func(tx *vault.Txn) error {
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			result, _, found, readErr := documents.readStoredDocument(tx, targetURL)
			if readErr != nil || !found {
				b.Fatalf("full read found=%t error=%v", found, readErr)
			}
			benchmarkStoredDocument = result
		}
		return nil
	})
	if err != nil {
		b.Fatal(err)
	}
}

func benchmarkInlinksDocumentRead(
	b *testing.B,
	storage *vault.Vault,
	documents documentVault,
	targetURL string,
) {
	b.Helper()
	err := storage.View(context.Background(), func(tx *vault.Txn) error {
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			result, found, readErr := documents.readStoredDocumentInlinkProjection(tx, targetURL)
			if readErr != nil || !found {
				b.Fatalf("inlinks read found=%t error=%v", found, readErr)
			}
			benchmarkStoredDocumentInlinks = result
		}
		return nil
	})
	if err != nil {
		b.Fatal(err)
	}
}

func benchmarkInlinkSummaryRead(
	b *testing.B,
	storage *vault.Vault,
	documents documentVault,
	targetURL string,
) {
	b.Helper()
	err := storage.View(context.Background(), func(tx *vault.Txn) error {
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			result, repair, found, readErr := documents.readStoredDocumentInlinks(tx, targetURL)
			if readErr != nil || !found || repair != nil {
				b.Fatalf("summary read found=%t repair=%t error=%v", found, repair != nil, readErr)
			}
			benchmarkStoredDocumentInlinks = result
		}
		return nil
	})
	if err != nil {
		b.Fatal(err)
	}
}

func benchmarkAnchorDocument(size int) Document {
	words := strings.Fields(
		"the search page presents related public information about people places and events with details from many different sources across the world today users can follow these links to discover more material including reports articles research results and recent updates each section contains practical examples references background context and clear descriptions for readers who want to understand the subject this site also provides useful records collected over several years by an independent team working together on local projects in many communities all content is available online through an accessible collection of pages that describe history science technology culture business education health nature travel music books art government services and other topics researchers continue to share their work while writers review new findings and publish additional information for everyone",
	)
	var text strings.Builder
	text.Grow(size + 16)
	for block := 0; text.Len() < size; block++ {
		sum := sha256.Sum256([]byte(fmt.Sprintf("document paragraph %d", block)))
		for _, value := range sum {
			text.WriteString(words[int(value)%len(words)])
			text.WriteByte(' ')
			if text.Len() >= size {
				break
			}
		}
	}
	document := Document{
		CanonicalURL:  "https://target.example/article",
		NormalizedURL: "https://target.example/article",
		Title:         "An example article about public information",
		Headings:      []string{"Introduction", "Background", "Details", "References"},
		ExtractedText: text.String()[:size],
		Language:      "en",
		ContentType:   "text/html",
		FetchStatus:   "200",
		Metadata: map[string]string{
			"description": "A synthetic article for document-read measurement.",
		},
	}
	for index := 0; index < 50; index++ {
		document.Inlinks = append(document.Inlinks, AnchorText{
			URL:  fmt.Sprintf("https://source.example/article/%03d", index),
			Text: fmt.Sprintf("Reference to article %03d", index),
		})
	}
	for index := 0; index < 20; index++ {
		document.Outlinks = append(
			document.Outlinks,
			fmt.Sprintf("https://other.example/article/%03d", index),
		)
	}
	return document
}
