package adminauth

import (
	"context"
	"log/slog"
	"time"
)

const apiKeyLastUsedWriteTimeout = 30 * time.Second

func (s *apiKeyStore) startLastUsedWrite(ctx context.Context, id string) {
	release, admitted := s.admitLastUsedWrite(id)
	if !admitted {
		s.lastUsedRecorder.forget(id)

		return
	}
	writeContext, cancel := context.WithTimeout(
		context.WithoutCancel(ctx),
		apiKeyLastUsedWriteTimeout,
	)
	go func() {
		defer release()
		defer cancel()
		s.writeLastUsed(writeContext, id)
	}()
}

func (s *apiKeyStore) admitLastUsedWrite(id string) (func(), bool) {
	if _, writing := s.lastUsedRecorder.keysBeingWritten.LoadOrStore(id, struct{}{}); writing {
		return nil, false
	}
	releaseSlot, admitted := acquireAPIKeyAuthentication()
	if !admitted {
		s.lastUsedRecorder.keysBeingWritten.Delete(id)

		return nil, false
	}

	return func() {
		s.lastUsedRecorder.keysBeingWritten.Delete(id)
		releaseSlot()
	}, true
}

func (s *apiKeyStore) writeLastUsed(ctx context.Context, id string) {
	found, err := s.touchLastUsed(ctx, id)
	if err != nil {
		if s.lastUsedRecorder.warningActive.CompareAndSwap(false, true) {
			slog.WarnContext(ctx, lastUsedUpdateFailedEvent,
				slog.String("keyId", id), slog.Any("error", err))
		}
		s.lastUsedRecorder.forget(id)

		return
	}
	if !found {
		s.lastUsedRecorder.forget(id)

		return
	}
	s.lastUsedRecorder.warningActive.Store(false)
}
