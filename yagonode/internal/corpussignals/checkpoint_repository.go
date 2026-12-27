package corpussignals

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"

	"github.com/D4rk4/yago/yagonode/internal/hostlinkgraph"
	"github.com/D4rk4/yago/yagonode/internal/hostrank"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const (
	checkpointFormat                                = "yago-corpus-signals-v1"
	graphCheckpointFormat                           = "yago-corpus-signals-v2"
	maximumCheckpointBytes                          = 24 << 20
	maximumCheckpointCitations                      = 4_096
	maximumCheckpointAuthorityDomains               = 8_192
	maximumCheckpointSpellingTerms                  = 8_192
	maximumCheckpointWordFormTerms                  = 32_768
	maximumCheckpointTrustDomains                   = 256
	maximumCheckpointDomainBytes                    = 253
	maximumCheckpointURLBytes                       = 2 << 10
	maximumCheckpointVocabularyTermBytes            = 128
	checkpointBucket                     vault.Name = "corpus_signal_checkpoints"
)

var checkpointKey = vault.Key("current")

type Checkpoint struct {
	Authority            hostrank.AuthorityTable `json:"authority"`
	Citations            []hostrank.Citation     `json:"citations"`
	Spelling             map[string]int          `json:"spelling"`
	WordForms            map[string]int          `json:"word_forms"`
	WordFormsReady       bool                    `json:"word_forms_ready"`
	HostLinks            hostlinkgraph.Graph     `json:"host_links"`
	HostLinksReady       bool                    `json:"host_links_ready"`
	TrustDomains         []string                `json:"trust_domains"`
	TrustBlend           float64                 `json:"trust_blend"`
	CompletedAtUnixMilli int64                   `json:"completed_at_unix_milli"`
	Graph                hostrank.DomainGraph    `json:"-"`
	GraphSlot            int                     `json:"graph_slot,omitempty"`
	GraphDomains         int                     `json:"graph_domains,omitempty"`
	GraphEdges           int                     `json:"graph_edges,omitempty"`
	AuthoritySlot        int                     `json:"authority_slot,omitempty"`
	Generation           uint64                  `json:"generation,omitempty"`
}

func (checkpoint *Checkpoint) UnmarshalJSON(data []byte) error {
	type checkpointFields Checkpoint
	var decoded struct {
		*checkpointFields
		Authority json.RawMessage `json:"authority"`
	}
	decoded.checkpointFields = (*checkpointFields)(checkpoint)
	if err := json.Unmarshal(data, &decoded); err != nil {
		return fmt.Errorf("decode corpus signal checkpoint: %w", err)
	}
	if decoded.Authority == nil {
		checkpoint.Authority = nil
		return nil
	}
	var err error
	checkpoint.Authority, err = hostrank.DecodeAuthorityTableJSON(decoded.Authority)
	if err != nil {
		return fmt.Errorf("decode checkpoint authority: %w", err)
	}
	return nil
}

type checkpointRecord struct {
	Format     string     `json:"format"`
	Checkpoint Checkpoint `json:"checkpoint"`
}

type checkpointCodec struct{}

func (checkpointCodec) Encode(record checkpointRecord) ([]byte, error) {
	if err := validateCheckpointRecord(record); err != nil {
		return nil, err
	}
	encoded, _ := json.Marshal(record)
	if len(encoded) > maximumCheckpointBytes {
		return nil, fmt.Errorf("corpus signal checkpoint exceeds %d bytes", maximumCheckpointBytes)
	}

	return encoded, nil
}

func (checkpointCodec) Decode(encoded []byte) (checkpointRecord, error) {
	if len(encoded) == 0 || len(encoded) > maximumCheckpointBytes {
		return checkpointRecord{}, fmt.Errorf(
			"invalid corpus signal checkpoint size: %d",
			len(encoded),
		)
	}
	var record checkpointRecord
	if err := json.Unmarshal(encoded, &record); err != nil {
		return checkpointRecord{}, fmt.Errorf("decode corpus signal checkpoint: %w", err)
	}
	if err := validateCheckpointRecord(record); err != nil {
		return checkpointRecord{}, err
	}
	record.Checkpoint = cloneCheckpoint(record.Checkpoint)

	return record, nil
}

type CheckpointRepository struct {
	mu        sync.RWMutex
	storage   *vault.Vault
	records   *vault.Collection[checkpointRecord]
	runs      *vault.Keyspace[[]byte]
	edges     *vault.Keyspace[[]byte]
	domains   *vault.Keyspace[[]byte]
	authority *vault.Keyspace[[]byte]
}

func Open(storage *vault.Vault) (*CheckpointRepository, error) {
	repository := &CheckpointRepository{storage: storage}
	if err := repository.registerRecords(); err != nil {
		return nil, err
	}
	return repository, nil
}

