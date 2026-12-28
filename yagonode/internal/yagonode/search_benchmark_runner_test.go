package yagonode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/contentprior"
	"github.com/D4rk4/yago/yagonode/internal/contentquality"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
	"github.com/D4rk4/yago/yagonode/internal/shardvault"
	"github.com/D4rk4/yago/yagonode/internal/yacysearch"
	"github.com/D4rk4/yago/yagonode/test/fixtures/searchbenchmark"
)

type benchmarkDirectory struct {
	documentstore.DocumentSetDirectory
	documentstore.DocumentSetPresence
	reads  atomic.Int64
	failed atomic.Bool
}

func (d *benchmarkDirectory) Document(
	ctx context.Context,
	id string,
) (documentstore.Document, bool, error) {
	d.reads.Add(1)
	doc, found, err := d.DocumentSetDirectory.Document(ctx, id)
	if err != nil {
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			d.failed.Store(true)
		}
		return doc, found, fmt.Errorf("read benchmark document: %w", err)
	}
	return doc, found, nil
}

func (d *benchmarkDirectory) Documents(
	ctx context.Context,
	ids []string,
) ([]documentstore.Document, []bool, error) {
	d.reads.Add(int64(len(ids)))
	docs, found, err := d.DocumentSetDirectory.Documents(ctx, ids)
	if err != nil {
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			d.failed.Store(true)
		}
		return docs, found, fmt.Errorf("read benchmark documents: %w", err)
	}
	return docs, found, nil
}

type benchmarkCapture struct {
	searchcore.Searcher  `json:"-"`
	partial, lower, lost atomic.Bool
	mutex                sync.Mutex
	FailureNames         []benchmarkFailure `json:"failure_names"`
}

func (s *benchmarkCapture) Search(
	ctx context.Context,
	req searchcore.Request,
) (searchcore.Response, error) {
	response, err := s.Searcher.Search(ctx, req)
	if len(response.PartialFailures) > 0 {
		s.partial.Store(true)
		s.mutex.Lock()
		for _, failure := range response.PartialFailures {
			labels := searchcore.FailureDiagnosticCounts([]searchcore.PartialFailure{failure})
			stage, cause := "other", searchcore.FailureCauseLabel(failure.Diagnostic.Cause)
			if len(labels) != 0 {
				stage = labels[0].Stage
			}
			source := "other"
			if searchcore.FailureStageForSource(failure.Source) != searchcore.FailureStageUnknown {
				source = failure.SourceLabel()
			} else if failure.Diagnostic.Stage == searchcore.FailureStageRemotePeer {
				source = "remote-peer"
			}
			s.FailureNames = append(s.FailureNames, benchmarkFailure{
				Source: source, Stage: stage, Cause: cause,
			})
		}
		s.mutex.Unlock()
	}
	if benchmarkLowerBound(response) {
		s.lower.Store(true)
	}
	if response.LostSourceFailures() > 0 {
		s.lost.Store(true)
	}
	if err != nil {
		return response, fmt.Errorf("search benchmark: %w", err)
	}
	return response, nil
}

