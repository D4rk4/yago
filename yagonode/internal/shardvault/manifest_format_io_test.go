package shardvault

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"syscall"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

var errManifestFormatTest = errors.New("manifest format test failure")

type manifestFormatFile struct {
	*os.File
	failWrite  bool
	shortWrite bool
	failSync   bool
	failClose  bool
	events     *[]string
}

func (f *manifestFormatFile) Write(p []byte) (int, error) {
	*f.events = append(*f.events, "write")
	if f.failWrite {
		return 0, errManifestFormatTest
	}
	if f.shortWrite {
		return 0, nil
	}
	written, err := f.File.Write(p)
	if err != nil {
		return written, fmt.Errorf("write test manifest: %w", err)
	}
	return written, nil
}

func (f *manifestFormatFile) Sync() error {
	*f.events = append(*f.events, "file sync")
	if f.failSync {
		return errManifestFormatTest
	}
	if err := f.File.Sync(); err != nil {
		return fmt.Errorf("sync test manifest: %w", err)
	}
	return nil
}

func (f *manifestFormatFile) Close() error {
	*f.events = append(*f.events, "close")
	err := f.File.Close()
	if f.failClose {
		return errManifestFormatTest
	}
	if err != nil {
		return fmt.Errorf("close test manifest: %w", err)
	}
	return nil
}

func TestManifestFormatPublicationFailures(t *testing.T) {
	for _, stage := range []string{"create", "write", "short write", "file sync", "close", "rename", "directory sync"} {
		t.Run(stage, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, manifestName)
			original := []byte(`{"version":2,"level":3,"split":2}`)
			if err := os.WriteFile(path, original, 0o600); err != nil {
				t.Fatalf("write manifest: %v", err)
			}
			events := installManifestFormatFailure(t, stage)
			wantErr := errManifestFormatTest
			if stage == "short write" {
				wantErr = io.ErrShortWrite
			}
			if _, err := openEngine(dir, 1<<20); !errors.Is(err, wantErr) {
				t.Fatalf("open error = %v", err)
			}
			raw := readManifestBytes(t, path)
			if stage == "directory sync" {
				assertManifestVersion(t, path)
			} else if !bytes.Equal(raw, original) {
				t.Fatalf("manifest changed after %s: %q", stage, raw)
			}
			assertManifestFormatPrefix(t, *events, stage)
			remaining, err := filepath.Glob(path + manifestStartupSuffix + "-*")
			if err != nil || len(remaining) != 0 {
				t.Fatalf("startup temporary files = %v, %v", remaining, err)
			}
		})
	}
}

func installManifestFormatFailure(t *testing.T, stage string) *[]string {
	t.Helper()
	originalCreate, originalRename, originalSync := createManifestFile, renameManifestFile, syncManifestFile
	t.Cleanup(func() {
		createManifestFile, renameManifestFile, syncManifestFile = originalCreate, originalRename, originalSync
	})
	events := new([]string)
	createManifestFile = func(path string) (manifestFile, error) {
		*events = append(*events, "create")
		if stage == "create" {
			return nil, errManifestFormatTest
		}
		file, err := originalCreate(path)
		if err != nil {
			return nil, err
		}
		return &manifestFormatFile{
			File:       file.(*os.File),
			failWrite:  stage == "write",
			shortWrite: stage == "short write",
			failSync:   stage == "file sync",
			failClose:  stage == "close",
			events:     events,
		}, nil
	}
	renameManifestFile = func(oldPath, newPath string) error {
		*events = append(*events, "rename")
		if stage == "rename" {
			return errManifestFormatTest
		}
		return originalRename(oldPath, newPath)
	}
	syncManifestFile = func(file *os.File) error {
		info, err := file.Stat()
		if err != nil {
			return fmt.Errorf("stat test manifest: %w", err)
		}
		if info.IsDir() {
			*events = append(*events, "directory sync")
			if stage == "directory sync" {
				return errManifestFormatTest
			}
		} else {
			*events = append(*events, "existing file sync")
			if stage == "existing file sync" {
				return errManifestFormatTest
			}
		}
		return originalSync(file)
	}
	return events
}

