package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/neilsmahajan/watchlist-notify/internal/availability"
	"github.com/neilsmahajan/watchlist-notify/internal/models"
)

// RefreshStore lists what the refresh has to cover.
type RefreshStore interface {
	DistinctWatchlistTitles(ctx context.Context) ([]models.TitleRef, error)
	DistinctUserRegions(ctx context.Context) ([]string, error)
}

// TitleRefresher refreshes a set of titles; *availability.Refresher does.
type TitleRefresher interface {
	RefreshAll(ctx context.Context, refs []models.TitleRef, regions []string) (availability.Summary, error)
}

// RatedTitleStore lists the titles users rated on IMDb.
type RatedTitleStore interface {
	DistinctRatedTitles(ctx context.Context) ([]models.TitleRef, error)
}

// ratedRefreshBudget bounds the refresh of rated titles that are on no
// watchlist (see budget.go). It runs after the watchlist refresh, so it can
// never hold that back. Titles it does not get to keep their stored
// availability and are still due on the next run. One TMDb call per title,
// 8 in flight, covers a few thousand titles in that time; titles checked
// within the refresher's minimum age (20 h) cost nothing.
const ratedRefreshBudget = 3 * time.Minute

// RefreshTask refreshes stored availability for every title on any watchlist,
// in every region a user is in, and then for the titles users rated on IMDb
// that are on no watchlist.
type RefreshTask struct {
	Store     RefreshStore
	Refresher TitleRefresher
	// Rated may be nil: rated titles are then not refreshed.
	Rated         RatedTitleStore
	DefaultRegion string
	Logger        *slog.Logger
	// RatedBudget bounds the rated titles' refresh; zero means
	// ratedRefreshBudget.
	RatedBudget time.Duration
}

// Run refreshes all titles and logs a summary. Individual titles may fail;
// the task fails only when it could not start or nothing at all worked.
func (t *RefreshTask) Run(ctx context.Context) error {
	logger := t.Logger
	if logger == nil {
		logger = slog.Default()
	}

	refs, err := t.Store.DistinctWatchlistTitles(ctx)
	if err != nil {
		return fmt.Errorf("list watchlist titles: %w", err)
	}
	userRegions, err := t.Store.DistinctUserRegions(ctx)
	if err != nil {
		return fmt.Errorf("list user regions: %w", err)
	}
	regions := availability.TrackedRegions(userRegions, t.DefaultRegion)

	sum, err := t.Refresher.RefreshAll(ctx, refs, regions)
	if err != nil {
		return err
	}

	logger.Info("refresh summary",
		"titles", sum.Titles,
		"regions", regions,
		"fresh", sum.Fresh,
		"refreshed", sum.Refreshed,
		"baselines", sum.Baselines,
		"changed", sum.Changed,
		"events", sum.Events,
		"not_found", sum.NotFound,
		"superseded", sum.Superseded,
		"failures", sum.Failed,
		"skipped", sum.Skipped,
		"duration_ms", sum.Duration.Milliseconds(),
	)
	// These two keep the provider mapping honest: a service that only matches
	// by name should get its ID added to the table, and an unmapped provider
	// that is really one of our services is a gap in it.
	if len(sum.NameMatched) > 0 {
		logger.Info("refresh: providers matched by name only", "providers", sum.NameMatched)
	}
	if len(sum.Unmapped) > 0 {
		logger.Info("refresh: streaming providers without a service code", "providers", sum.Unmapped)
	}

	if due := sum.Titles - sum.Fresh; due > 0 && sum.Refreshed+sum.NotFound == 0 {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("refresh stopped before any title was refreshed: %w", err)
		}
		return errors.New("refresh: no title could be refreshed")
	}
	t.refreshRated(ctx, logger, refs, regions)
	return nil
}

// refreshRated refreshes the rated titles that are on no watchlist, within
// its budget. Rated titles get availability for the Rewatch shelf; changes
// to them are recorded like any other, and only reach a digest if someone
// has the title on their watchlist. Its failures are logged and never fail
// the task.
func (t *RefreshTask) refreshRated(ctx context.Context, logger *slog.Logger, watchlist []models.TitleRef, regions []string) {
	if t.Rated == nil || ctx.Err() != nil {
		return
	}
	budget := t.RatedBudget
	if budget <= 0 {
		budget = ratedRefreshBudget
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	rated, err := t.Rated.DistinctRatedTitles(ctx)
	if err != nil {
		logger.Warn("refresh: rated titles could not be listed", "error", err.Error())
		return
	}
	done := make(map[string]bool, len(watchlist))
	for _, ref := range watchlist {
		done[ref.Key()] = true
	}
	var refs []models.TitleRef
	for _, ref := range rated {
		if !done[ref.Key()] {
			done[ref.Key()] = true
			refs = append(refs, ref)
		}
	}
	if len(refs) == 0 {
		return
	}
	sum, err := t.Refresher.RefreshAll(ctx, refs, regions)
	if err != nil {
		logger.Warn("refresh: rated titles not refreshed", "error", err.Error())
		return
	}
	logger.Info("refresh summary (rated titles)",
		"titles", sum.Titles,
		"fresh", sum.Fresh,
		"refreshed", sum.Refreshed,
		"baselines", sum.Baselines,
		"changed", sum.Changed,
		"not_found", sum.NotFound,
		"failures", sum.Failed,
		"skipped", sum.Skipped,
		"duration_ms", sum.Duration.Milliseconds(),
	)
}
