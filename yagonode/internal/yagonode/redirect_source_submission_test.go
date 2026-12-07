package yagonode

import (
	"context"
	"crypto/sha256"
	"net"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagocrawlcontract/crawlrpc"
	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/recrawlfrontier"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const (
	redirectSubmissionWorker  = "identity-worker"
	redirectSubmissionSession = "identity-session"
)

type redirectSubmissionRun struct {
	storage nodeStorage
	vault   *vault.Vault
	runtime *crawlRuntime
	client  crawlrpc.CrawlExchangeClient
	profile yagocrawlcontract.CrawlProfile
	lease   string
}

func newRedirectSubmissionRun(t *testing.T) *redirectSubmissionRun {
	t.Helper()
	var listenConfig net.ListenConfig
	listener, err := listenConfig.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	storageVault := openTestVault(t)
	storage, err := openNodeStorage(t.Context(), storageVault, "")
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := buildCrawlRuntime(
		t.Context(),
		crawlConfig{ListenAddr: address},
		nodeIdentity(testConfig(t)),
		storage,
		storageVault,
	)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { runtime.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done; runtime.Close() })
	connection, err := grpc.NewClient(
		address,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	profile := yagocrawlcontract.NewCrawlProfile(yagocrawlcontract.CrawlProfile{
		Name: "Identity", RecrawlIfOlder: time.Hour,
	})
	order := yagocrawlcontract.CrawlOrder{
		Profile: profile, Provenance: []byte("synthetic-run"),
		Requests: []yagocrawlcontract.CrawlRequest{{URL: "https://example.test/requested"}},
	}
	if _, err := runtime.orderQueue().PublishOnce(t.Context(), "", order); err != nil {
		t.Fatal(err)
	}
	client := crawlrpc.NewCrawlExchangeClient(connection)
	stream, err := client.StreamOrders(ctx, &crawlrpc.WorkerRegistration{
		WorkerId: redirectSubmissionWorker, WorkerSessionId: redirectSubmissionSession,
	})
	if err != nil {
		t.Fatal(err)
	}
	message, err := stream.Recv()
	if err != nil || message.GetLeaseId() == "" {
		t.Fatalf("leased order = %+v, error = %v", message, err)
	}
	return &redirectSubmissionRun{
		storage,
		storageVault,
		runtime,
		client,
		profile,
		message.GetLeaseId(),
	}
}

func (r *redirectSubmissionRun) submit(
	t *testing.T,
	batch yagocrawlcontract.IngestBatch,
	accepted bool,
) {
	t.Helper()
	batch.ProfileHandle = r.profile.Handle
	batch.Provenance = []byte("synthetic-run")
	data, err := yagocrawlcontract.MarshalIngestBatch(batch)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ack, err := r.client.SubmitIngest(ctx, &crawlrpc.IngestBatchMessage{
		BatchJson: data, LeaseId: r.lease,
		WorkerId: redirectSubmissionWorker, WorkerSessionId: redirectSubmissionSession,
	})
	if accepted {
		if err != nil || ack.GetRejected() {
			t.Fatalf("valid submission = %+v, %v", ack, err)
		}
	} else if status.Code(err) != codes.Unavailable {
		t.Fatalf("oversized submission = %+v, %v, want Unavailable", ack, err)
	}
}

func (r *redirectSubmissionRun) requireObservation(t *testing.T, url string, want bool) {
	t.Helper()
	key := sha256.Sum256([]byte(url))
	var found bool
	if err := r.vault.View(t.Context(), func(tx *vault.Txn) error {
		_, found = tx.ReadBucketValue("crawl_url_observations", vault.Key(key[:]))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if found != want {
		t.Fatalf("observation present = %v, want %v", found, want)
	}
}

func TestSubmitIngestRedirectSourceIdentityBoundary(t *testing.T) {
	for _, test := range []struct {
		name string
		size int
		seed bool
	}{
		{"at limit", yagomodel.MaximumURLIdentityBytes, false},
		{"over limit", yagomodel.MaximumURLIdentityBytes + 1, false},
		{"over limit preserves binding", yagomodel.MaximumURLIdentityBytes + 1, true},
	} {
		t.Run(
			test.name,
			func(t *testing.T) { verifyRedirectSourceSubmission(t, test.size, test.seed) },
		)
	}
}

func verifyRedirectSourceSubmission(t *testing.T, size int, seed bool) {
	t.Helper()
	const prefix = "https://example.test/"
	const target = "https://example.test/target"
	at := conditionalBase
	run := newRedirectSubmissionRun(t)
	batch := runtimeRedirectBatch(target, "identity", at)
	batch.RedirectSourceURL = prefix + strings.Repeat("x", size-len(prefix))
	batch.ResponseValidators = firstValidators()
	accepted := size == yagomodel.MaximumURLIdentityBytes
	binding := recrawlfrontier.ValidatorBinding{
		DocumentURL: target,
		Validators:  *firstValidators(),
		Revision:    firstRevision(),
		ObservedAt:  at,
	}
	if seed {
		run.seedBinding(t, batch.RedirectSourceURL, binding, at)
	}
	run.submit(t, batch, accepted)
	if _, found, err := run.storage.documentDirectory.Document(
		t.Context(),
		target,
	); err != nil ||
		found != accepted {
		t.Fatalf("document present = %v, error = %v, want %v", found, err, accepted)
	}
	for _, url := range []string{target, batch.RedirectSourceURL} {
		run.requireObservation(t, url, accepted)
	}
	got, found, err := run.runtime.frontier.ValidatorBinding(t.Context(), batch.RedirectSourceURL)
	if err != nil || found != seed || (seed && got != binding) {
		t.Fatalf("binding = %+v, present = %v, error = %v", got, found, err)
	}
	if targetBinding, found, err := run.runtime.frontier.ValidatorBinding(
		t.Context(),
		target,
	); err != nil ||
		found {
		t.Fatalf("target binding = %+v, present = %v, error = %v", targetBinding, found, err)
	}
	run.requireSchedule(t, batch.RedirectSourceURL, at, accepted, seed)
}

func (r *redirectSubmissionRun) seedBinding(
	t *testing.T,
	source string,
	binding recrawlfrontier.ValidatorBinding,
	at time.Time,
) {
	t.Helper()
	if err := r.runtime.frontier.Observe(
		t.Context(), source, r.profile.Handle, time.Hour, at.Add(-time.Hour),
	); err != nil {
		t.Fatal(err)
	}
	if err := r.runtime.frontier.BindHTTPValidators(
		t.Context(),
		source,
		binding,
		binding.ObservedAt,
		"",
	); err != nil {
		t.Fatal(err)
	}
}

func (r *redirectSubmissionRun) requireSchedule(
	t *testing.T,
	source string,
	at time.Time,
	accepted, seed bool,
) {
	t.Helper()
	dueAt := at.Add(time.Hour)
	if seed {
		dueAt = at
	}
	early, err := r.runtime.frontier.ClaimDue(t.Context(), dueAt.Add(-time.Nanosecond), 10)
	if err != nil || len(early) != 0 {
		t.Fatalf("early due = %+v, error = %v", early, err)
	}
	due, err := r.runtime.frontier.ClaimDue(t.Context(), dueAt, 10)
	if !accepted && !seed {
		if err != nil || len(due) != 0 {
			t.Fatalf("refused submission due = %+v, error = %v, want no schedule", due, err)
		}
		return
	}
	if err != nil || len(due) != 1 || due[0].URL != source ||
		due[0].ProfileHandle != r.profile.Handle {
		t.Fatalf("due = %+v, error = %v, want the exact requested URL", due, err)
	}
}
