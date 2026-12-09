package shardvault

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
)

const manifestLeaseName = "manifest.startup.lock"

func acquireManifestLease(dir string) (*os.File, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open shard manifest lease: %w", err)
	}
	file, err := root.OpenFile(manifestLeaseName, os.O_CREATE|os.O_RDWR, 0o600)
	_ = root.Close()
	if err != nil {
		return nil, fmt.Errorf("open shard manifest lease: %w", err)
	}
	if err := waitManifestLease(file); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}

func waitManifestLease(file *os.File) error {
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			return fmt.Errorf("lock shard manifest lease: %w", err)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("wait for shard manifest lease: %w", os.ErrDeadlineExceeded)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func releaseManifestLease(file *os.File) error {
	return errors.Join(syscall.Flock(int(file.Fd()), syscall.LOCK_UN), file.Close())
}
