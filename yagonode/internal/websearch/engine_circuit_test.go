package websearch

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestEngineCircuitIgnoresEarlierCompletions(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var calls atomic.Int32
				release := make(chan struct{})
				transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
					switch calls.Add(1) {
					case 1:
						<-release
						return htmlResponse(status, listFixture), nil
					case 2:
						return htmlResponse(http.StatusForbidden, ""), nil
					}
					return htmlResponse(http.StatusOK, listFixture), nil
				})
				provider := circuitTestProvider(transport)
				go func() { _, _ = provider.Search(t.Context(), "early", 1) }()
				synctest.Wait()
				requireEngineUnavailable(t, provider)
				close(release)
				synctest.Wait()
				time.Sleep(29 * time.Second)
				requireEngineUnavailable(t, provider)
				time.Sleep(time.Second)
				rows, err := provider.Search(t.Context(), "recovery", 1)
				if err != nil || len(rows) != 1 || calls.Load() != 3 {
					t.Fatalf("recovery = %v, %v, calls = %d", rows, err, calls.Load())
				}
			})
		})
	}
}

func TestEngineCircuitDoublesAndCapsLocalPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		provider := circuitTestProvider(func(*http.Request) (*http.Response, error) {
			calls.Add(1)
			return htmlResponse(http.StatusForbidden, ""), nil
		})
		requireEngineUnavailable(t, provider)
		for index, seconds := range []time.Duration{30, 60, 120, 240, 480, 900, 900} {
			time.Sleep(seconds*time.Second - time.Nanosecond)
			requireEngineUnavailable(t, provider)
			if int(calls.Load()) != index+1 {
				t.Fatalf("early retry before %d seconds", seconds)
			}
			time.Sleep(time.Nanosecond)
			requireEngineUnavailable(t, provider)
			if int(calls.Load()) != index+2 {
				t.Fatalf("no retry at %d seconds", seconds)
			}
		}
	})
}

func TestEngineCircuitPausesAfterFailedRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		failure := errors.New("engine offline")
		provider := circuitTestProvider(func(*http.Request) (*http.Response, error) {
			switch calls.Add(1) {
			case 1, 4:
				return htmlResponse(http.StatusServiceUnavailable, ""), nil
			case 2:
				return nil, failure
			}
			return htmlResponse(http.StatusOK, listFixture), nil
		})
		provider.accept = func(string, []Result) []Result { return nil }
		requireEngineUnavailable(t, provider)
		time.Sleep(30 * time.Second)
		if _, err := provider.Search(t.Context(), "retry", 1); !errors.Is(err, failure) {
			t.Fatalf("failed recovery = %v", err)
		}
		time.Sleep(59 * time.Second)
		requireEngineUnavailable(t, provider)
		time.Sleep(time.Second)
		if rows, err := provider.Search(t.Context(), "filtered", 1); err != nil || len(rows) != 0 {
			t.Fatalf("filtered answer = %v, %v", rows, err)
		}
		requireEngineUnavailable(t, provider)
		time.Sleep(30 * time.Second)
		if _, err := provider.Search(t.Context(), "reset", 1); err != nil || calls.Load() != 5 {
			t.Fatalf("after reset: error = %v, calls = %d", err, calls.Load())
		}
	})
}

func TestEngineCircuitReleasesCanceledRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		provider := circuitTestProvider(func(request *http.Request) (*http.Response, error) {
			switch calls.Add(1) {
			case 1:
				return htmlResponse(http.StatusTooManyRequests, ""), nil
			case 2:
				<-request.Context().Done()
				return nil, request.Context().Err()
			}
			return htmlResponse(http.StatusOK, listFixture), nil
		})
		requireEngineUnavailable(t, provider)
		time.Sleep(30 * time.Second)
		provider.admission = newEngineFetchAdmission(1)
		provider.admission.slots <- struct{}{}
		cancelRecovery(t, provider)
		provider.admission.release()
		if calls.Load() != 1 {
			t.Fatal("recovery started without a fetch slot")
		}
		cancelRecovery(t, provider)
		_, err := provider.Search(t.Context(), "next", 1)
		if err != nil || calls.Load() != 3 || len(provider.admission.slots) != 0 {
			t.Fatalf("after cancellation: error = %v, calls = %d", err, calls.Load())
		}
	})
}

