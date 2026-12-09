package shardvault

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

type shardDurabilityError struct {
	cause error
}

func (err *shardDurabilityError) Error() string {
	return fmt.Sprintf("sync published shard: %v", err.cause)
}

func (err *shardDurabilityError) Unwrap() error { return err.cause }

type manifestDurabilityError struct {
	cause error
}

func (err *manifestDurabilityError) Error() string {
	return fmt.Sprintf("sync published shard manifest: %v", err.cause)
}

func (err *manifestDurabilityError) Unwrap() error { return err.cause }

type manifestFile interface {
	io.Writer
	Name() string
	Sync() error
	Close() error
}

var (
	createManifestFile = func(path string) (manifestFile, error) {
		return os.CreateTemp(filepath.Dir(path), filepath.Base(path)+"-*")
	}
	renameManifestFile = os.Rename
	syncManifestFile   = (*os.File).Sync
	syncShardFile      = (*os.File).Sync
)

func manifestBytes(m layoutManifest) []byte {
	return fmt.Appendf(nil, `{"version":3,"level":%d,"split":%d}`, m.Level, m.Split)
}

func writeManifestFile(path string, m layoutManifest) (string, error) {
	file, err := createManifestFile(path)
	if err != nil {
		return "", fmt.Errorf("create shard manifest: %w", err)
	}
	temporary := file.Name()
	encoded := manifestBytes(m)
	written, writeErr := file.Write(encoded)
	if writeErr == nil && written != len(encoded) {
		writeErr = io.ErrShortWrite
	}
	if writeErr != nil {
		closeErr := file.Close()
		_ = os.Remove(temporary)
		return "", errors.Join(fmt.Errorf("write shard manifest: %w", writeErr), closeErr)
	}
	if err := file.Sync(); err != nil {
		closeErr := file.Close()
		_ = os.Remove(temporary)
		return "", errors.Join(fmt.Errorf("sync shard manifest: %w", err), closeErr)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(temporary)
		return "", fmt.Errorf("close shard manifest: %w", err)
	}
	return temporary, nil
}

func syncManifestDirectoryAncestry(dir string) error {
	return syncDirectoryAncestry(dir, syncManifestFile)
}

func syncShardDirectoryAncestry(dir string) error {
	return syncDirectoryAncestry(dir, syncShardFile)
}

func syncDirectoryAncestry(dir string, syncDirectory func(*os.File) error) error {
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("resolve shard manifest directory: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return fmt.Errorf("resolve shard manifest directory: %w", err)
	}
	for {
		directory, err := os.Open(resolved)
		if err != nil {
			return fmt.Errorf("open shard manifest directory: %w", err)
		}
		syncErr := syncDirectory(directory)
		closeErr := directory.Close()
		if err := errors.Join(syncErr, closeErr); err != nil {
			return fmt.Errorf("sync shard manifest directory: %w", err)
		}
		parent := filepath.Dir(resolved)
		if parent == resolved {
			return nil
		}
		resolved = parent
	}
}