func assertManifestFormatPrefix(t *testing.T, events []string, failed string) {
	t.Helper()
	want := map[string][]string{
		"create":         {"create"},
		"write":          {"create", "write", "close"},
		"short write":    {"create", "write", "close"},
		"file sync":      {"create", "write", "file sync", "close"},
		"close":          {"create", "write", "file sync", "close"},
		"rename":         {"create", "write", "file sync", "close", "rename"},
		"directory sync": {"create", "write", "file sync", "close", "rename", "directory sync"},
	}
	if !reflect.DeepEqual(events, want[failed]) {
		t.Fatalf("events = %v, want %v", events, want[failed])
	}
}

func TestManifestFormatPublicationPrecedesShardOpen(t *testing.T) {
	for _, stage := range []string{"success", "directory sync"} {
		t.Run(stage, func(t *testing.T) {
			dir := t.TempDir()
			events := installManifestFormatFailure(t, stage)
			originalOpen := openBolt
			t.Cleanup(func() { openBolt = originalOpen })
			openBolt = func(path string, mode os.FileMode, options *bolt.Options) (*bolt.DB, error) {
				*events = append(*events, "shard open")
				return originalOpen(path, mode, options)
			}
			opened, err := openEngine(dir, 1<<20)
			if stage == "directory sync" {
				if !errors.Is(err, errManifestFormatTest) {
					t.Fatalf("open error = %v", err)
				}
				assertManifestFormatPrefix(t, *events, stage)
				return
			}
			if err != nil {
				t.Fatalf("open: %v", err)
			}
			if err := opened.Close(); err != nil {
				t.Fatalf("close: %v", err)
			}
			assertManifestPublicationOrder(t, dir, *events)
			assertManifestVersion(t, filepath.Join(dir, manifestName))
		})
	}
}

func assertManifestPublicationOrder(t *testing.T, dir string, events []string) {
	t.Helper()
	want := []string{"create", "write", "file sync", "close", "rename"}
	current, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("resolve directory: %v", err)
	}
	current, err = filepath.Abs(current)
	if err != nil {
		t.Fatalf("absolute directory: %v", err)
	}
	for {
		want = append(want, "directory sync")
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		current = parent
	}
	for range minShards {
		want = append(want, "shard open")
	}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("events = %v, want %v", events, want)
	}
}

func TestManifestFormatExistingV3SyncWithoutRewrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "vault")
	created, err := openEngine(dir, 1<<20)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := created.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	path := filepath.Join(dir, manifestName)
	before := readManifestBytes(t, path)
	events := installManifestFormatFailure(t, "directory sync")
	if _, err := openEngine(dir, 1<<20); !errors.Is(err, errManifestFormatTest) {
		t.Fatalf("open error = %v", err)
	}
	if got := readManifestBytes(t, path); !bytes.Equal(got, before) {
		t.Fatalf("manifest changed: %q", got)
	}
	if fmt.Sprint(*events) != "[existing file sync directory sync]" {
		t.Fatalf("events = %v", *events)
	}
}

func TestManifestFormatExistingV3CloseFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, manifestName)
	original := []byte(`{"version":3,"level":3,"split":2}`)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	originalSync := syncManifestFile
	t.Cleanup(func() { syncManifestFile = originalSync })
	manifestSyncs, directorySyncs := 0, 0
	syncManifestFile = func(file *os.File) error {
		if file.Name() != path {
			directorySyncs++
			return originalSync(file)
		}
		manifestSyncs++
		if err := originalSync(file); err != nil {
			return fmt.Errorf("sync test manifest: %w", err)
		}
		if err := file.Close(); err != nil {
			return fmt.Errorf("close test manifest: %w", err)
		}
		return nil
	}
	_, err := loadOrCreateManifest(dir, 8)
	if manifestSyncs != 1 || directorySyncs != 0 {
		t.Fatalf(
			"sync calls after close failure: manifest %d, directories %d",
			manifestSyncs,
			directorySyncs,
		)
	}
	if !errors.Is(err, os.ErrClosed) {
		t.Fatalf("close error = %v", err)
	}
	if got := readManifestBytes(t, path); !bytes.Equal(got, original) {
		t.Fatalf("manifest changed after close failure: %q", got)
	}
	syncManifestFile = originalSync
	manifest, err := loadOrCreateManifest(dir, 8)
	if err != nil || manifest != (layoutManifest{Level: 3, Split: 2}) {
		t.Fatalf("healthy startup = %+v, %v", manifest, err)
	}
}

