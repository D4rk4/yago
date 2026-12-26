package linkdiscovery

import (
	"context"
	"errors"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/memvault"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type positionEngine struct {
	stored        map[string][]byte
	viewsUntilErr int
	putErr        error
}

func (e *positionEngine) Provision(vault.Name) error { return nil }

func (e *positionEngine) Update(_ context.Context, fn func(vault.EngineTxn) error) error {
	return fn(e)
}

func (e *positionEngine) View(_ context.Context, fn func(vault.EngineTxn) error) error {
	e.viewsUntilErr--
	if e.viewsUntilErr == 0 {
		return errUnavailable
	}

	return fn(e)
}

func (e *positionEngine) UsedBytes(context.Context) (int64, error) { return 0, nil }
func (e *positionEngine) QuotaBytes() int64                        { return 0 }
func (e *positionEngine) Close() error                             { return nil }
func (e *positionEngine) Bucket(vault.Name) vault.EngineBucket     { return e }
func (e *positionEngine) Writable() bool                           { return true }
func (e *positionEngine) Get(key vault.Key) []byte                 { return e.stored[string(key)] }

func (e *positionEngine) Put(key vault.Key, value []byte) error {
	e.stored[string(key)] = value

	return e.putErr
}

func (e *positionEngine) Delete(vault.Key) error { return nil }

func (e *positionEngine) Scan(vault.Key, func(vault.Key, []byte) (bool, error)) error {
	return nil
}

func openSweepOnEngine(t *testing.T) (*sweepFixture, *positionEngine) {
	t.Helper()
	engine := &positionEngine{stored: map[string][]byte{}}
	v, err := vault.New(engine)
	if err != nil {
		t.Fatalf("open vault: %v", err)
	}
	fixture := openSweep(t)
	fixture.openOn(t, v)
	fixture.targets.know("https://a.example/page", link(elsewhere))

	return fixture, engine
}

func TestUnreadablePositionStartsTheOriginOver(t *testing.T) {
	fixture, engine := openSweepOnEngine(t)
	fixture.requireSweeps(t, 10,
		[]string{"https://a.example/"}, []string{"https://a.example/page"},
	)
	engine.stored["https://a.example"] = []byte("{")
	fixture.requireSweeps(t, 10, []string{"https://a.example/"})
}

func TestPositionFailureIsReported(t *testing.T) {
	for name, search := range map[string]struct {
		fail func(*positionEngine)
		want int
	}{
		"last visited origin": {func(e *positionEngine) { e.viewsUntilErr = 1 }, 0},
		"visited origin":      {func(e *positionEngine) { e.viewsUntilErr = 2 }, 0},
		"write":               {func(e *positionEngine) { e.putErr = errUnavailable }, 1},
	} {
		t.Run(name, func(t *testing.T) {
			fixture, engine := openSweepOnEngine(t)
			search.fail(engine)
			count, err := fixture.sweep.RequestPages(t.Context(), 10,
				func(context.Context, string) (bool, error) { return true, nil })
			if count != search.want || !errors.Is(err, errUnavailable) {
				t.Fatalf("request pages = %d, %v, want %d", count, err, search.want)
			}
		})
	}
}

func TestSecondSweepOnOneVaultIsRefused(t *testing.T) {
	v, err := memvault.Open(0)
	if err != nil {
		t.Fatalf("open vault: %v", err)
	}
	for _, refused := range []bool{false, true} {
		if _, err := Open(v, nil, nil); (err != nil) != refused {
			t.Fatalf("open error = %v, want refusal %t", err, refused)
		}
	}
}
