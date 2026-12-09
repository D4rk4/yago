package shardvault

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const manifestStartupSuffix = ".startup.tmp"

func prepareManifest(dir string, initialShards int) (layoutManifest, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return layoutManifest{}, fmt.Errorf("create storage directory: %w", err)
	}
	lease, err := acquireManifestLease(dir)
	if err != nil {
		return layoutManifest{}, err
	}
	manifest, prepareErr := prepareManifestUnderLease(dir, initialShards)
	if err := errors.Join(prepareErr, releaseManifestLease(lease)); err != nil {
		return layoutManifest{}, fmt.Errorf("prepare shard manifest: %w", err)
	}
	return manifest, nil
}

func prepareManifestUnderLease(dir string, initialShards int) (layoutManifest, error) {
	path := filepath.Join(dir, manifestName)
	_, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		level, levelErr := exactLog2(initialShards)
		if levelErr != nil || initialShards > maxShards {
			return layoutManifest{}, fmt.Errorf("initial shard count: %d", initialShards)
		}
		manifest := layoutManifest{Level: level}
		return manifest, publishStartupManifest(dir, manifest)
	}
	if err != nil {
		return layoutManifest{}, fmt.Errorf("inspect shard manifest: %w", err)
	}
	file, err := os.OpenInRoot(dir, manifestName)
	if err != nil {
		return layoutManifest{}, fmt.Errorf("open shard manifest: %w", err)
	}
	return prepareExistingManifest(dir, path, file)
}

func prepareExistingManifest(dir, path string, file *os.File) (layoutManifest, error) {
	raw, err := io.ReadAll(file)
	if err != nil {
		return layoutManifest{}, errors.Join(
			fmt.Errorf("read shard manifest: %w", err),
			file.Close(),
		)
	}
	manifest, version, err := parseManifest(path, raw)
	if err != nil {
		return layoutManifest{}, errors.Join(err, file.Close())
	}
	var syncErr error
	if version == 3 {
		syncErr = syncManifestFile(file)
	}
	if err := errors.Join(syncErr, file.Close()); err != nil {
		return layoutManifest{}, fmt.Errorf("sync or close shard manifest: %w", err)
	}
	if version == 3 {
		return manifest, syncManifestDirectoryAncestry(dir)
	}
	return manifest, publishStartupManifest(dir, manifest)
}

func publishStartupManifest(dir string, manifest layoutManifest) error {
	path := filepath.Join(dir, manifestName)
	temporary, err := writeManifestFile(path+manifestStartupSuffix, manifest)
	if err != nil {
		return err
	}
	if err := renameManifestFile(temporary, path); err != nil {
		_ = os.Remove(temporary)
		return fmt.Errorf("commit shard manifest: %w", err)
	}
	return syncManifestDirectoryAncestry(dir)
}
