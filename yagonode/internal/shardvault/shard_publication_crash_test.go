package shardvault

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestShardPublicationCrashRecovery(t *testing.T) {
	if stage := os.Getenv("YAGO_TEST_SHARD_CRASH_STAGE"); stage != "" {
		crashDuringShardPublication(t, os.Getenv("YAGO_TEST_SHARD_CRASH_DIR"), stage)
		return
	}
	for _, stage := range []string{"destination", "manifest rename", "manifest synced", "compaction rename"} {
		t.Run(stage, func(t *testing.T) { testShardPublicationCrash(t, stage) })
	}
}

func testShardPublicationCrash(t *testing.T, stage string) {
	dir := filepath.Join(t.TempDir(), "vault")
	command := exec.CommandContext(
		t.Context(),
		"/proc/self/exe",
		"-test.run=^TestShardPublicationCrashRecovery$",
	)
	command.Env = append(
		os.Environ(),
		"YAGO_TEST_SHARD_CRASH_DIR="+dir,
		"YAGO_TEST_SHARD_CRASH_STAGE="+stage,
	)
	output, err := command.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 77 {
		t.Fatalf("crash process = %v, output %s", err, output)
	}
	e, err := openEngine(dir, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	if err := e.View(t.Context(), func(tx vault.EngineTxn) error {
		for index := range 300 {
			key := vault.Key(fmt.Sprintf("crash-%04d", index))
			if got := string(tx.Bucket(testBucket).Get(key)); got != string(key) {
				return fmt.Errorf("record %s = %q", key, got)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wantShards := 8
	if stage == "manifest rename" || stage == "manifest synced" {
		wantShards = 9
	}
	if len(e.shards) != wantShards {
		t.Fatalf("shards = %d, want %d", len(e.shards), wantShards)
	}
}

func crashDuringShardPublication(t *testing.T, dir, stage string) {
	t.Helper()
	e, err := openEngine(dir, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Provision(testBucket); err != nil {
		t.Fatal(err)
	}
	if err := e.Update(t.Context(), func(tx vault.EngineTxn) error {
		for index := range 300 {
			key := vault.Key(fmt.Sprintf("crash-%04d", index))
			if err := tx.Bucket(testBucket).Put(key, key); err != nil {
				return fmt.Errorf("put crash fixture: %w", err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	switch stage {
	case "destination":
		_, err = e.buildSplitShard(context.Background(), e.shards[0], e.level, 8)
		if err == nil {
			os.Exit(77)
		}
	case "manifest rename":
		saved := syncManifestFile
		syncManifestFile = func(file *os.File) error {
			info, statErr := file.Stat()
			if statErr == nil && info.IsDir() {
				os.Exit(77)
			}
			return saved(file)
		}
		_, err = e.SplitStep(context.Background())
	case "manifest synced":
		saved := writeSplitManifest
		writeSplitManifest = func(dir string, manifest layoutManifest) error {
			if writeErr := saved(dir, manifest); writeErr != nil {
				return writeErr
			}
			os.Exit(77)
			return nil
		}
		_, err = e.SplitStep(context.Background())
	case "compaction rename":
		err = crashDuringCompactionRename(e, dir)
	}
	t.Fatalf("crash stage %s returned: %v", stage, err)
}

func crashDuringCompactionRename(e *engine, dir string) error {
	source := e.shards[0]
	path := shardPath(dir, 0)
	tmp := path + compactingSuffix
	if err := compactInto(context.Background(), source, tmp); err != nil {
		return err
	}
	saved := syncShardFile
	syncShardFile = func(file *os.File) error {
		if strings.HasPrefix(file.Name(), filepath.Dir(path)) {
			os.Exit(77)
		}
		return saved(file)
	}
	_, _, err := swapShard(source, tmp, path, 0)
	return err
}
