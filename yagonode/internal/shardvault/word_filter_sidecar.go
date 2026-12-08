package shardvault

import (
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

func writeWordFilterSidecar(path string, data []byte, mode os.FileMode) error {
	if err := removeWordFilterFile(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove old word filter: %w", err)
	}
	file, err := openWordFilterFile(
		path,
		unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC,
		mode,
	)
	if err != nil {
		return fmt.Errorf("create word filter: %w", err)
	}
	return writeWordFilterContents(file, data)
}

func openWordFilterFile(path string, flags int, mode os.FileMode) (*os.File, error) {
	descriptor, err := unix.Open(path, flags, uint32(mode.Perm()))
	if err != nil {
		return nil, fmt.Errorf("open word filter file: %w", err)
	}
	return os.NewFile(uintptr(descriptor), path), nil
}

func writeWordFilterContents(file io.WriteCloser, data []byte) error {
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return fmt.Errorf("write word filter: %w", err)
	}
	return nil
}

func readWordFilterFile(path string, current wordFilterIdentity) (*wordFilter, error) {
	file, err := openWordFilterFile(
		path,
		unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC,
		0,
	)
	if err != nil {
		return nil, fmt.Errorf("open word filter: %w", err)
	}
	filter, readErr := readWordFilterContents(file, current)
	if err := errors.Join(readErr, file.Close()); err != nil {
		return nil, fmt.Errorf("read word filter: %w", err)
	}
	return filter, nil
}

func readWordFilterContents(file *os.File, current wordFilterIdentity) (*wordFilter, error) {
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat word filter: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errWordFilterFile
	}
	return decodeWordFilterFile(file, info.Size(), current)
}
