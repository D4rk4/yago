package documentstore

import (
	"encoding/json"
	"reflect"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type discardedDocumentText string

func (*discardedDocumentText) UnmarshalJSON(raw []byte) error {
	if raw[0] == '"' || raw[0] == 'n' {
		return nil
	}

	return &json.UnmarshalTypeError{Value: "non-string", Type: reflect.TypeFor[string]()}
}

type storedDocumentInlinks struct {
	Origin                      string   `json:",omitempty"`
	PeerIdentities              []string `json:",omitempty"`
	ExtractionGeneration        uint64   `json:",omitempty"`
	CanonicalURL                string
	NormalizedURL               string
	Title                       string
	Headings                    []string
	ExtractedText               discardedDocumentText
	ContentQuality              ContentQualityEvidence
	ContentSafety               ContentSafetyEvidence
	RawContentReference         string
	Language                    string
	ContentType                 string
	FetchStatus                 string
	FetchedAt                   time.Time
	IndexedAt                   time.Time
	PublishedAt                 time.Time
	ModifiedAt                  time.Time
	FirstSeenAt                 time.Time
	ContentChangedAt            time.Time
	DateConfidence              float64
	DateSource                  string
	ContentHash                 string
	ClusterID                   string
	RepresentativeURL           string
	Outlinks                    []string
	Inlinks                     []AnchorText
	OutboundAnchors             []OutboundAnchor
	OutboundAnchorEvidenceKnown bool
	Images                      []ImageMetadata
	Metadata                    map[string]string
}

func (document storedDocumentInlinks) storedNormalizedURL() string {
	return document.NormalizedURL
}

func (d documentVault) readStoredDocumentInlinkProjection(
	tx *vault.Txn,
	normalizedURL string,
) (storedDocumentInlinks, bool, error) {
	codec := vault.JSONCodec[storedDocumentInlinks]{}
	document, _, found, err := readDocumentAtLocation(
		d,
		tx,
		normalizedURL,
		vault.ProjectKeyspace(d.legacyDocuments, codec),
		vault.ProjectKeyspace(d.orderedDocuments, codec),
	)

	return document, found, err
}
