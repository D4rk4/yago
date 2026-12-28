package searchindex

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/blevesearch/bleve/v2/search"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

const (
	storedCandidateField                      = "_candidate"
	maximumStoredCandidateTitleBytes          = 1024
	maximumStoredCandidateSnippetBytes        = 2048
	maximumStoredCandidateClusterBytes        = 256
	maximumStoredCandidateRepresentativeBytes = 8192
	maximumStoredCandidateAuthorBytes         = 2048
	maximumStoredCandidateKeywordsBytes       = 2048
	maximumStoredCandidatePublisherBytes      = 1024
	maximumStoredCandidateLanguageBytes       = 64
	maximumStoredCandidateContentTypeBytes    = 256
	maximumStoredCandidateImages              = 5
	maximumStoredCandidateImageURLBytes       = 2048
	maximumStoredCandidateImageAltBytes       = 512
)

type storedCandidateProjection struct {
	Origin                 string                               `json:"o,omitempty"`
	PeerIdentities         []string                             `json:"pi,omitempty"`
	Title                  string                               `json:"t,omitempty"`
	Snippet                string                               `json:"s,omitempty"`
	ClusterID              string                               `json:"c,omitempty"`
	RepresentativeURL      string                               `json:"r,omitempty"`
	RepresentativeComplete bool                                 `json:"rc"`
	ContentQuality         documentstore.ContentQualityEvidence `json:"q"`
	ContentSafety          documentstore.ContentSafetyEvidence  `json:"x"`
	PublishedAt            time.Time                            `json:"d,omitempty"`
	DateConfidence         float64                              `json:"dc,omitempty"`
	// FirstSeenAt carries the document's raw first-seen time. Unlike
	// PublishedAt above there is no evidence rule to resolve: it records when
	// this node first saw the page, which is either known or absent.
	//
	// FirstSeenComplete says the payload's writer knew the field at all. A
	// payload written before it existed leaves the key out, and an absent key
	// decodes to the same zero time a document with no first-seen time carries,
	// so the two are indistinguishable from the value alone. Reading that zero
	// as "never seen" would refuse every already-indexed document under an
	// active first-seen bound, so supports below declines such a payload and the
	// caller reads the stored document instead.
	FirstSeenAt         time.Time                     `json:"f,omitempty"`
	FirstSeenComplete   bool                          `json:"fc"`
	Author              string                        `json:"a,omitempty"`
	AuthorComplete      bool                          `json:"ac"`
	Keywords            string                        `json:"k,omitempty"`
	Publisher           string                        `json:"p,omitempty"`
	Language            string                        `json:"l,omitempty"`
	LanguageComplete    bool                          `json:"lc"`
	ContentType         string                        `json:"m,omitempty"`
	ContentTypeComplete bool                          `json:"mc"`
	Size                int                           `json:"z,omitempty"`
	HasImages           bool                          `json:"ih,omitempty"`
	Images              []documentstore.ImageMetadata `json:"i,omitempty"`
	IndexedForm         string                        `json:"g,omitempty"`
}

type searchHitProjection struct {
	document  documentstore.Document
	size      int
	candidate bool
}

func encodeStoredCandidateProjection(projection storedCandidateProjection) (string, error) {
	encoded, err := json.Marshal(projection)
	if err != nil {
		return "", fmt.Errorf("marshal stored candidate: %w", err)
	}

	return string(encoded), nil
}