func benchmarkIdentity(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func benchmarkLocal(rawURL string) bool {
	sum := sha256.Sum256([]byte(rawURL))
	return int(sum[0]) < 179
}

func benchmarkDocument(source searchbenchmark.Document) documentstore.Document {
	published, _ := time.Parse(time.RFC3339, source.PublishedAt)
	observed, _ := time.Parse(time.RFC3339, searchbenchmark.ObservationDate)
	contentType := "text/html"
	if strings.HasSuffix(source.URL, ".pdf") {
		contentType = "application/pdf"
	}
	evidence := contentprior.Analyze(source.Text)
	return documentstore.Document{
		NormalizedURL: source.URL, Title: source.Title, ExtractedText: source.Text,
		Language: source.Language, ContentType: contentType, PublishedAt: published,
		FetchedAt:      observed,
		DateConfidence: 1, DateSource: "fixture", ContentHash: benchmarkIdentity(source.Text),
		ClusterID: source.Cluster,
		ContentQuality: documentstore.ContentQualityEvidence{
			Known:                evidence.Known,
			Score:                evidence.Score,
			FunctionWordFraction: evidence.FunctionWordFraction,
			SymbolFraction:       evidence.SymbolFraction,
			AlphabeticFraction:   evidence.AlphabeticFraction,
			UniqueTokenFraction:  evidence.UniqueTokenFraction,
			SpamRisk:             evidence.SpamRisk,
		},
	}
}

func benchmarkAdmissionRule(source searchbenchmark.Document) string {
	if strings.HasSuffix(source.URL, ".pdf") {
		return ""
	}
	rule := contentquality.RejectionRule(source.Text)
	if rule == "empty" && strings.TrimSpace(source.Title) != "" {
		return ""
	}
	return rule
}

func benchmarkSyntheticPath() string {
	return filepath.Join(
		"..",
		"..",
		"test",
		"fixtures",
		"searchbenchmark",
		"testdata",
		"synthetic.json",
	)
}

func benchmarkInputIdentity(t *testing.T, answers benchmarkAnswers) string {
	t.Helper()
	corpus := os.Getenv("YAGO_SEARCH_BENCHMARK_CORPUS")
	queries := os.Getenv("YAGO_SEARCH_BENCHMARK_QUERIES")
	if corpus == "" && queries == "" {
		corpus, queries = benchmarkSyntheticPath(), benchmarkSyntheticPath()
	}
	if corpus == "" || queries == "" {
		t.Fatal("both benchmark input paths are required")
	}
	hashes := make([]byte, 0, 3*sha256.Size)
	for _, path := range []string{corpus, queries} {
		hashes = append(hashes, benchmarkInputFileHash(t, path)...)
	}
	if path := os.Getenv("YAGO_SEARCH_BENCHMARK_ANSWERS"); path != "" {
		hashes = append(hashes, benchmarkInputFileHash(t, path)...)
	} else {
		data, err := json.Marshal(answers)
		if err != nil {
			t.Fatal("encode recorded answers")
		}
		sum := sha256.Sum256(data)
		hashes = append(hashes, sum[:]...)
	}
	sum := sha256.Sum256(hashes)
	return hex.EncodeToString(sum[:])
}

func benchmarkInputFileHash(t *testing.T, path string) []byte {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal("open benchmark input")
	}
	defer func() { _ = file.Close() }()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		t.Fatal("read benchmark input")
	}
	return hash.Sum(nil)
}

func loadBenchmarkSet(t *testing.T) searchbenchmark.JudgedSet {
	t.Helper()
	corpus, queries := os.Getenv(
		"YAGO_SEARCH_BENCHMARK_CORPUS",
	), os.Getenv(
		"YAGO_SEARCH_BENCHMARK_QUERIES",
	)
	if corpus == "" && queries == "" {
		data, err := os.ReadFile(benchmarkSyntheticPath())
		if err != nil {
			t.Fatal(err)
		}
		var set searchbenchmark.JudgedSet
		if err := json.Unmarshal(data, &set); err != nil {
			t.Fatal(err)
		}
		return set
	}
	if corpus == "" || queries == "" {
		t.Fatal("both benchmark input paths are required")
	}
	documents, err := os.Open(corpus)
	if err != nil {
		t.Fatal("open benchmark corpus")
	}
	defer func() { _ = documents.Close() }()
	queryFile, err := os.Open(queries)
	if err != nil {
		t.Fatal("open benchmark queries")
	}
	defer func() { _ = queryFile.Close() }()
	set, err := searchbenchmark.ImportJudgedSet(documents, queryFile)
	if err != nil {
		t.Fatal(err)
	}
	return set
}

type benchmarkPublic struct {
	mux       *http.ServeMux
	capture   *benchmarkCapture
	index     *benchmarkIndex
	directory *benchmarkDirectory
	docs      map[string]searchbenchmark.Document
	sources   *benchmarkRecordedSources
}

