package main

import (
	"context"
	"sort"
	"strings"
	"time"
)

// OverviewSprout is the compact 14-day sprout-plan state shown on the main
// panel. The start day is day 0, day 14 is the goal, and "today" rolls over
// at 03:00 Beijing time — the same rules used by /days-tracker.
type OverviewSprout struct {
	StartDate string `json:"start_date"`
	Day       int    `json:"day"`
	Remaining int    `json:"remaining"`
	Progress  int    `json:"progress"`
	Status    string `json:"status"` // upcoming / active / near / achieved / invalid
	Notes     string `json:"notes,omitempty"`
}

// OverviewSproutItem is one tracked role in the compact main-panel summary.
// It deliberately contains only what the summary renders: no gold totals,
// grouping, weekly-task state or hero-return data.
type OverviewSproutItem struct {
	AccountName string         `json:"account_name"`
	Sprout      OverviewSprout `json:"sprout"`
}

func describeSprout(startDate, notes string, now time.Time) OverviewSprout {
	startDate = strings.TrimSpace(startDate)
	out := OverviewSprout{StartDate: startDate, Notes: notes, Status: "invalid"}
	start, err := time.ParseInLocation(gameDayLayout, startDate, beijingZone)
	if err != nil {
		return out
	}
	eff := now.In(beijingZone).Add(-gameDayCutoffHour * time.Hour)
	effDay := time.Date(eff.Year(), eff.Month(), eff.Day(), 0, 0, 0, 0, beijingZone)
	days := int(effDay.Sub(start).Hours() / 24)
	out.Day = days
	switch {
	case days < 0:
		out.Status = "upcoming"
		out.Remaining = 14
		out.Progress = 0
	case days >= 14:
		out.Status = "achieved"
		out.Remaining = 0
		out.Progress = 100
	default:
		out.Remaining = 14 - days
		out.Progress = (days*100 + 7) / 14 // round half up
		if out.Remaining <= 3 {
			out.Status = "near"
		} else {
			out.Status = "active"
		}
	}
	return out
}

func sproutSortRank(status string) int {
	switch status {
	case "near":
		return 0
	case "active":
		return 1
	case "upcoming":
		return 2
	case "achieved":
		return 3
	default:
		return 4
	}
}

func (a *App) buildOverviewSprouts(ctx context.Context, now time.Time) ([]OverviewSproutItem, error) {
	entries, err := a.getDaysTrackerEntries(ctx)
	if err != nil {
		return nil, err
	}
	now = now.In(beijingZone)
	items := make([]OverviewSproutItem, 0, len(entries))
	for _, e := range entries {
		notes := ""
		if e.Notes != nil {
			notes = *e.Notes
		}
		items = append(items, OverviewSproutItem{
			AccountName: e.AccountName,
			Sprout:      describeSprout(e.StartDate, notes, now),
		})
	}
	sort.SliceStable(items, func(i, j int) bool {
		ri, rj := sproutSortRank(items[i].Sprout.Status), sproutSortRank(items[j].Sprout.Status)
		if ri != rj {
			return ri < rj
		}
		if items[i].Sprout.Remaining != items[j].Sprout.Remaining {
			return items[i].Sprout.Remaining < items[j].Sprout.Remaining
		}
		return naturalLess(items[i].AccountName, items[j].AccountName)
	})
	return items, nil
}
