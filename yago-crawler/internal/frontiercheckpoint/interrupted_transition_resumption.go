package frontiercheckpoint

import "context"

func (checkpoint *FrontierCheckpoint) resumeInterruptedTransitions(ctx context.Context) error {
	for _, resume := range []func(context.Context) error{
		checkpoint.resumeDeletions,
		checkpoint.resumeSeedManifestTransitions,
		checkpoint.resumeCancelledRuns,
		checkpoint.resumeRetiredHostTransitions,
	} {
		if err := resume(ctx); err != nil {
			return err
		}
	}

	return nil
}