func TestManifestFormatExistingV3FileSyncFailure(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "vault")
	created, err := openEngine(dir, 1<<20)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := created.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	path := filepath.Join(dir, manifestName)
	before := readManifestBytes(t, path)
	events := installManifestFormatFailure(t, "existing file sync")
	if _, err := openEngine(dir, 1<<20); !errors.Is(err, errManifestFormatTest) {
		t.Fatalf("open error = %v", err)
	}
	if got := readManifestBytes(t, path); !bytes.Equal(got, before) {
		t.Fatalf("manifest changed: %q", got)
	}
	if !reflect.DeepEqual(*events, []string{"existing file sync"}) {
		t.Fatalf("events = %v", *events)
	}
}

func TestManifestFormatDirectoryAncestryRefusesUnreadableAncestor(t *testing.T) {
	base := t.TempDir()
	ancestor := filepath.Join(base, "ancestor")
	dir := filepath.Join(ancestor, "vault")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Chmod(ancestor, 0o100); err != nil {
		t.Fatalf("chmod ancestor: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(ancestor, 0o700) })
	probe, err := os.Open(ancestor)
	if err == nil {
		_ = probe.Close()
		t.Skip("current credentials bypass directory permissions")
	}
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("probe ancestor: %v", err)
	}
	if err := syncManifestDirectoryAncestry(dir); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("unreadable ancestor error = %v", err)
	}
	if err := os.Chmod(ancestor, 0o700); err != nil {
		t.Fatalf("restore ancestor: %v", err)
	}
	if err := syncManifestDirectoryAncestry(dir); err != nil {
		t.Fatalf("readable ancestor: %v", err)
	}
}

func TestManifestFormatDirectoryAncestryRefusesRemovedWorkingDirectory(t *testing.T) {
	base := t.TempDir()
	removed := filepath.Join(base, "removed")
	if err := os.Mkdir(removed, 0o700); err != nil {
		t.Fatalf("create directory: %v", err)
	}
	t.Chdir(removed)
	if err := os.Remove(removed); err != nil {
		t.Fatalf("remove working directory: %v", err)
	}
	if err := syncManifestDirectoryAncestry("."); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("removed working directory error = %v", err)
	}
	if err := syncManifestDirectoryAncestry(base); err != nil {
		t.Fatalf("absolute directory: %v", err)
	}
}

func TestManifestFormatDirectoryAncestryRefusesInvalidPaths(t *testing.T) {
	base := t.TempDir()
	if err := syncManifestDirectoryAncestry(
		filepath.Join(base, "missing"),
	); !errors.Is(
		err,
		os.ErrNotExist,
	) {
		t.Fatalf("missing directory error = %v", err)
	}
	if err := syncManifestDirectoryAncestry(filepath.Join(base, "\x00")); err == nil {
		t.Fatal("invalid directory accepted")
	}
	if err := syncManifestDirectoryAncestry(base); err != nil {
		t.Fatalf("valid directory: %v", err)
	}
}