func runBenchmark(
	t *testing.T,
	set searchbenchmark.JudgedSet,
	answers benchmarkAnswers,
) []benchmarkResult {
	t.Helper()
	root := t.TempDir()
	vault, err := shardvault.Open(filepath.Join(root, "vault"), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = vault.Close() }()
	raw, receiver, err := documentstore.Open(vault)
	if err != nil {
		t.Fatal(err)
	}
	directory := &benchmarkDirectory{
		DocumentSetDirectory: raw.(documentstore.DocumentSetDirectory),
		DocumentSetPresence:  raw.(documentstore.DocumentSetPresence),
	}
	index, err := searchindex.NewBleveDiskIndex(
		t.Context(),
		filepath.Join(root, "index"),
		directory,
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = index.Close() }()
	var admitted []documentstore.Document
	for _, source := range set.Documents {
		if benchmarkLocal(source.URL) && benchmarkAdmissionRule(source) == "" {
			admitted = append(admitted, benchmarkDocument(source))
		}
	}
	benchmarkIndexDocuments(t, receiver, index, admitted)
	docs := make(map[string]searchbenchmark.Document, len(set.Documents))
	for _, doc := range set.Documents {
		docs[doc.URL] = doc
	}
	sources := &benchmarkRecordedSources{answers: answers}
	rows := make([]benchmarkResult, 0, len(set.Queries)*3)
	for _, scope := range []string{"local", "swarm", "global"} {
		for _, query := range set.Queries {
			public := benchmarkPublic{
				index: &benchmarkIndex{
					CachedSearchIndex: searchindex.NewCachedSearchIndex(index, 0),
				},
				directory: directory,
				docs:      docs,
				sources:   sources,
			}
			public = public.mount(
				newBenchmarkPeerSearch(t, sources, docs),
				benchmarkWebClient(sources, docs),
				scope,
			)
			rows = append(rows, public.query(t, query, scope))
		}
	}
	return rows
}

func benchmarkIndexDocuments(
	t *testing.T, receiver documentstore.DocumentReceiver, index searchindex.BatchIndexer,
	admitted []documentstore.Document,
) {
	t.Helper()
	for start := 0; start < len(admitted); start += 100 {
		batch := admitted[start:min(start+100, len(admitted))]
		receipt, receiveErr := receiver.Receive(t.Context(), batch)
		if receiveErr != nil || receipt.Stored != len(batch) ||
			len(receipt.CommittedDocuments) != len(batch) {
			t.Fatalf(
				"store benchmark documents: stored=%d committed=%d error=%v",
				receipt.Stored,
				len(receipt.CommittedDocuments),
				receiveErr,
			)
		}
		if err := index.IndexBatch(t.Context(), receipt.CommittedDocuments); err != nil {
			t.Fatal(err)
		}
	}
}

func (public benchmarkPublic) mount(
	remote searchcore.Searcher,
	client *http.Client,
	scope string,
) benchmarkPublic {
	index, directory := public.index, public.directory
	web := webFallbackConfig{Privacy: webFallbackPrivacyDisabled}
	if scope == "global" {
		web = webFallbackConfig{
			Privacy:    webFallbackPrivacyAlways,
			Provider:   webFallbackProviderDDGS,
			Backend:    "mojeek",
			MaxResults: 10,
			Timeout:    time.Second,
		}
	}
	assembly := publicSearchAssembly{
		storage: nodeStorage{searchIndex: index, documentDirectory: directory},
		toggles: newRuntimeToggles(nodeConfig{WebFallback: web}), client: client, webFallback: web,
		rankingWeights: searchindex.DefaultRankingWeights,
	}
	capture := &benchmarkCapture{
		Searcher: assemblePublicSearcher(
			newLocalRankingSearcher(index, assembly.rankingWeights, nil),
			remote,
			assembly,
		),
	}
	mux := http.NewServeMux()
	yacysearch.MountJSON(mux, capture)
	public.mux, public.capture = mux, capture
	return public
}

