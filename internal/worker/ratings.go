package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/neilsmahajan/watchlist-notify/internal/models"
	"github.com/neilsmahajan/watchlist-notify/internal/ratingsync"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

// RatingsSyncMinGap is the least time between two worker reads of one
// user's IMDb ratings: once a day, like the list (IMDbSyncMinGap).
const RatingsSyncMinGap = IMDbSyncMinGap

// The longest the ratings task can run:
//
//	 15 s  ratingsListTimeout: listing the users who are due
//	180 s  ratingsTaskBudget: the last user is started just before it is up
//	  2 s  ratingsPause before that user
//	  5 s  ratingsClaimTimeout: claiming that user's read
//	 60 s  ratingsUserTimeout: that user's read, lookups and writes
//	 15 s  ratingsWriteTimeout: storing that user's status
//	 45 s  ratingsBaselineBudget: availability for newly matched titles
//	-----
//	322 s  ratingsWorstCase, about 5 and a half minutes
//
// Every database call has its own deadline, and Run puts the whole task
// under ratingsWorstCase as well, so a database that stops answering costs
// the job no more than this sum and the digest after it still runs.
// One user's writes must land within ratingsync.Lease (45 s) of the claim,
// so the per-user timeout needs little more than that. The read is the
// rated titles (250 a page) and their scores (250 a request): 4 requests
// for a few hundred ratings, 40 at the most (imdb.MaxRatings).
const (
	ratingsListTimeout    = 15 * time.Second
	ratingsClaimTimeout   = 5 * time.Second
	ratingsTaskBudget     = 3 * time.Minute
	ratingsPause          = 2 * time.Second
	ratingsUserTimeout    = 60 * time.Second
	ratingsFetchTimeout   = 25 * time.Second
	ratingsLookupBudget   = 30 * time.Second
	ratingsWriteTimeout   = 15 * time.Second
	ratingsBaselineBudget = 45 * time.Second
	ratingsWorstCase      = ratingsListTimeout + ratingsTaskBudget + ratingsPause + ratingsClaimTimeout +
		ratingsUserTimeout + ratingsWriteTimeout + ratingsBaselineBudget
)

// RatingsStore is the persistence the ratings task needs besides the sync's.
type RatingsStore interface {
	ListIMDbRatingsLinkedUsers(ctx context.Context, attemptedBefore time.Time) ([]*models.User, error)
	ClaimIMDbRatingsAttempt(ctx context.Context, userID primitive.ObjectID, now time.Time, minGap time.Duration) (bool, error)
	UpdateIMDbRatingsLink(ctx context.Context, userID primitive.ObjectID, link models.IMDbRatingsLink) (bool, error)
	GetTitles(ctx context.Context, keys []string, regions []string) (map[string]*models.Title, error)
}

// RatingsSyncer reads and stores one user's ratings; *ratingsync.Syncer does.
type RatingsSyncer interface {
	Read(ctx context.Context, imdbUserID string) ratingsync.Read
	Sync(ctx context.Context, req ratingsync.Request) ratingsync.Result
}

// RatingsTask keeps the stored IMDb ratings of users who linked them in step
// with IMDb, once a day.
type RatingsTask struct {
	Store  RatingsStore
	Syncer RatingsSyncer
	// Baselines may be nil; availability for newly matched titles is then
	// left to the next refresh.
	Baselines     BaselineStorer
	DefaultRegion string
	// DryRun reads and plans, and writes nothing: no rows, no status, no
	// record of the read.
	DryRun bool
	// Budget is how long a run keeps starting new users; zero means
	// ratingsTaskBudget.
	Budget time.Duration
	Logger *slog.Logger

	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration)
}

type ratingsSummary struct {
	users, synced, partial, failed, notFound, skipped, deferred, outOfTime int
	inserted, scoresUpdated, matched, removed, markedMissing               int
	lookups                                                                int
}

