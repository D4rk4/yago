package shardvault

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestManifestFormatUpgradesRealShards(t *testing.T) {
	for _, tc := range []struct {
		name   string
		legacy string
		splits int
	}{
		{name: "version 1", legacy: `{"version":1,"shards":8}`},
		{name: "version 2", legacy: `{"version":2,"level":3,"split":2}`, splits: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertManifestFormatUpgrade(t, tc.legacy, tc.splits)
		})
	}
}

func assertManifestFormatUpgrade(t *testing.T, legacy string, splits int) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "vault")
	created, err := openEngine(dir, 1<<20)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := created.Provision(testBucket); err != nil {
		t.Fatalf("provision: %v", err)
	}
	want := writeRecords(t, created, 300)
	for range splits {
		if _, err := created.SplitStep(context.Background()); err != nil {
			t.Fatalf("split: %v", err)
		}
	}
	if err := created.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	path := filepath.Join(dir, manifestName)
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatalf("write legacy manifest: %v", err)
	}
	upgraded, err := openEngine(dir, 1<<20)
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if upgraded.level != 3 || upgraded.split != splits {
		t.Fatalf("routing = %d/%d", upgraded.level, upgraded.split)
	}
	assertSameRecords(t, want, readAllRecords(t, upgraded))
	assertManifestVersion(t, path)
	if err := upgraded.Close(); err != nil {
		t.Fatalf("close upgraded: %v", err)
	}
}

func TestManifestFormatNewAndSplitReopen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "vault")
	created, err := openEngine(dir, 1<<20)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	path := filepath.Join(dir, manifestName)
	assertManifestVersion(t, path)
	if err := created.Provision(testBucket); err != nil {
		t.Fatalf("provision: %v", err)
	}
	want := writeRecords(t, created, 300)
	if _, err := created.SplitStep(context.Background()); err != nil {
		t.Fatalf("split: %v", err)
	}
	assertManifestVersion(t, path)
	if err := created.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	before := readManifestBytes(t, path)
	beforeInfo, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat manifest: %v", err)
	}
	reopened, err := openEngine(dir, 1<<20)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	if reopened.level != 3 || reopened.split != 1 {
		t.Fatalf("routing = %d/%d", reopened.level, reopened.split)
	}
	assertSameRecords(t, want, readAllRecords(t, reopened))
	if got := readManifestBytes(t, path); string(got) != string(before) {
		t.Fatalf("reopen changed manifest: %q to %q", before, got)
	}
	afterInfo, err := os.Stat(path)
	if err != nil || !os.SameFile(beforeInfo, afterInfo) {
		t.Fatalf("reopen replaced manifest: %v", err)
	}
}

func TestManifestFormatRoutingBounds(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want layoutManifest
	}{
		{raw: `{"version":1,"shards":1024}`, want: layoutManifest{Level: 10}},
		{raw: `{"version":2,"level":0,"split":0}`, want: layoutManifest{}},
		{raw: `{"version":2,"level":9,"split":511}`, want: layoutManifest{Level: 9, Split: 511}},
		{raw: `{"version":3,"level":0,"split":0}`, want: layoutManifest{}},
		{raw: `{"version":3,"level":10,"split":0}`, want: layoutManifest{Level: 10}},
	} {
		got, _, err := parseManifest("manifest", []byte(tc.raw))
		if err != nil || got != tc.want {
			t.Errorf("parse %s = %+v, %v; want %+v", tc.raw, got, err, tc.want)
		}
	}
}

func TestManifestFormatRejectsInvalidWithoutOverwrite(t *testing.T) {
	for _, raw := range []string{
		`{"version":9,"level":3,"split":0}`,
		`{"version":2}`,
		`{"version":2,"level":3}`,
		`{"version":2,"split":0}`,
		`{"version":2,"level":null,"split":0}`,
		`{"version":2,"level":3,"split":null}`,
		`{"version":3}`,
		`{"version":3,"level":3}`,
		`{"version":3,"split":0}`,
		`{"version":3,"level":null,"split":0}`,
		`{"version":3,"level":3,"split":null}`,
		`{"version":3,"level":3,"split":8}`,
		`{"version":3,"level":11,"split":0}`,
		`{"version":3,"level":9223372036854775807,"split":0}`,
		`{"version":1,"shards":2048}`,
		`not json`,
	} {
		t.Run(raw, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, manifestName)
			if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
				t.Fatalf("write manifest: %v", err)
			}
			if _, err := openEngine(dir, 1<<20); err == nil {
				t.Fatal("invalid manifest accepted")
			}
			if got := readManifestBytes(t, path); string(got) != raw {
				t.Fatalf("manifest changed: %q", got)
			}
		})
	}
}

func TestManifestFormatStartupTemporaryLinkDoesNotChangeManifest(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, manifestName)
	if err := os.WriteFile(path, []byte(`{"version":2,"level":3,"split":2}`), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	link := path + ".startup.tmp"
	if err := os.Symlink(manifestName, link); err != nil {
		t.Fatalf("create link: %v", err)
	}
	got, err := loadOrCreateManifest(dir, 8)
	if err != nil || got != (layoutManifest{Level: 3, Split: 2}) {
		t.Fatalf("load manifest = %+v, %v", got, err)
	}
	if target, err := os.Readlink(link); err != nil || target != manifestName {
		t.Fatalf("temporary link = %q, %v", target, err)
	}
	assertManifestVersion(t, path)
}

func TestManifestFormatConfinesManifestLinks(t *testing.T) {
	for _, name := range []string{"relative inside", "relative outside", "absolute inside", "absolute outside"} {
		t.Run(name, func(t *testing.T) {
			assertManifestFormatLink(t, name)
		})
	}
}

