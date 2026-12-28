package searchindex

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/document"
	bleveindex "github.com/blevesearch/bleve_index_api"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/filetypeclass"
	"github.com/D4rk4/yago/yagonode/internal/sitehost"
)

const (
	bleveFilterSchemaField      = "_filter_schema"
	bleveFilterSchema           = "1"
	bleveFilterSiteField        = "_filter_site"
	bleveFilterDomainField      = "_filter_domain"
	bleveFilterLanguageField    = "_filter_language"
	bleveFilterMIMEField        = "_filter_mime"
	bleveFilterExtensionField   = "_filter_extension"
	bleveFilterContentField     = "_filter_content"
	bleveFilterPublicationField = "_filter_publication"
	bleveFilterFirstSeenField   = "_filter_first_seen"
)

func newBleveFilterDocument(doc documentstore.Document) (bleveDocument, error) {
	indexed := bleveDocumentFields(doc)
	projection := newStoredCandidateProjection(doc)
	projection.IndexedForm = bleveFilterIdentity(indexed, doc)
	candidate, err := encodeStoredCandidateProjection(projection)
	if err != nil {
		return bleveDocument{}, fmt.Errorf("encode search candidate: %w", err)
	}
	indexed.Candidate = candidate
	return indexed, nil
}

func bleveFilterIdentity(indexed bleveDocument, doc documentstore.Document) string {
	identity := sha256.Sum256(fmt.Appendf(
		nil, "%s\x00%s\x00%d\x00%s\x00%d\x00%s", bleveFilterSchema, indexedFormIdentity(indexed),
		len(doc.ContentType), doc.ContentType, len(doc.Language), doc.Language,
	))
	return "filter-" + hex.EncodeToString(identity[:])
}

func stageBleveFilterDocument(
	batch *bleve.Batch,
	shard bleve.Index,
	id string,
	indexed bleveDocument,
	source documentstore.Document,
) error {
	doc := document.NewDocument(id)
	if err := shard.Mapping().MapDocument(doc, indexed); err != nil {
		return fmt.Errorf("map filter document: %w", err)
	}
	addBleveFilterFields(doc, source)
	if err := batch.IndexAdvanced(doc); err != nil {
		return fmt.Errorf("stage filter document: %w", err)
	}
	return nil
}

func addBleveFilterFields(indexed *document.Document, doc documentstore.Document) {
	addBleveFilterTerm(indexed, bleveFilterSchemaField, bleveFilterSchema)
	host := documentHost(doc)
	site := sitehost.DomainName(host)
	if site != "" {
		addBleveFilterTerm(indexed, bleveFilterSiteField, site)
	}
	for _, suffix := range bleveFilterDomainSuffixes(host) {
		addBleveFilterTerm(indexed, bleveFilterDomainField, suffix)
	}
	if doc.Language != "" {
		addBleveFilterTerm(indexed, bleveFilterLanguageField, bleveFilterFold(doc.Language))
	}
	if contentType := filetypeclass.Canonical("", doc.ContentType); contentType != "" {
		addBleveFilterTerm(indexed, bleveFilterMIMEField, bleveFilterType(contentType))
	}
	if extension := filetypeclass.Canonical(documentURL(doc), ""); extension != "" {
		addBleveFilterTerm(indexed, bleveFilterExtensionField, bleveFilterType(extension))
	}
	for _, content := range []string{"image", "audio", "video", "app"} {
		if allowsContentDomain(doc, content) {
			addBleveFilterTerm(indexed, bleveFilterContentField, content)
		}
	}
	addBleveFilterTime(indexed, bleveFilterPublicationField, documentTime(doc))
	addBleveFilterTime(indexed, bleveFilterFirstSeenField, doc.FirstSeenAt)
}

func addBleveFilterTerm(doc *document.Document, field, value string) {
	doc.AddField(document.NewTextFieldCustom(field, nil, []byte(value), bleveindex.IndexField, nil))
}

func addBleveFilterTime(doc *document.Document, field string, value time.Time) {
	doc.AddField(
		document.NewNumericFieldWithIndexingOptions(
			field,
			nil,
			float64(value.Unix()),
			bleveindex.IndexField,
		),
	)
}

func bleveFilterFold(value string) string {
	return strings.Map(func(r rune) rune {
		lowest := r
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			if next < lowest {
				lowest = next
			}
		}
		return lowest
	}, value)
}
