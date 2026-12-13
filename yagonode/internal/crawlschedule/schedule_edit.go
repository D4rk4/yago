package crawlschedule

import (
	"context"
	"fmt"
	"strings"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func (s *Store) Update(ctx context.Context, schedule Schedule) error {
	edited, err := validatedSchedule(schedule)
	if err != nil {
		return err
	}

	return s.mutate(ctx, edited.ID, func(stored *Schedule) {
		stored.Seeds = edited.Seeds
		stored.Scope = edited.Scope
		stored.MaxDepth = edited.MaxDepth
		stored.Interval = edited.Interval
	})
}

func (s *Store) Get(ctx context.Context, id string) (Schedule, error) {
	var schedule Schedule
	if err := s.vault.View(ctx, func(tx *vault.Txn) error {
		stored, found, err := s.records.Get(tx, vault.Key(id))
		if err != nil {
			return fmt.Errorf("read crawl schedule: %w", err)
		}
		if !found {
			return fmt.Errorf("no such schedule %q", id)
		}
		schedule = stored

		return nil
	}); err != nil {
		return Schedule{}, fmt.Errorf("view crawl schedules: %w", err)
	}

	return schedule, nil
}

func validatedSchedule(schedule Schedule) (Schedule, error) {
	schedule.Name = strings.TrimSpace(schedule.Name)
	schedule.Seeds = cleanSeeds(schedule.Seeds)
	if schedule.Name == "" {
		return Schedule{}, fmt.Errorf("schedule name is empty")
	}
	if len(schedule.Seeds) == 0 {
		return Schedule{}, fmt.Errorf("schedule has no seed URLs")
	}
	if schedule.Interval < MinInterval {
		return Schedule{}, fmt.Errorf("interval must be at least %s", MinInterval)
	}
	schedule.ID = scheduleID(schedule.Name)

	return schedule, nil
}
