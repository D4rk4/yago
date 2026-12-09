package yagonode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestMainStopsCleanlyOnSignalDuringAssembly(t *testing.T) {
	restoreMainSeams(t)
	setValidRunEnv(t)
	openRuntimeVault = func(string, int64) (*vault.Vault, error) { return openTestVault(t), nil }
	assembleRuntimeNode = func(
		ctx context.Context,
		_ nodeConfig,
		_ *vault.Vault,
		_ *http.Client,
		_ nodeTelemetry,
	) (node, error) {
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			t.Fatalf("send stop signal: %v", err)
		}
		<-ctx.Done()

		return node{}, fmt.Errorf("open search index: %w", errors.Join(ctx.Err(), nil))
	}
	exitProcess = func(code int) { t.Fatalf("exit code = %d, want clean return", code) }
	Main()
}

func TestMainPreservesAssemblyOpenErrorDuringSignal(t *testing.T) {
	restoreMainSeams(t)
	setValidRunEnv(t)
	failure := errors.New("storage open failed")
	openRuntimeVault = func(string, int64) (*vault.Vault, error) { return openTestVault(t), nil }
	assembleRuntimeNode = func(
		ctx context.Context,
		_ nodeConfig,
		_ *vault.Vault,
		_ *http.Client,
		_ nodeTelemetry,
	) (node, error) {
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			t.Fatalf("send stop signal: %v", err)
		}
		<-ctx.Done()

		return node{}, failure
	}

	if err := run(); !errors.Is(err, failure) {
		t.Fatalf("run error = %v, want %v", err, failure)
	}
	exitCode := -1
	exitProcess = func(code int) { exitCode = code }
	Main()
	if exitCode != 1 {
		t.Fatalf("exit code = %d, want 1", exitCode)
	}
}

func TestMainPreservesCloseErrorJoinedWithSignalCancellation(t *testing.T) {
	restoreMainSeams(t)
	setValidRunEnv(t)
	failure := errors.New("segment close failed")
	openRuntimeVault = func(string, int64) (*vault.Vault, error) { return openTestVault(t), nil }
	assembleRuntimeNode = func(
		ctx context.Context,
		_ nodeConfig,
		_ *vault.Vault,
		_ *http.Client,
		_ nodeTelemetry,
	) (node, error) {
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			t.Fatalf("send stop signal: %v", err)
		}
		<-ctx.Done()

		return node{}, fmt.Errorf("load segment: %w", errors.Join(ctx.Err(), failure))
	}

	if err := run(); !errors.Is(err, context.Canceled) || !errors.Is(err, failure) {
		t.Fatalf("run error = %v, want cancellation and %v", err, failure)
	}
	exitCode := -1
	exitProcess = func(code int) { exitCode = code }
	Main()
	if exitCode != 1 {
		t.Fatalf("exit code = %d, want 1", exitCode)
	}
}

type startupCloseFailureEngine struct {
	*ctrlEngine
	err error
}

func (e *startupCloseFailureEngine) Close() error { return e.err }

func TestMainPreservesVaultCloseErrorAfterSignal(t *testing.T) {
	restoreMainSeams(t)
	setValidRunEnv(t)
	failure := errors.New("vault close failed")
	openRuntimeVault = func(string, int64) (*vault.Vault, error) {
		return vault.New(&startupCloseFailureEngine{ctrlEngine: newCtrlEngine(), err: failure})
	}
	assembleRuntimeNode = func(
		ctx context.Context,
		_ nodeConfig,
		_ *vault.Vault,
		_ *http.Client,
		_ nodeTelemetry,
	) (node, error) {
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			t.Fatalf("send stop signal: %v", err)
		}
		<-ctx.Done()

		return node{}, fmt.Errorf("assemble interrupted: %w", ctx.Err())
	}
	if err := run(); !errors.Is(err, context.Canceled) || !errors.Is(err, failure) {
		t.Fatalf("run error = %v, want cancellation and %v", err, failure)
	}
	exitCode := -1
	exitProcess = func(code int) { exitCode = code }
	output := captureStartupOutput(t, Main)
	if exitCode != 1 || strings.Count(output, `"level":"ERROR"`) != 1 ||
		!strings.Contains(output, msgNodeTerminated) ||
		!strings.Contains(output, failure.Error()) {
		t.Fatalf("exit code = %d, output = %s", exitCode, output)
	}
}

func captureStartupOutput(t *testing.T, run func()) string {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "startup-log")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	original := os.Stdout
	logger := slog.Default()
	os.Stdout = file
	defer func() {
		os.Stdout = original
		slog.SetDefault(logger)
	}()
	run()
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	output, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}

	return string(output)
}

func TestMainPreservesCancellationWithoutSignal(t *testing.T) {
	restoreMainSeams(t)
	setValidRunEnv(t)
	openRuntimeVault = func(string, int64) (*vault.Vault, error) { return openTestVault(t), nil }
	assembleRuntimeNode = func(
		context.Context,
		nodeConfig,
		*vault.Vault,
		*http.Client,
		nodeTelemetry,
	) (node, error) {
		return node{}, fmt.Errorf("open search index: %w", context.Canceled)
	}

	if err := run(); !errors.Is(err, context.Canceled) {
		t.Fatalf("run error = %v, want context cancellation", err)
	}
	exitCode := -1
	exitProcess = func(code int) { exitCode = code }
	Main()
	if exitCode != 1 {
		t.Fatalf("exit code = %d, want 1", exitCode)
	}
}