// Run reads the ratings of every linked user last read at least
// RatingsSyncMinGap ago, one at a time, longest wait first. One user's
// failure does not stop the others; the task fails only when the users could
// not be listed or not one of them could be read.
//
// The log carries user IDs and counts, never email addresses, IMDb user IDs
// or titles.
func (t *RatingsTask) Run(ctx context.Context) error {
	logger := t.Logger
	if logger == nil {
		logger = slog.Default()
	}
	now := t.Now
	if now == nil {
		now = time.Now
	}
	sleep := t.Sleep
	if sleep == nil {
		sleep = sleepContext
	}
	budget := t.Budget
	if budget <= 0 {
		budget = ratingsTaskBudget
	}
	started := now()
	// The task's own deadline: the sum above, whatever the job's context
	// allows. With a shorter Budget the last user still ends well within it.
	ctx, cancelTask := context.WithTimeout(ctx, ratingsWorstCase)
	defer cancelTask()

	listCtx, cancelList := context.WithTimeout(ctx, ratingsListTimeout)
	users, err := t.Store.ListIMDbRatingsLinkedUsers(listCtx, started.Add(-RatingsSyncMinGap))
	cancelList()
	if err != nil {
		return fmt.Errorf("list users with linked ratings: %w", err)
	}

	sum := ratingsSummary{users: len(users)}
	newByRegion := make(map[string][]models.TitleRef)
	read := false
	for _, user := range users {
		if ctx.Err() != nil || user.IMDbRatings == nil {
			sum.skipped++
			continue
		}
		if now().Sub(started) >= budget {
			sum.deferred++
			continue
		}
		// Before the claim: the claim starts the lease, and waiting must not
		// use it up.
		if read {
			sleep(ctx, ratingsPause)
		}
		claimedAt := now()
		if !t.DryRun {
			claimCtx, cancelClaim := context.WithTimeout(ctx, ratingsClaimTimeout)
			claimed, err := t.Store.ClaimIMDbRatingsAttempt(claimCtx, user.ID, claimedAt, RatingsSyncMinGap)
			cancelClaim()
			if err != nil {
				sum.failed++
				logger.Warn("ratings: claim failed", "user_id", user.ID.Hex(), "error", err.Error())
				continue
			}
			if !claimed {
				sum.skipped++
				continue
			}
		}
		read = true

		res := t.syncUser(ctx, user, claimedAt)
		switch res.State.LastStatus {
		case models.IMDbStatusOK:
			sum.synced++
		case models.IMDbStatusPartial:
			sum.partial++
		case models.IMDbStatusNotFound:
			sum.notFound++
		default:
			sum.failed++
		}
		if res.LeaseExpired {
			sum.outOfTime++
		}
		sum.inserted += res.Inserted
		sum.scoresUpdated += res.ScoresUpdated
		sum.matched += res.Matched
		sum.removed += res.Removed
		sum.markedMissing += res.MarkedMissing
		sum.lookups += res.Lookups
		if len(res.NewTitles) > 0 && !t.DryRun {
			region := user.RegionOr(t.DefaultRegion)
			newByRegion[region] = append(newByRegion[region], res.NewTitles...)
		}

		logger.Info("ratings: user synced",
			"user_id", user.ID.Hex(),
			"dry_run", t.DryRun,
			"status", res.State.LastStatus,
			"error_code", res.State.LastError,
			"read", res.Read,
			"skipped_types", res.Skipped,
			"unscored", res.Unscored,
			"complete", res.Complete,
			"inserted", res.Inserted,
			"scores_updated", res.ScoresUpdated,
			"matched", res.Matched,
			"marked_unmatched", res.MarkedUnmatched,
			"marked_missing", res.MarkedMissing,
			"unmarked", res.Unmarked,
			"removed", res.Removed,
			"stale_removed", res.StaleRemoved,
			"stored", res.State.Stored,
			"pending", res.State.Pending,
			"prune", string(res.Plan.Prune),
			"link_changed", res.LinkChanged,
			"lease_expired", res.LeaseExpired,
			"tmdb_lookups", res.Lookups,
		)
	}

	storeBaselines(ctx, logger, "ratings", t.Store, t.Baselines, newByRegion, ratingsBaselineBudget)

	logger.Info("ratings summary",
		"dry_run", t.DryRun,
		"users", sum.users,
		"synced", sum.synced,
		"partial", sum.partial,
		"failed", sum.failed,
		"not_found", sum.notFound,
		"skipped", sum.skipped,
		"deferred", sum.deferred,
		"out_of_time", sum.outOfTime,
		"inserted", sum.inserted,
		"scores_updated", sum.scoresUpdated,
		"matched", sum.matched,
		"marked_missing", sum.markedMissing,
		"removed", sum.removed,
		"tmdb_lookups", sum.lookups,
	)
	if attempted := sum.synced + sum.partial + sum.failed + sum.notFound; sum.failed > 0 && sum.failed == attempted {
		return errors.New("ratings: no user's ratings could be read")
	}
	return nil
}

// syncUser reads one user's ratings, stores them and stores the outcome on
// the link the run was for.
func (t *RatingsTask) syncUser(ctx context.Context, user *models.User, claimedAt time.Time) ratingsync.Result {
	logger := t.Logger
	if logger == nil {
		logger = slog.Default()
	}
	userCtx, cancel := context.WithTimeout(ctx, ratingsUserTimeout)
	defer cancel()

	fetchCtx, cancelFetch := context.WithTimeout(userCtx, ratingsFetchTimeout)
	read := t.Syncer.Read(fetchCtx, user.IMDbRatings.IMDbUserID)
	cancelFetch()
	if read.ListErr != nil || read.ScoreErr != nil {
		listErr, scoreErr := "", ""
		if read.ListErr != nil {
			listErr = read.ListErr.Error()
		}
		if read.ScoreErr != nil {
			scoreErr = read.ScoreErr.Error()
		}
		// The client's errors name a status or an error code, never a URL.
		logger.Warn("ratings: read incomplete", "user_id", user.ID.Hex(), "read", len(read.List.Entries),
			"scores", len(read.Scores), "list_error", listErr, "score_error", scoreErr)
	}

	res := t.Syncer.Sync(userCtx, ratingsync.Request{
		UserID:       user.ID,
		Link:         *user.IMDbRatings,
		Mode:         ratingsync.ModeSync,
		Read:         read,
		At:           claimedAt,
		LookupBudget: ratingsLookupBudget,
		DryRun:       t.DryRun,
	})
	if res.Err != nil {
		logger.Warn("ratings: sync stopped early", "user_id", user.ID.Hex(), "error", res.Err.Error())
	}
	if t.DryRun {
		return res
	}

	// The status is stored even when the run is being cancelled, but not past
	// the task's deadline.
	writeCtx, cancelWrite := context.WithTimeout(context.WithoutCancel(ctx), ratingsWriteTimeout)
	defer cancelWrite()
	if deadline, ok := ctx.Deadline(); ok {
		var cancelDeadline context.CancelFunc
		writeCtx, cancelDeadline = context.WithDeadline(writeCtx, deadline)
		defer cancelDeadline()
	}
	stored, err := t.Store.UpdateIMDbRatingsLink(writeCtx, user.ID, res.State)
	switch {
	case err != nil:
		logger.Warn("ratings: status not stored", "user_id", user.ID.Hex(), "error", err.Error())
	case !stored:
		logger.Info("ratings: link changed during sync; status dropped", "user_id", user.ID.Hex())
	}
	return res
}