func (r *CheckpointRepository) registerRecords() error {
	records, err := vault.Register(r.storage, checkpointBucket, checkpointCodec{})
	if err != nil {
		return fmt.Errorf("register corpus signal checkpoints: %w", err)
	}
	r.records = records
	return r.registerGraphRecords()
}

func (r *CheckpointRepository) Load(ctx context.Context) (Checkpoint, bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	checkpoint, found, err := r.readCheckpoint(ctx)
	if err != nil {
		return Checkpoint{}, false, err
	}
	if err := r.loadCheckpointGraph(ctx, &checkpoint); err != nil {
		return Checkpoint{}, false, err
	}

	return cloneCheckpoint(checkpoint), found, nil
}

func (r *CheckpointRepository) readCheckpoint(ctx context.Context) (Checkpoint, bool, error) {
	var record checkpointRecord
	var found bool
	if err := r.storage.View(ctx, func(tx *vault.Txn) error {
		var err error
		record, found, err = r.records.Get(tx, checkpointKey)
		if err != nil {
			return fmt.Errorf("read corpus signal checkpoint: %w", err)
		}
		return nil
	}); err != nil {
		return Checkpoint{}, false, fmt.Errorf("load corpus signal checkpoint: %w", err)
	}
	return record.Checkpoint, found, nil
}

func (r *CheckpointRepository) Replace(ctx context.Context, checkpoint Checkpoint) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.prepareCheckpointGraph(ctx, &checkpoint); err != nil {
		return err
	}
	if err := r.writeCheckpoint(ctx, checkpoint); err != nil {
		return err
	}
	if checkpoint.GraphSlot != 0 {
		r.cleanPublishedGraphChunks(ctx, checkpoint)
	}
	return nil
}

func (r *CheckpointRepository) prepareCheckpointGraph(
	ctx context.Context,
	checkpoint *Checkpoint,
) error {
	if checkpoint.Graph.Domains == nil {
		return nil
	}
	header := *checkpoint
	header.Authority = hostrank.EmptyAuthorityTable()
	header.Citations = []hostrank.Citation{}
	header.GraphSlot = 1
	header.AuthoritySlot = 1
	header.GraphDomains = len(checkpoint.Graph.Domains)
	header.GraphEdges = len(checkpoint.Graph.Edges)
	if err := validateCheckpointRecord(
		checkpointRecord{Format: graphCheckpointFormat, Checkpoint: header},
	); err != nil {
		return err
	}
	return r.writeDomainGraph(ctx, checkpoint)
}