func TestManifestFormatDirectoryAncestry(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target", "vault")
	if err := os.MkdirAll(target, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(filepath.Dir(target), link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	originalSync := syncManifestFile
	t.Cleanup(func() { syncManifestFile = originalSync })
	var paths []string
	syncManifestFile = func(file *os.File) error {
		paths = append(paths, file.Name())
		return originalSync(file)
	}
	if err := syncManifestDirectoryAncestry(filepath.Join(link, "vault")); err != nil {
		t.Fatalf("sync ancestry: %v", err)
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		t.Fatalf("absolute: %v", err)
	}
	var want []string
	for {
		want = append(want, resolved)
		parent := filepath.Dir(resolved)
		if parent == resolved {
			break
		}
		resolved = parent
	}
	if !reflect.DeepEqual(paths, want) {
		t.Fatalf("synced = %v, want %v", paths, want)
	}
}

func TestManifestFormatSplitPublicationFailures(t *testing.T) {
	for _, stage := range []string{"create", "write", "short write", "file sync", "close", "rename"} {
		t.Run(stage, func(t *testing.T) {
			assertManifestSplitFailure(t, stage)
		})
	}
}

func assertManifestSplitFailure(t *testing.T, stage string) {
	t.Helper()
	e := openTestEngine(t)
	want := writeRecords(t, e, 300)
	path := filepath.Join(e.dir, manifestName)
	before := readManifestBytes(t, path)
	routes := make(map[string]int, len(want))
	for key := range want {
		routes[key] = e.route(testBucket, vault.Key(key))
	}
	originalCreate, originalRename, originalSync := createManifestFile, renameManifestFile, syncManifestFile
	events := installManifestFormatFailure(t, stage)
	grew, err := e.SplitStep(context.Background())
	wantErr := errManifestFormatTest
	if stage == "short write" {
		wantErr = io.ErrShortWrite
	}
	if grew || !errors.Is(err, wantErr) {
		t.Fatalf("split = %t, %v", grew, err)
	}
	assertManifestFormatPrefix(t, *events, stage)
	if e.level != 3 || e.split != 0 || len(e.shards) != 8 {
		t.Fatalf("routing = %d/%d/%d", e.level, e.split, len(e.shards))
	}
	for key, route := range routes {
		if got := e.route(testBucket, vault.Key(key)); got != route {
			t.Fatalf("route %q = %d, want %d", key, got, route)
		}
	}
	if got := readManifestBytes(t, path); !bytes.Equal(got, before) {
		t.Fatalf("manifest changed after %s: %q", stage, got)
	}
	assertSameRecords(t, want, readAllRecords(t, e))
	if err := e.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	createManifestFile, renameManifestFile, syncManifestFile = originalCreate, originalRename, originalSync
	reopened, err := openEngine(e.dir, 1<<20)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	if reopened.level != 3 || reopened.split != 0 || len(reopened.shards) != 8 {
		t.Fatalf(
			"reopened routing = %d/%d/%d",
			reopened.level,
			reopened.split,
			len(reopened.shards),
		)
	}
	assertSameRecords(t, want, readAllRecords(t, reopened))
	grew, err = reopened.SplitStep(context.Background())
	if !grew || err != nil {
		t.Fatalf("healthy split = %t, %v", grew, err)
	}
	if reopened.level != 3 || reopened.split != 1 || len(reopened.shards) != 9 {
		t.Fatalf("healthy routing = %d/%d/%d", reopened.level, reopened.split, len(reopened.shards))
	}
	assertSameRecords(t, want, readAllRecords(t, reopened))
	assertManifestVersion(t, path)
}

func TestManifestFormatV3StartupOverlappingSplit(t *testing.T) {
	e := openTestEngine(t)
	want := writeRecords(t, e, 300)
	path := filepath.Join(e.dir, manifestName)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat manifest: %v", err)
	}
	originalSync := syncManifestFile
	entered := make(chan struct{})
	continueStartup := make(chan struct{})
	var resumeStartup sync.Once
	var startup sync.WaitGroup
	t.Cleanup(func() {
		resumeStartup.Do(func() { close(continueStartup) })
		startup.Wait()
		syncManifestFile = originalSync
	})
	syncManifestFile = func(file *os.File) error {
		info, err := file.Stat()
		if err != nil {
			return fmt.Errorf("stat test manifest: %w", err)
		}
		if os.SameFile(info, before) {
			close(entered)
			<-continueStartup
		}
		return originalSync(file)
	}
	type outcome struct {
		manifest layoutManifest
		err      error
	}
	result := make(chan outcome, 1)
	startup.Add(1)
	go func() {
		defer startup.Done()
		manifest, err := loadOrCreateManifest(e.dir, minShards)
		result <- outcome{manifest: manifest, err: err}
	}()
	<-entered
	if grew, err := e.SplitStep(context.Background()); err != nil || !grew {
		t.Fatalf("split = %t, %v", grew, err)
	}
	afterSplit := readManifestBytes(t, path)
	resumeStartup.Do(func() { close(continueStartup) })
	got := <-result
	if got.err != nil || got.manifest != (layoutManifest{Level: 3}) {
		t.Fatalf("startup = %+v, %v", got.manifest, got.err)
	}
	if afterStartup := readManifestBytes(t, path); !bytes.Equal(afterSplit, afterStartup) {
		t.Fatalf("startup replaced split manifest: %q to %q", afterSplit, afterStartup)
	}
	layout, _, err := parseManifest(path, afterSplit)
	if err != nil || layout != (layoutManifest{Level: 3, Split: 1}) {
		t.Fatalf("split manifest = %+v, %v", layout, err)
	}
	assertSameRecords(t, want, readAllRecords(t, e))
}

func TestManifestFormatConfinesLeaseLinks(t *testing.T) {
	for _, name := range []string{"relative inside", "relative outside", "absolute inside", "absolute outside"} {
		t.Run(name, func(t *testing.T) {
			assertManifestLeaseLink(t, name)
		})
	}
}

func assertManifestLeaseLink(t *testing.T, name string) {
	t.Helper()
	base := t.TempDir()
	dir := filepath.Join(base, "vault")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("create vault: %v", err)
	}
	manifestPath := filepath.Join(dir, manifestName)
	manifestBytes := []byte(`{"version":3,"level":3,"split":2}`)
	if err := os.WriteFile(manifestPath, manifestBytes, 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	target := filepath.Join(dir, "existing-lease")
	if name == "relative outside" || name == "absolute outside" {
		target = filepath.Join(base, "existing-lease")
	}
	leaseBytes := []byte("lease evidence")
	if err := os.WriteFile(target, leaseBytes, 0o600); err != nil {
		t.Fatalf("write lease target: %v", err)
	}
	before, err := os.Stat(target)
	if err != nil {
		t.Fatalf("stat lease target: %v", err)
	}
	link := filepath.Join(dir, manifestLeaseName)
	linkTarget := target
	if name == "relative inside" || name == "relative outside" {
		linkTarget, err = filepath.Rel(dir, target)
		if err != nil {
			t.Fatalf("relative lease target: %v", err)
		}
	}
	if err := os.Symlink(linkTarget, link); err != nil {
		t.Fatalf("create lease link: %v", err)
	}
	assertManifestLeaseLinkStartup(t, dir, name == "relative inside")
	if got := readManifestBytes(t, manifestPath); !bytes.Equal(got, manifestBytes) {
		t.Fatalf("manifest changed: %q", got)
	}
	if got := readManifestBytes(t, target); !bytes.Equal(got, leaseBytes) {
		t.Fatalf("lease target changed: %q", got)
	}
	after, err := os.Stat(target)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("lease target replaced: %v", err)
	}
	if got, err := os.Readlink(link); err != nil || got != linkTarget {
		t.Fatalf("lease link = %q, %v", got, err)
	}
	if name == "relative inside" {
		assertManifestLeaseLinkLocked(t, dir, target, before)
	}
}