func newStoredCandidateProjection(doc documentstore.Document) storedCandidateProjection {
	publishedAt, dateConfidence := documentstore.PublicationDate(doc)
	title, _ := boundedStoredCandidateString(doc.Title, maximumStoredCandidateTitleBytes)
	lead, _ := boundedStoredCandidateString(
		snippet(doc.ExtractedText, documentTitle(doc)),
		maximumStoredCandidateSnippetBytes,
	)
	representative, representativeComplete := boundedStoredCandidateString(
		doc.RepresentativeURL,
		maximumStoredCandidateRepresentativeBytes,
	)
	author, authorComplete := boundedStoredCandidateString(
		doc.Metadata["author"],
		maximumStoredCandidateAuthorBytes,
	)
	keywords, _ := boundedStoredCandidateString(
		doc.Metadata["keywords"],
		maximumStoredCandidateKeywordsBytes,
	)
	publisher, _ := boundedStoredCandidateString(
		doc.Metadata["publisher"],
		maximumStoredCandidatePublisherBytes,
	)
	language, languageComplete := boundedStoredCandidateString(
		doc.Language,
		maximumStoredCandidateLanguageBytes,
	)
	contentType, contentTypeComplete := boundedStoredCandidateString(
		doc.ContentType,
		maximumStoredCandidateContentTypeBytes,
	)
	return storedCandidateProjection{
		Origin:                 storedCandidateOrigin(doc, contentType),
		PeerIdentities:         append([]string(nil), doc.PeerIdentities...),
		Title:                  title,
		Snippet:                lead,
		ClusterID:              boundedStoredCandidateClusterID(doc.ClusterID),
		RepresentativeURL:      representative,
		RepresentativeComplete: representativeComplete,
		ContentQuality:         doc.ContentQuality,
		ContentSafety:          doc.ContentSafety,
		PublishedAt:            publishedAt,
		DateConfidence:         dateConfidence,
		FirstSeenAt:            doc.FirstSeenAt,
		FirstSeenComplete:      true,
		Author:                 author,
		AuthorComplete:         authorComplete,
		Keywords:               keywords,
		Publisher:              publisher,
		Language:               language,
		LanguageComplete:       languageComplete,
		ContentType:            contentType,
		ContentTypeComplete:    contentTypeComplete,
		Size:                   len(doc.ExtractedText),
		HasImages:              len(doc.Images) > 0,
		Images:                 boundedStoredCandidateImages(doc.Images),
	}
}

func storedCandidateOrigin(document documentstore.Document, contentType string) string {
	origin := documentstore.DocumentOrigin(document)
	if origin == documentstore.ContentOriginPage && contentType != "" {
		return ""
	}
	return origin
}

func (p storedCandidateProjection) documentOrigin() string {
	if p.Origin == "" && p.ContentType != "" {
		return documentstore.ContentOriginPage
	}
	return p.Origin
}

func boundedStoredCandidateString(value string, maximumBytes int) (string, bool) {
	if len(value) <= maximumBytes {
		return value, true
	}
	end := maximumBytes
	for end > 0 && !utf8.ValidString(value[:end]) {
		end--
	}

	return value[:end], false
}

func boundedStoredCandidateClusterID(clusterID string) string {
	if len(clusterID) <= maximumStoredCandidateClusterBytes {
		return clusterID
	}
	identity := sha256.Sum256([]byte(clusterID))

	return hex.EncodeToString(identity[:])
}

func boundedStoredCandidateImages(
	images []documentstore.ImageMetadata,
) []documentstore.ImageMetadata {
	limit := min(len(images), maximumStoredCandidateImages)
	bounded := make([]documentstore.ImageMetadata, 0, limit)
	for _, image := range images[:limit] {
		url, _ := boundedStoredCandidateString(
			image.URL,
			maximumStoredCandidateImageURLBytes,
		)
		alt, _ := boundedStoredCandidateString(
			image.AltText,
			maximumStoredCandidateImageAltBytes,
		)
		bounded = append(bounded, documentstore.ImageMetadata{URL: url, AltText: alt})
	}

	return bounded
}

func decodeStoredCandidateProjection(
	hit *search.DocumentMatch,
) (storedCandidateProjection, error) {
	encoded, ok := hit.Fields[storedCandidateField].(string)
	if !ok || encoded == "" {
		return storedCandidateProjection{}, fmt.Errorf("stored candidate unavailable")
	}
	var projection storedCandidateProjection
	if err := json.Unmarshal([]byte(encoded), &projection); err != nil {
		return storedCandidateProjection{}, fmt.Errorf("unmarshal stored candidate: %w", err)
	}

	return projection, nil
}

func storedCandidateSupportsRequest(req SearchRequest) bool {
	return !req.Near && req.HyphenatedIdentifier.First == "" && !hasRequiredTextConditions(req)
}

