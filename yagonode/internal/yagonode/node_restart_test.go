package yagonode

import (
	"context"
	"errors"
	"testing"
)

func TestRestartControllerTriggerCancelsAndWrapsCleanShutdown(t *testing.T) {
	ctx, restart := newRestartController(context.Background())
	if err := restart.Wrap(nil); err != nil {
		t.Fatalf("untriggered clean shutdown wrapped: %v", err)
	}

	restart.Trigger()
	restart.Trigger()
	select {
	case <-ctx.Done():
	default:
		t.Fatal("trigger did not cancel the serve context")
	}
	if err := restart.Wrap(nil); !errors.Is(err, errRestartRequested) {
		t.Fatalf("Wrap(nil) = %v, want errRestartRequested", err)
	}

	failure := errors.New("listener exploded")
	if err := restart.Wrap(failure); !errors.Is(err, failure) {
		t.Fatalf("Wrap must pass failures through, got %v", err)
	}
}

func TestMainExitsWithRestartCodeOnRequestedRestart(t *testing.T) {
	oldRun, oldExit := runNode, exitProcess
	defer func() { runNode, exitProcess = oldRun, oldExit }()

	for _, test := range []struct {
		name     string
		err      error
		wantCode int
	}{
		{name: "restart", err: errRestartRequested, wantCode: restartExitCode},
		{
			name:     "restart with close failure",
			err:      errors.Join(errRestartRequested, errors.New("close failed")),
			wantCode: 1,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			exitCode := -1
			runNode = func() error { return test.err }
			exitProcess = func(code int) { exitCode = code }
			Main()
			if exitCode != test.wantCode {
				t.Fatalf("exit code = %d, want %d", exitCode, test.wantCode)
			}
		})
	}
}