func assertManifestLeaseLinkStartup(t *testing.T, dir string, accepted bool) {
	t.Helper()
	manifest, err := loadOrCreateManifest(dir, 8)
	if accepted {
		if err != nil || manifest != (layoutManifest{Level: 3, Split: 2}) {
			t.Fatalf("in-root lease = %+v, %v", manifest, err)
		}
	} else if err == nil {
		t.Fatal("lease link was accepted")
	}
}

func assertManifestLeaseLinkLocked(t *testing.T, dir, target string, before os.FileInfo) {
	t.Helper()
	lease, err := acquireManifestLease(dir)
	if err != nil {
		t.Fatalf("acquire linked lease: %v", err)
	}
	info, err := lease.Stat()
	if err != nil || !os.SameFile(before, info) {
		_ = releaseManifestLease(lease)
		t.Fatalf("linked lease identity: %v", err)
	}
	contender, err := os.OpenFile(target, os.O_RDWR, 0)
	if err != nil {
		_ = releaseManifestLease(lease)
		t.Fatalf("open lease contender: %v", err)
	}
	lockErr := syscall.Flock(int(contender.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if lockErr == nil {
		_ = syscall.Flock(int(contender.Fd()), syscall.LOCK_UN)
	}
	closeErr := contender.Close()
	releaseErr := releaseManifestLease(lease)
	if !errors.Is(lockErr, syscall.EWOULDBLOCK) || closeErr != nil || releaseErr != nil {
		t.Fatalf("lease contention = %v, close = %v, release = %v", lockErr, closeErr, releaseErr)
	}
	after, err := os.Stat(target)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("lease replaced after release: %v", err)
	}
}

func TestManifestFormatLeaseRefusesMissingDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "vault")
	if lease, err := acquireManifestLease(dir); !errors.Is(err, os.ErrNotExist) {
		if lease != nil {
			_ = releaseManifestLease(lease)
		}
		t.Fatalf("missing lease directory = %v", err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("create vault: %v", err)
	}
	lease, err := acquireManifestLease(dir)
	if err != nil {
		t.Fatalf("acquire lease: %v", err)
	}
	if err := releaseManifestLease(lease); err != nil {
		t.Fatalf("release lease: %v", err)
	}
}