func assertManifestFormatLink(t *testing.T, name string) {
	t.Helper()
	base := t.TempDir()
	dir := filepath.Join(base, "vault")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("create vault: %v", err)
	}
	target := filepath.Join(dir, "existing-manifest")
	if name == "relative outside" || name == "absolute outside" {
		target = filepath.Join(base, "existing-manifest")
	}
	original := []byte(`{"version":3,"level":3,"split":2}`)
	if err := os.WriteFile(target, original, 0o600); err != nil {
		t.Fatalf("write manifest target: %v", err)
	}
	before, err := os.Stat(target)
	if err != nil {
		t.Fatalf("stat manifest target: %v", err)
	}
	link := filepath.Join(dir, manifestName)
	linkTarget := target
	if name == "relative inside" || name == "relative outside" {
		linkTarget, err = filepath.Rel(dir, target)
		if err != nil {
			t.Fatalf("relative manifest target: %v", err)
		}
	}
	if err := os.Symlink(linkTarget, link); err != nil {
		t.Fatalf("create manifest link: %v", err)
	}
	manifest, err := loadOrCreateManifest(dir, 8)
	if name == "relative inside" {
		if err != nil || manifest != (layoutManifest{Level: 3, Split: 2}) {
			t.Fatalf("in-root manifest = %+v, %v", manifest, err)
		}
	} else if err == nil {
		t.Fatal("manifest link was accepted")
	}
	if got := readManifestBytes(t, target); string(got) != string(original) {
		t.Fatalf("manifest target changed: %q", got)
	}
	after, err := os.Stat(target)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("manifest target replaced: %v", err)
	}
	if got, err := os.Readlink(link); err != nil || got != linkTarget {
		t.Fatalf("manifest link = %q, %v", got, err)
	}
}

func TestManifestFormatAcceptsSymlinkVaultDirectory(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "vault")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("create vault: %v", err)
	}
	path := filepath.Join(dir, manifestName)
	original := []byte(`{"version":3,"level":3,"split":2}`)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat manifest: %v", err)
	}
	link := filepath.Join(base, "vault-link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatalf("create vault link: %v", err)
	}
	manifest, err := loadOrCreateManifest(link, 8)
	if err != nil || manifest != (layoutManifest{Level: 3, Split: 2}) {
		t.Fatalf("symlink vault = %+v, %v", manifest, err)
	}
	if got := readManifestBytes(t, path); string(got) != string(original) {
		t.Fatalf("manifest changed: %q", got)
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("manifest replaced: %v", err)
	}
}

func TestManifestFormatRejectsDanglingAndUnreadable(t *testing.T) {
	t.Run("dangling", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, manifestName)
		if err := os.Symlink("missing", path); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		if _, err := openEngine(dir, 1<<20); err == nil {
			t.Fatal("dangling manifest accepted")
		}
		if target, err := os.Readlink(path); err != nil || target != "missing" {
			t.Fatalf("manifest link = %q, %v", target, err)
		}
	})
	t.Run("file permissions", testManifestUnreadableFile)
	t.Run("directory", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, manifestName)
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if _, err := openEngine(dir, 1<<20); err == nil {
			t.Fatal("unreadable manifest accepted")
		}
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() {
			t.Fatalf("manifest directory = %v, %v", info, err)
		}
	})
}

func TestManifestFormatRefusesUnreadableDirectory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, manifestName)
	original := []byte(`{"version":2,"level":3,"split":0}`)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	lease, err := acquireManifestLease(dir)
	if err != nil {
		t.Fatalf("acquire lease: %v", err)
	}
	t.Cleanup(func() { _ = releaseManifestLease(lease) })
	if err := os.Chmod(dir, 0o600); err != nil {
		t.Fatalf("restrict directory: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if _, err := os.Lstat(path); err == nil {
		t.Skip("current credentials bypass directory permissions")
	} else if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("probe manifest: %v", err)
	}
	if _, err := prepareManifestUnderLease(dir, 8); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("inspect manifest error = %v", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatalf("restore directory: %v", err)
	}
	if got := readManifestBytes(t, path); string(got) != string(original) {
		t.Fatalf("manifest changed: %q", got)
	}
	manifest, err := prepareManifestUnderLease(dir, 8)
	if err != nil || manifest != (layoutManifest{Level: 3}) {
		t.Fatalf("readable directory = %+v, %v", manifest, err)
	}
	assertManifestVersion(t, path)
}

func testManifestUnreadableFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, manifestName)
	original := []byte(`{"version":2,"level":3,"split":0}`)
	if err := os.WriteFile(path, original, 0o000); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
	probe, err := os.Open(path)
	if err == nil {
		_ = probe.Close()
		t.Skip("current credentials bypass file permissions")
	}
	if !os.IsPermission(err) {
		t.Fatalf("probe manifest: %v", err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat manifest: %v", err)
	}
	if _, err := loadOrCreateManifest(dir, 8); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("open error = %v", err)
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) || after.Mode().Perm() != 0 {
		t.Fatalf("manifest replaced or made readable: %v", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatalf("restore permissions: %v", err)
	}
	if got := readManifestBytes(t, path); string(got) != string(original) {
		t.Fatalf("manifest changed: %q", got)
	}
	if _, err := loadOrCreateManifest(dir, 8); err != nil {
		t.Fatalf("readable manifest: %v", err)
	}
	assertManifestVersion(t, path)
}

func assertManifestVersion(t *testing.T, path string) {
	t.Helper()
	var doc struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(readManifestBytes(t, path), &doc); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	if doc.Version != 3 {
		t.Fatalf("manifest version = %d, want 3", doc.Version)
	}
}

func readManifestBytes(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(fmt.Errorf("read manifest: %w", err))
	}
	return raw
}