func (r *CheckpointRepository) writeCheckpoint(ctx context.Context, checkpoint Checkpoint) error {
	format := checkpointFormat
	if checkpoint.GraphSlot != 0 {
		format = graphCheckpointFormat
	}
	record := checkpointRecord{Format: format, Checkpoint: checkpoint}
	if err := validateCheckpointRecord(record); err != nil {
		return err
	}
	record.Checkpoint = cloneCheckpoint(checkpoint)
	if err := r.storage.Update(ctx, func(tx *vault.Txn) error {
		if err := r.records.Put(tx, checkpointKey, record); err != nil {
			return fmt.Errorf("write corpus signal checkpoint: %w", err)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("persist corpus signal checkpoint: %w", err)
	}
	return nil
}

func validateCheckpointRecord(record checkpointRecord) error {
	if record.Format != checkpointFormat && record.Format != graphCheckpointFormat {
		return fmt.Errorf("unsupported corpus signal checkpoint format %q", record.Format)
	}
	checkpoint := record.Checkpoint
	if !validGraphCheckpointHeader(record) {
		return fmt.Errorf("invalid domain graph checkpoint")
	}
	if err := validateCheckpointCollections(checkpoint); err != nil {
		return err
	}
	if checkpoint.CompletedAtUnixMilli <= 0 {
		return fmt.Errorf("corpus signal checkpoint completion time is invalid")
	}
	if math.IsNaN(checkpoint.TrustBlend) || math.IsInf(checkpoint.TrustBlend, 0) ||
		checkpoint.TrustBlend < 0 || checkpoint.TrustBlend > 1 {
		return fmt.Errorf("corpus signal checkpoint trust blend is invalid")
	}
	if err := validateCheckpointEvidence(checkpoint); err != nil {
		return err
	}
	return validateCheckpointTrustDomains(checkpoint.TrustDomains)
}

func validateCheckpointEvidence(checkpoint Checkpoint) error {
	if err := validateAuthority(checkpoint.Authority); err != nil {
		return err
	}
	if err := validateCitations(checkpoint.Citations); err != nil {
		return err
	}
	if err := validateVocabulary(checkpoint.Spelling); err != nil {
		return fmt.Errorf("invalid spelling checkpoint: %w", err)
	}
	if err := validateVocabulary(checkpoint.WordForms); err != nil {
		return fmt.Errorf("invalid word-form checkpoint: %w", err)
	}
	return nil
}

func validateCheckpointTrustDomains(domains []string) error {
	seenTrustDomains := make(map[string]struct{}, len(domains))
	for _, domain := range domains {
		if !validCheckpointDomain(domain) {
			return fmt.Errorf("invalid checkpoint trust domain %q", domain)
		}
		if _, exists := seenTrustDomains[domain]; exists {
			return fmt.Errorf("duplicate checkpoint trust domain %q", domain)
		}
		seenTrustDomains[domain] = struct{}{}
	}

	return nil
}

func validateAuthority(authority hostrank.AuthorityTable) error {
	var invalid string
	found := false
	authority.Each(func(domain string, evidence hostrank.AuthorityEvidence) {
		if !validCheckpointDomain(domain) || math.IsNaN(evidence.Score) ||
			math.IsInf(evidence.Score, 0) || evidence.Score < 0 || evidence.Score > 1 ||
			math.IsNaN(evidence.Confidence) || math.IsInf(evidence.Confidence, 0) ||
			evidence.Confidence < 0 || evidence.Confidence > 1 {
			invalid = domain
			found = true
		}
	})
	if found {
		return fmt.Errorf("invalid checkpoint authority for %q", invalid)
	}
	return nil
}

func validateCitations(citations []hostrank.Citation) error {
	for _, citation := range citations {
		if len(citation.SourceURL) > maximumCheckpointURLBytes ||
			len(citation.TargetURL) > maximumCheckpointURLBytes {
			return fmt.Errorf("checkpoint citation URL exceeds limit")
		}
	}
	sample := hostrank.NewCitationSample()
	sample.Add(citations...)
	if len(sample.Citations()) != len(citations) {
		return fmt.Errorf("checkpoint citations contain invalid or duplicate evidence")
	}

	return nil
}

func validateVocabulary(vocabulary map[string]int) error {
	for term, frequency := range vocabulary {
		if term == "" || term != strings.TrimSpace(term) ||
			len(term) > maximumCheckpointVocabularyTermBytes || frequency <= 0 {
			return fmt.Errorf("invalid checkpoint vocabulary term %q", term)
		}
	}

	return nil
}

func validCheckpointDomain(domain string) bool {
	return domain != "" && domain == strings.TrimSpace(domain) &&
		domain == strings.ToLower(domain) && len(domain) <= maximumCheckpointDomainBytes
}

func cloneCheckpoint(checkpoint Checkpoint) Checkpoint {
	citations := make([]hostrank.Citation, len(checkpoint.Citations))
	for index, citation := range checkpoint.Citations {
		citations[index] = hostrank.Citation{
			SourceURL:  strings.Clone(citation.SourceURL),
			TargetURL:  strings.Clone(citation.TargetURL),
			Confidence: citation.Confidence,
		}
	}
	spelling := cloneVocabulary(checkpoint.Spelling)
	wordForms := cloneVocabulary(checkpoint.WordForms)
	hostLinks := hostlinkgraph.Clone(checkpoint.HostLinks)
	trustDomains := make([]string, len(checkpoint.TrustDomains))
	for index, domain := range checkpoint.TrustDomains {
		trustDomains[index] = strings.Clone(domain)
	}

	return Checkpoint{
		Authority:            checkpoint.Authority,
		Citations:            citations,
		Spelling:             spelling,
		WordForms:            wordForms,
		WordFormsReady:       checkpoint.WordFormsReady,
		HostLinks:            hostLinks,
		HostLinksReady:       checkpoint.HostLinksReady,
		TrustDomains:         trustDomains,
		TrustBlend:           checkpoint.TrustBlend,
		CompletedAtUnixMilli: checkpoint.CompletedAtUnixMilli,
		Graph: hostrank.DomainGraph{
			Domains: slices.Clone(checkpoint.Graph.Domains),
			Edges:   slices.Clone(checkpoint.Graph.Edges),
		},
		GraphSlot:     checkpoint.GraphSlot,
		GraphDomains:  checkpoint.GraphDomains,
		GraphEdges:    checkpoint.GraphEdges,
		AuthoritySlot: checkpoint.AuthoritySlot,
		Generation:    checkpoint.Generation,
	}
}

func cloneVocabulary(vocabulary map[string]int) map[string]int {
	cloned := make(map[string]int, len(vocabulary))
	for term, frequency := range vocabulary {
		cloned[strings.Clone(term)] = frequency
	}

	return cloned
}