func cancelRecovery(t *testing.T, provider *DDGSProvider) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		if _, err := provider.Search(ctx, "cancel", 1); !errors.Is(err, context.Canceled) {
			t.Errorf("canceled recovery = %v", err)
		}
	}()
	synctest.Wait()
	cancel()
	synctest.Wait()
}

func TestEngineCircuitAfterAnotherEngineWins(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		provider := circuitTestProvider(func(request *http.Request) (*http.Response, error) {
			if request.URL.Host == "other.example" {
				return htmlResponse(http.StatusOK, "answer"), nil
			}
			switch calls.Add(1) {
			case 1, 3:
				return htmlResponse(http.StatusForbidden, ""), nil
			case 2:
				<-request.Context().Done()
				return nil, request.Context().Err()
			}
			return htmlResponse(http.StatusOK, listFixture), nil
		})
		requireEngineUnavailable(t, provider)
		time.Sleep(30 * time.Second)
		provider.engines = append(provider.engines, tracingEngine("other", Result{
			Title: "Other", URL: "https://other.example/",
		}))
		for _, wantCalls := range []int32{2, 3, 3} {
			rows, err := provider.Search(t.Context(), "alternative", 1)
			synctest.Wait()
			if err != nil || len(rows) != 1 || rows[0].Title != "Other" ||
				calls.Load() != wantCalls {
				t.Fatalf(
					"results = %v, error = %v, calls = %d, want %d",
					rows,
					err,
					calls.Load(),
					wantCalls,
				)
			}
			time.Sleep(15 * time.Second)
		}
	})
}

func TestEngineCircuitDistinguishesCallerDeadlineFromEngineTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		provider := circuitTestProvider(func(request *http.Request) (*http.Response, error) {
			calls.Add(1)
			<-request.Context().Done()
			return nil, request.Context().Err()
		})
		provider.timeout = time.Second
		ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
		defer cancel()
		for _, parent := range []context.Context{ctx, t.Context()} {
			_, err := provider.Search(parent, "timed", 1)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("deadline error = %v", err)
			}
			synctest.Wait()
		}
		requireEngineUnavailable(t, provider)
		if calls.Load() != 2 {
			t.Fatalf("engine calls = %d, want 2", calls.Load())
		}
	})
}

func circuitTestProvider(transport roundTripFunc) *DDGSProvider {
	provider := NewDDGSProvider(DDGSConfig{
		Client: &http.Client{Transport: transport}, Backend: backendMojeek,
	})
	provider.admission = newEngineFetchAdmission(2)
	return provider
}

func requireEngineUnavailable(t *testing.T, provider *DDGSProvider) {
	t.Helper()
	rows, err := provider.Search(t.Context(), "test", 1)
	if len(rows) != 0 || !errors.Is(err, errWebSearchEnginesUnavailable) {
		t.Fatalf("expected unavailable engine, got %v, %v", rows, err)
	}
}

func TestEngineCircuitAdmitsOneRecoveryAtLaunch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		release := make(chan struct{})
		transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
			switch calls.Add(1) {
			case 1:
				return htmlResponse(http.StatusTooManyRequests, ""), nil
			case 2:
				<-release
			}

			return htmlResponse(http.StatusOK, listFixture), nil
		})
		provider := circuitTestProvider(transport)
		requireEngineUnavailable(t, provider)
		time.Sleep(30 * time.Second)
		queued := newEngineRace(provider, t.Context(), newProviderQuery("queued"))
		go func() {
			results, err := provider.Search(t.Context(), "recovery", 1)
			if err != nil || len(results) != 1 {
				t.Errorf("recovery = %v, %v", results, err)
			}
		}()
		synctest.Wait()
		if _, err := queued.run(); !errors.Is(err, errWebSearchEnginesUnavailable) {
			t.Errorf("queued search: error = %v", err)
		}
		_, err := provider.Search(t.Context(), "concurrent", 1)
		if !errors.Is(err, errWebSearchEnginesUnavailable) {
			t.Errorf("concurrent search = %v", err)
		}
		if got := calls.Load(); got != 2 {
			t.Errorf("engine calls during recovery = %d, want 2 including the refusal", got)
		}
		close(release)
		synctest.Wait()
		rows, err := provider.Search(t.Context(), "next", 1)
		if err != nil || len(rows) != 1 || calls.Load() != 3 {
			t.Fatalf("after recovery: rows = %v, error = %v, calls = %d", rows, err, calls.Load())
		}
	})
}