func TestManifestFormatLeaseWaitRefusesClosedDescriptor(t *testing.T) {
	dir := t.TempDir()
	file, err := os.OpenFile(filepath.Join(dir, manifestLeaseName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatalf("open lease: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close lease: %v", err)
	}
	if err := waitManifestLease(file); !errors.Is(err, syscall.EBADF) {
		t.Fatalf("closed lease error = %v", err)
	}
	lease, err := acquireManifestLease(dir)
	if err != nil {
		t.Fatalf("acquire healthy lease: %v", err)
	}
	if err := releaseManifestLease(lease); err != nil {
		t.Fatalf("release healthy lease: %v", err)
	}
}

func TestManifestFormatLeaseTimeoutPreservesManifest(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, manifestName)
	original := []byte(`{"version":2,"level":3,"split":2}`)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	lease, err := acquireManifestLease(dir)
	if err != nil {
		t.Fatalf("acquire lease: %v", err)
	}
	held := true
	t.Cleanup(func() {
		if held {
			_ = releaseManifestLease(lease)
		}
	})
	leasePath := filepath.Join(dir, manifestLeaseName)
	before, err := os.Stat(leasePath)
	if err != nil {
		t.Fatalf("stat lease: %v", err)
	}
	if _, err := loadOrCreateManifest(dir, 8); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("contended startup error = %v", err)
	}
	if got := readManifestBytes(t, path); !bytes.Equal(got, original) {
		t.Fatalf("contended startup changed manifest: %q", got)
	}
	after, err := os.Stat(leasePath)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("contended startup replaced lease: %v", err)
	}
	if err := releaseManifestLease(lease); err != nil {
		t.Fatalf("release lease: %v", err)
	}
	held = false
	manifest, err := loadOrCreateManifest(dir, 8)
	if err != nil || manifest != (layoutManifest{Level: 3, Split: 2}) {
		t.Fatalf("uncontended startup = %+v, %v", manifest, err)
	}
	assertManifestVersion(t, path)
}

func TestManifestFormatConcurrentPublishers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, manifestName)
	if err := os.WriteFile(path, []byte(`{"version":2,"level":3,"split":2}`), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	originalCreate := createManifestFile
	t.Cleanup(func() { createManifestFile = originalCreate })
	entered := make(chan struct{})
	continueFirst := make(chan struct{})
	var resumeFirst sync.Once
	var publishers sync.WaitGroup
	t.Cleanup(func() {
		resumeFirst.Do(func() { close(continueFirst) })
		publishers.Wait()
	})
	var calls int
	var callsLock sync.Mutex
	createManifestFile = func(path string) (manifestFile, error) {
		callsLock.Lock()
		calls++
		first := calls == 1
		callsLock.Unlock()
		if first {
			close(entered)
			<-continueFirst
		}
		return originalCreate(path)
	}
	results := make(chan error, 2)
	publish := func() {
		defer publishers.Done()
		layout, err := loadOrCreateManifest(dir, 8)
		if err == nil && layout != (layoutManifest{Level: 3, Split: 2}) {
			err = fmt.Errorf("routing = %+v", layout)
		}
		results <- err
	}
	publishers.Add(1)
	go publish()
	<-entered
	secondStarted := make(chan struct{})
	publishers.Add(1)
	go func() {
		close(secondStarted)
		publish()
	}()
	<-secondStarted
	select {
	case err := <-results:
		t.Fatalf("publisher completed while first holds lease: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	resumeFirst.Do(func() { close(continueFirst) })
	for range 2 {
		if err := <-results; err != nil {
			t.Fatalf("publisher: %v", err)
		}
	}
	callsLock.Lock()
	defer callsLock.Unlock()
	if calls != 1 {
		t.Fatalf("manifest publications = %d, want 1", calls)
	}
	assertManifestVersion(t, path)
}