func (public benchmarkPublic) query(
	t *testing.T,
	query searchbenchmark.JudgedQuery,
	scope string,
) benchmarkResult {
	t.Helper()
	if public.sources != nil {
		identity := benchmarkIdentity(query.ID)
		public.sources.present.Store(&identity)
	}
	public.reset()
	beforeIO, ioOK := benchmarkReadBytes()
	started := time.Now()
	first, status := public.page(t, query, scope, 0)
	elapsed := time.Since(started)
	afterIO, afterOK := benchmarkReadBytes()
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	row := benchmarkMakeResult(query, scope, first, public.docs)
	row.RunDate = started.UTC().Format(time.DateOnly)
	if public.sources != nil {
		answer, err := public.sources.answer()
		if err != nil {
			t.Fatal(err)
		}
		row.RecordedWebEmpty = len(answer.Web) == 0
	}
	row.Status, row.LatencyNanos, row.Reads = status, elapsed.Nanoseconds(), public.directory.reads.Load()
	if benchmarkPartialAvailable() {
		value := public.index.partial.Load()
		row.Partial = &value
	}
	if benchmarkLowerBoundAvailable() {
		value := public.capture.lower.Load()
		row.LowerBound = &value
	}
	row.LostSource, row.PartialFailures = public.capture.lost.Load(), public.capture.partial.Load()
	public.capture.mutex.Lock()
	row.FailureNames = slices.Clone(public.capture.FailureNames)
	public.capture.mutex.Unlock()
	row.HeapBytes, row.VmHWMBytes = memory.HeapInuse, benchmarkVmHWM()
	if ioOK && afterOK && afterIO >= beforeIO {
		value := afterIO - beforeIO
		row.ReadBytes = &value
	}
	deep, page := slices.Clone(first), first
	for offset := 10; status == http.StatusOK && len(page) == 10 && offset < 100; offset += 10 {
		page, status = public.page(t, query, scope, offset)
		if status != http.StatusOK {
			row.WalkFailed = true
			deep = nil
			break
		}
		deep = append(deep, page...)
	}
	if public.index.failed.Load() || public.directory.failed.Load() {
		t.Fatal("benchmark index or document read failed")
	}
	row.DeepResults = benchmarkCandidates(query.Origin, deep, public.docs)
	return row
}

func (public benchmarkPublic) reset() {
	public.capture.partial.Store(false)
	public.capture.lower.Store(false)
	public.capture.lost.Store(false)
	public.capture.mutex.Lock()
	public.capture.FailureNames = nil
	public.capture.mutex.Unlock()
	public.index.partial.Store(false)
	public.index.failed.Store(false)
	public.directory.failed.Store(false)
	public.directory.reads.Store(0)
}

func (public benchmarkPublic) page(
	t *testing.T,
	query searchbenchmark.JudgedQuery,
	scope string,
	offset int,
) ([]string, int) {
	t.Helper()
	resource := "global"
	if scope == "local" {
		resource = "local"
	}
	values := url.Values{
		"query":          {query.Query},
		"resource":       {resource},
		"maximumRecords": {"10"},
		"startRecord":    {strconv.Itoa(offset)},
	}
	response := httptest.NewRecorder()
	public.mux.ServeHTTP(
		response,
		httptest.NewRequestWithContext(
			t.Context(),
			http.MethodGet,
			"/yacysearch.json?"+values.Encode(),
			nil,
		),
	)
	if response.Code != http.StatusOK {
		return nil, response.Code
	}
	var payload struct {
		Channels []struct {
			Items []struct {
				Link string `json:"link"`
			} `json:"items"`
		} `json:"channels"`
	}
	if json.Unmarshal(response.Body.Bytes(), &payload) != nil || len(payload.Channels) != 1 {
		t.Fatal("decode public benchmark answer")
	}
	var urls []string
	for _, item := range payload.Channels[0].Items {
		urls = append(urls, item.Link)
	}
	return urls, response.Code
}

func benchmarkReadBytes() (uint64, bool) {
	data, err := os.ReadFile("/proc/self/io")
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Split(string(data), "\n") {
		var value uint64
		if _, err := fmt.Sscanf(line, "read_bytes: %d", &value); err == nil {
			return value, true
		}
	}
	return 0, false
}

func benchmarkVmHWM() *uint64 {
	data, _ := os.ReadFile("/proc/self/status")
	for _, line := range strings.Split(string(data), "\n") {
		var value uint64
		if _, err := fmt.Sscanf(line, "VmHWM: %d kB", &value); err == nil {
			value *= 1024
			return &value
		}
	}
	return nil
}

func TestSearchBenchmarkRun(t *testing.T) {
	output := os.Getenv("YAGO_SEARCH_BENCHMARK_OUTPUT")
	if output == "" {
		return
	}
	set := loadBenchmarkSet(t)
	summary, err := searchbenchmark.ValidateJudgedSet(set)
	if err != nil {
		t.Fatal(err)
	}
	answers := loadBenchmarkAnswers(t, set)
	identity := benchmarkInputIdentity(t, answers)
	rows := runBenchmark(t, set, answers)
	for index := range rows {
		rows[index].JudgmentSummary = &summary
		rows[index].InputIdentity = identity
	}
	data, err := json.MarshalIndent(rows, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, data, 0o600); err != nil {
		t.Fatal(err)
	}
}