func (p storedCandidateProjection) supports(req SearchRequest) bool {
	if !storedCandidateSupportsRequest(req) || !p.RepresentativeComplete {
		return false
	}
	if (req.Author != "" || len(req.ExcludedAuthors) > 0) && !p.AuthorComplete {
		return false
	}
	if firstSeenBounded(req) && !p.FirstSeenComplete {
		return false
	}
	if (req.Language != "" || len(req.ExcludedLanguages) > 0) && !p.LanguageComplete {
		return false
	}
	contentDomain := strings.ToLower(req.ContentDomain)
	usesContentType := req.FileType != "" || len(req.ExcludedFileTypes) > 0 ||
		contentDomain == "audio" ||
		contentDomain == "video" ||
		contentDomain == "app"

	return !usesContentType || p.ContentTypeComplete
}

func (p storedCandidateProjection) document(hitID string) documentstore.Document {
	images := append([]documentstore.ImageMetadata(nil), p.Images...)
	if p.HasImages && len(images) == 0 {
		images = []documentstore.ImageMetadata{{}}
	}

	return documentstore.Document{
		Origin:            p.documentOrigin(),
		PeerIdentities:    append([]string(nil), p.PeerIdentities...),
		NormalizedURL:     hitID,
		Title:             p.Title,
		ExtractedText:     p.Snippet,
		ContentQuality:    p.ContentQuality,
		ContentSafety:     p.ContentSafety,
		Language:          p.Language,
		ContentType:       p.ContentType,
		PublishedAt:       p.PublishedAt,
		DateConfidence:    p.DateConfidence,
		FirstSeenAt:       p.FirstSeenAt,
		ClusterID:         p.ClusterID,
		RepresentativeURL: p.RepresentativeURL,
		Images:            images,
		Metadata: map[string]string{
			"author":    p.Author,
			"keywords":  p.Keywords,
			"publisher": p.Publisher,
		},
	}
}

func (p searchHitProjection) result(
	ctx context.Context,
	hit *search.DocumentMatch,
	req SearchRequest,
) (SearchResult, error) {
	if !p.candidate {
		return searchResultFromStoredDocument(ctx, hit, p.document, req)
	}
	result := searchResultFromDocument(hit, p.document, req)
	result.Size = p.size

	return result, nil
}

func (b *BleveDiskIndex) loadSearchHitProjection(
	ctx context.Context,
	hit *search.DocumentMatch,
	req SearchRequest,
) (searchHitProjection, bool, error) {
	projections, found, err := b.loadSearchHitProjections(
		ctx,
		[]*search.DocumentMatch{hit},
		req,
	)
	if err != nil {
		return searchHitProjection{}, false, err
	}

	return projections[0], found[0], nil
}

func (b *BleveDiskIndex) loadSearchHitProjectionIndividually(
	ctx context.Context,
	hit *search.DocumentMatch,
	req SearchRequest,
) (searchHitProjection, bool, error) {
	if req.CandidateOnly && b.storedCandidates {
		candidate, err := decodeStoredCandidateProjection(hit)
		if err == nil && candidate.supports(req) && b.documentPresence != nil {
			found, presenceErr := b.documentPresence.DocumentExists(ctx, hit.ID)
			if presenceErr != nil {
				return searchHitProjection{}, false, fmt.Errorf(
					"check stored candidate presence: %w",
					presenceErr,
				)
			}
			if !found {
				return searchHitProjection{}, false, nil
			}
			return searchHitProjection{
				document:  candidate.document(hit.ID),
				size:      candidate.Size,
				candidate: true,
			}, true, nil
		}
	}
	doc, found, err := b.documents.Document(ctx, hit.ID)
	if err != nil {
		return searchHitProjection{}, false, fmt.Errorf(
			"load stored search document: %w",
			err,
		)
	}
	if !found {
		return searchHitProjection{}, false, nil
	}

	return searchHitProjection{document: doc}, true, nil
}

func storedSearchFields(req SearchRequest, storedCandidates bool) []string {
	fields := []string{documentAnalyzerField}
	if req.CandidateOnly && storedCandidates && storedCandidateSupportsRequest(req) {
		fields = append(fields, storedCandidateField)
	}

	return fields
}
