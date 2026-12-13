package yagonode

import (
	"context"
	"fmt"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/adminui"
	"github.com/D4rk4/yago/yagonode/internal/crawlschedule"
)

func (s crawlScheduleSource) UpdateSchedule(
	ctx context.Context,
	req adminui.CrawlScheduleRequest,
) error {
	interval, err := time.ParseDuration(req.Interval)
	if err != nil {
		return fmt.Errorf("parse interval: %w", err)
	}
	if err := s.store.Update(ctx, crawlschedule.Schedule{
		Name:     req.Name,
		Seeds:    req.Seeds,
		Scope:    req.Scope,
		MaxDepth: req.MaxDepth,
		Interval: interval,
	}); err != nil {
		return fmt.Errorf("update schedule: %w", err)
	}

	return nil
}

func (s crawlScheduleSource) RunSchedule(ctx context.Context, id string) error {
	schedule, err := s.store.Get(ctx, id)
	if err != nil {
		return fmt.Errorf("read schedule: %w", err)
	}
	if _, err := s.dispatch.Start(ctx, scheduledCrawlStart(schedule)); err != nil {
		return fmt.Errorf("start scheduled crawl: %w", err)
	}
	if err := s.store.MarkRan(ctx, schedule.ID, time.Now()); err != nil {
		return fmt.Errorf("mark schedule ran: %w", err)
	}

	return nil
}

func scheduledCrawlStart(schedule crawlschedule.Schedule) adminui.CrawlStart {
	return adminui.CrawlStart{
		Name:     schedule.Name,
		Seeds:    schedule.Seeds,
		Scope:    schedule.Scope,
		MaxDepth: schedule.MaxDepth,
	}
}
