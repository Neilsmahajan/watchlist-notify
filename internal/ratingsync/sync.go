package ratingsync

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/neilsmahajan/watchlist-notify/internal/imdbsync"
	"github.com/neilsmahajan/watchlist-notify/internal/models"
	"github.com/neilsmahajan/watchlist-notify/internal/providers/imdb"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

const (
	// Lease is how long after its claim a read may write the user's rows:
	// the IMDb list sync's lease, under the same lockout (the API refuses to
	// link or unlink the ratings for imdbsync.LinkLockout after a claim).
	// Every write to the rows is leased, inserts included: a row written
	// after the user unlinked would outlive their opt-out.
	Lease = imdbsync.OwnershipLease
	// writeTimeout bounds one write (a batch for most of them), and is never
	// more than what is left of the lease.
	writeTimeout = 5 * time.Second
	// WriteReserve is the part of the lease kept for the writes: lookups stop
	// that long before the lease ends.
	WriteReserve = 10 * time.Second
)

// Store is the persistence a sync needs. database.Service satisfies it.
type Store interface {
	GetIMDbRatingsLink(ctx context.Context, userID primitive.ObjectID) (*models.IMDbRatingsLink, error)
	ListIMDbRatings(ctx context.Context, userID, generation primitive.ObjectID) ([]*models.IMDbRating, error)
	InsertIMDbRatings(ctx context.Context, rows []*models.IMDbRating) ([]*models.IMDbRating, error)
	UpdateIMDbRatingScores(ctx context.Context, userID primitive.ObjectID, scores []models.IMDbRatingScore, at time.Time) (int, error)
	MatchIMDbRatings(ctx context.Context, userID primitive.ObjectID, matches []models.IMDbRatingMatch, at time.Time) (int, error)
	MarkIMDbRatingsUnmatched(ctx context.Context, userID primitive.ObjectID, ids []primitive.ObjectID, at time.Time) (int, error)
	MarkIMDbRatingMissing(ctx context.Context, userID, id primitive.ObjectID, since time.Time) (bool, error)
	ClearIMDbRatingMissing(ctx context.Context, userID, id primitive.ObjectID) (bool, error)
	DeleteMissingIMDbRating(ctx context.Context, userID, id primitive.ObjectID, missingSince time.Time) (bool, error)
	ListIMDbRatingGenerations(ctx context.Context, userID primitive.ObjectID) ([]primitive.ObjectID, error)
	DeleteIMDbRatingGenerations(ctx context.Context, userID primitive.ObjectID, generations []primitive.ObjectID) (int, error)
}

// Reader is the part of the IMDb client that reads ratings.
type Reader interface {
	FetchRatedTitles(ctx context.Context, userID string) (imdb.List, error)
	FetchUserRatings(ctx context.Context, userID string, ids []string) (map[string]imdb.UserRating, error)
}

// Resolver maps IMDb IDs to TMDb titles. *imdbsync.Reconciler satisfies it.
type Resolver interface {
	Resolve(ctx context.Context, ids []string, budget time.Duration) (map[string]imdbsync.Target, map[string]bool, int, error)
}

// Syncer reads a user's ratings and stores them.
type Syncer struct {
	store        Store
	reader       Reader
	resolver     Resolver
	now          func() time.Time
	writeTimeout time.Duration
}

// Option configures a Syncer.
type Option func(*Syncer)

// WithClock replaces the source of the current time.
func WithClock(now func() time.Time) Option { return func(s *Syncer) { s.now = now } }

// New returns a Syncer. resolver may be nil: titles then stay pending.
func New(store Store, reader Reader, resolver Resolver, opts ...Option) *Syncer {
	s := &Syncer{store: store, reader: reader, resolver: resolver, now: time.Now, writeTimeout: writeTimeout}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Read is what was read from IMDb for one user: the rated titles, and the
// scores of the kept ones. The errors are exactly the client's.
type Read struct {
	List     imdb.List
	ListErr  error
	Scores   map[string]imdb.UserRating
	ScoreErr error
}

// Read fetches the user's rated titles, then the scores of those of a kept
// type. Its requests are the only IMDb reads a sync makes; the caller has
// claimed them (ClaimIMDbRatingsAttempt) and bounds them with ctx.
func (s *Syncer) Read(ctx context.Context, imdbUserID string) Read {
	var r Read
	r.List, r.ListErr = s.reader.FetchRatedTitles(ctx, imdbUserID)
	if errors.Is(r.ListErr, imdb.ErrTooLarge) {
		return r
	}
	var ids []string
	for _, e := range r.List.Entries {
		if Kept(e.TypeID) {
			ids = append(ids, e.IMDbID)
		}
	}
	if len(ids) > 0 {
		r.Scores, r.ScoreErr = s.reader.FetchUserRatings(ctx, imdbUserID, ids)
	}
	return r
}

// Request is one read to store.
type Request struct {
	UserID primitive.ObjectID
	// Link is the link the read was for, as stored when the run began; the
	// state returned is it with this run's outcome. Its IMDbUserID and
	// LinkedAt must still be what is stored when the run writes, or nothing
	// is written (Result.LinkChanged).
	Link models.IMDbRatingsLink
	Mode Mode
	Read Read
	// At is when the read was claimed; zero means now. The lease runs from
	// it, marks are stamped with it and it becomes last_attempt_at.
	At time.Time
	// LookupBudget bounds the TMDb lookups; it is cut so that WriteReserve
	// of the lease is left after them. Zero means as long as the lease
	// allows.
	LookupBudget time.Duration
	// DryRun reads, looks up and plans, and writes nothing.
	DryRun bool
}

// Result is what a sync did; after a dry run, what it would have done.
type Result struct {
	// State is Request.Link with this run's outcome, for the caller to store
	// (UpdateIMDbRatingsLink, which stores it only on the same link).
	State models.IMDbRatingsLink
	Plan  Plan
	// Read: how many title IDs were read, how many of them were skipped as
	// another kind of title and how many kept ones came without a score.
	Read     int
	Skipped  int
	Unscored int
	Complete bool
	// Writes made.
	Inserted        int
	ScoresUpdated   int
	Matched         int
	MarkedUnmatched int
	Unmarked        int
	MarkedMissing   int
	Removed         int
	// StaleRemoved counts rows of earlier link generations the daily sync
	// deleted: what a replaced link left when its cleanup failed.
	StaleRemoved int
	Lookups      int
	// NewTitles are the TMDb titles of rows that were matched in this run,
	// for storing availability baselines.
	NewTitles []models.TitleRef
	// LinkChanged: the stored link was no longer Request.Link, so nothing
	// (or, if found before the removals, nothing more) was written.
	LinkChanged bool
	// LeaseExpired: the lease ended before every write was made.
	LeaseExpired bool
	// Err is the first failure; the writes stopped there.
	Err error
}

// Sync stores what was read. Writes go in the order scores, inserts,
// matches, unmatched marks, cleared marks, new marks, removals; each is made
// only while the lease lasts and the first failure stops them, so nothing is
// ever removed after a write went wrong. The link is read before the first
// write and again before the marks.
func (s *Syncer) Sync(ctx context.Context, req Request) Result {
	at := req.At
	if at.IsZero() {
		at = s.now()
	}
	at = at.UTC().Truncate(time.Millisecond)
	leaseEnd := at.Add(Lease)
	res := Result{State: req.Link}
	res.State.LastAttemptAt = &at

	if failed, status, code := readFailure(req.Read); failed {
		res.State.LastStatus, res.State.LastError = status, code
		return res
	}

	seen := make(map[string]bool, len(req.Read.List.Entries))
	var incoming []Incoming
	for _, e := range req.Read.List.Entries {
		seen[e.IMDbID] = true
		if !Kept(e.TypeID) {
			res.Skipped++
			continue
		}
		score, ok := req.Read.Scores[e.IMDbID]
		if !ok {
			res.Unscored++
			continue
		}
		mediaType := models.MediaTypeMovie
		if e.IsSeries {
			mediaType = models.MediaTypeTV
		}
		incoming = append(incoming, Incoming{IMDbID: e.IMDbID, Score: score.Score, RatedAt: score.RatedAt.UTC().Truncate(time.Millisecond), MediaType: mediaType})
	}
	res.Read = len(seen)
	res.Complete = req.Read.ListErr == nil && req.Read.List.Complete && req.Read.ScoreErr == nil && res.Unscored == 0
	res.State.Total = max(req.Read.List.Total, res.Read)
	res.State.Skipped = res.Skipped

	// leased runs one store call, given what is left of the lease (at most
	// writeTimeout). held is false, and nothing is called, once it is over.
	leased := func(call func(ctx context.Context) error) (held bool, err error) {
		left := leaseEnd.Sub(s.now())
		if left <= 0 {
			return false, nil
		}
		callCtx, cancel := context.WithTimeout(ctx, min(left, s.writeTimeout))
		defer cancel()
		return true, call(callCtx)
	}
	linkHeld := func() bool {
		var link *models.IMDbRatingsLink
		held, err := leased(func(ctx context.Context) error {
			var err error
			link, err = s.store.GetIMDbRatingsLink(ctx, req.UserID)
			return err
		})
		switch {
		case !held:
			res.LeaseExpired = true
		case err != nil:
			res.Err = fmt.Errorf("read link: %w", err)
		case link == nil || link.IMDbUserID != req.Link.IMDbUserID || link.Generation != req.Link.Generation ||
			!link.LinkedAt.Equal(req.Link.LinkedAt):
			res.LinkChanged = true
		default:
			return true
		}
		return false
	}

	if !linkHeld() {
		return s.finish(res, nil, false, at)
	}
	gen := req.Link.Generation
	// Rows of earlier generations are never read or shown; a link request
	// deletes them once its new link is stored, and if that failed the
	// daily sync does, under its claim, which keeps the link as it is. The
	// delete names the generations it read under the claim: if it reaches
	// the database late, after the claim and a relink, a newer generation is
	// not among them. A failure here stops nothing: they wait for the next
	// day.
	if req.Mode == ModeSync && !req.DryRun {
		_, _ = leased(func(ctx context.Context) error {
			gens, err := s.store.ListIMDbRatingGenerations(ctx, req.UserID)
			if err != nil {
				return err
			}
			var stale []primitive.ObjectID
			for _, g := range gens {
				if g != gen {
					stale = append(stale, g)
				}
			}
			res.StaleRemoved, err = s.store.DeleteIMDbRatingGenerations(ctx, req.UserID, stale)
			return err
		})
	}
	var existing []*models.IMDbRating
	if _, err := leased(func(ctx context.Context) error {
		var err error
		existing, err = s.store.ListIMDbRatings(ctx, req.UserID, gen)
		return err
	}); err != nil {
		res.Err = fmt.Errorf("list ratings: %w", err)
		return s.finish(res, nil, false, at)
	}

	var resolved map[string]imdbsync.Target
	var unmatched map[string]bool
	if ids := LookupIDs(existing, incoming, at); len(ids) > 0 && s.resolver != nil {
		budget := leaseEnd.Add(-WriteReserve).Sub(s.now())
		if req.LookupBudget > 0 {
			budget = min(budget, req.LookupBudget)
		}
		if budget > 0 {
			var err error
			resolved, unmatched, res.Lookups, err = s.resolver.Resolve(ctx, ids, budget)
			if err != nil {
				// Stored titles could not be read: every ID stays pending,
				// and everything else is still stored.
				resolved, unmatched = nil, nil
			}
		}
	}

	res.Plan = BuildPlan(Input{
		Mode:      req.Mode,
		Now:       at,
		LinkedAt:  req.Link.LinkedAt,
		Existing:  existing,
		Incoming:  incoming,
		Seen:      seen,
		Complete:  res.Complete,
		Resolved:  resolved,
		Unmatched: unmatched,
	})
	if req.DryRun {
		p := res.Plan
		res.Inserted, res.ScoresUpdated, res.Matched = len(p.Insert), len(p.Scores), len(p.Match)
		res.MarkedUnmatched, res.Unmarked = len(p.MarkUnmatched), len(p.ClearMissing)
		res.MarkedMissing, res.Removed = len(p.MarkMissing), len(p.Remove)
		return s.finish(res, Simulate(req.UserID, existing, p, at), true, at)
	}
	s.apply(&res, req.UserID, gen, at, leased, linkHeld)

	// The counts on the link are the rows as stored now. If they cannot be
	// read, the counts are left as they were.
	var rows []*models.IMDbRating
	held, err := leased(func(ctx context.Context) error {
		var err error
		rows, err = s.store.ListIMDbRatings(ctx, req.UserID, gen)
		return err
	})
	if !held || err != nil {
		return s.finish(res, nil, false, at)
	}
	return s.finish(res, rows, true, at)
}

// apply makes the plan's writes, in order, stopping at the first failure or
// when the lease is over.
func (s *Syncer) apply(res *Result, userID, gen primitive.ObjectID, at time.Time, leased func(func(context.Context) error) (bool, error), linkHeld func() bool) {
	p := res.Plan
	step := func(what string, call func(ctx context.Context) error) bool {
		if res.Err != nil || res.LeaseExpired || res.LinkChanged {
			return false
		}
		held, err := leased(call)
		switch {
		case !held:
			res.LeaseExpired = true
		case err != nil:
			res.Err = fmt.Errorf("%s: %w", what, err)
		}
		return held && err == nil
	}

	if len(p.Scores) > 0 {
		step("update scores", func(ctx context.Context) error {
			n, err := s.store.UpdateIMDbRatingScores(ctx, userID, p.Scores, at)
			res.ScoresUpdated = n
			return err
		})
	}
	if len(p.Insert) > 0 {
		step("insert ratings", func(ctx context.Context) error {
			inserted, err := s.store.InsertIMDbRatings(ctx, newRows(userID, gen, p.Insert, at))
			res.Inserted = len(inserted)
			for _, row := range inserted {
				if ref, ok := row.TitleRef(); ok {
					res.NewTitles = append(res.NewTitles, ref)
				}
			}
			return err
		})
	}
	if len(p.Match) > 0 {
		step("match ratings", func(ctx context.Context) error {
			n, err := s.store.MatchIMDbRatings(ctx, userID, p.Match, at)
			res.Matched = n
			if n > 0 {
				for _, m := range p.Match {
					res.NewTitles = append(res.NewTitles, m.Ref)
				}
			}
			return err
		})
	}
	if len(p.MarkUnmatched) > 0 {
		step("mark unmatched", func(ctx context.Context) error {
			n, err := s.store.MarkIMDbRatingsUnmatched(ctx, userID, p.MarkUnmatched, at)
			res.MarkedUnmatched = n
			return err
		})
	}
	for _, id := range p.ClearMissing {
		step("clear missing mark", func(ctx context.Context) error {
			done, err := s.store.ClearIMDbRatingMissing(ctx, userID, id)
			if done {
				res.Unmarked++
			}
			return err
		})
	}
	if len(p.MarkMissing)+len(p.Remove) == 0 || res.Err != nil || res.LeaseExpired || !linkHeld() {
		return
	}
	for _, id := range p.MarkMissing {
		step("mark missing", func(ctx context.Context) error {
			done, err := s.store.MarkIMDbRatingMissing(ctx, userID, id, at)
			if done {
				res.MarkedMissing++
			}
			return err
		})
	}
	for _, rm := range p.Remove {
		step("remove rating", func(ctx context.Context) error {
			done, err := s.store.DeleteMissingIMDbRating(ctx, userID, rm.ID, rm.MissingSince)
			if done {
				res.Removed++
			}
			return err
		})
	}
}

// finish works out the state to store. rows are the user's rows after the
// run when known; when not, the counts are left as they were.
func (s *Syncer) finish(res Result, rows []*models.IMDbRating, known bool, at time.Time) Result {
	if known {
		c := Count(rows)
		res.State.Stored, res.State.Matched, res.State.Unmatched, res.State.Pending = c.Stored, c.Matched, c.Unmatched, c.Pending
	}
	switch {
	case !res.Complete:
		res.State.LastStatus, res.State.LastError = models.IMDbStatusPartial, models.RatingsErrPartialRead
	case res.Err != nil || res.LinkChanged:
		res.State.LastStatus, res.State.LastError = models.IMDbStatusPartial, models.RatingsErrNotApplied
	case res.LeaseExpired:
		res.State.LastStatus, res.State.LastError = models.IMDbStatusPartial, models.RatingsErrOutOfTime
	case res.State.Pending > 0:
		res.State.LastStatus, res.State.LastError = models.IMDbStatusPartial, models.RatingsErrLookupsPending
	default:
		res.State.LastStatus, res.State.LastError = models.IMDbStatusOK, ""
	}
	if res.Complete && res.Err == nil && !res.LinkChanged && !res.LeaseExpired {
		res.State.LastSyncedAt = &at
	}
	return res
}

// readFailure says whether the read gave nothing to store, and the status
// and code to record then.
func readFailure(r Read) (failed bool, status, code string) {
	switch {
	case errors.Is(r.ListErr, imdb.ErrTooLarge):
		return true, models.IMDbStatusFailed, models.RatingsErrTooMany
	case errors.Is(r.ListErr, imdb.ErrNotFound) && len(r.List.Entries) == 0,
		errors.Is(r.ScoreErr, imdb.ErrNotFound) && len(r.Scores) == 0:
		return true, models.IMDbStatusNotFound, models.RatingsErrNotPublic
	case r.ListErr != nil && len(r.List.Entries) == 0:
		return true, models.IMDbStatusFailed, models.RatingsErrUnreachable
	case errors.Is(r.ScoreErr, imdb.ErrScoreQueryOutdated) && len(r.Scores) == 0:
		return true, models.IMDbStatusFailed, models.RatingsErrScoreQuery
	case r.ScoreErr != nil && len(r.Scores) == 0:
		return true, models.IMDbStatusFailed, models.RatingsErrUnreachable
	}
	return false, "", ""
}

func newRows(userID, gen primitive.ObjectID, adds []NewRating, at time.Time) []*models.IMDbRating {
	rows := make([]*models.IMDbRating, len(adds))
	for i, add := range adds {
		row := &models.IMDbRating{
			UserID: userID, Generation: gen, IMDbID: add.IMDbID, MediaType: add.MediaType,
			Score: add.Score, RatedAt: add.RatedAt, FirstSeenAt: at, UpdatedAt: at,
		}
		switch {
		case add.Ref != nil:
			row.MediaType, row.TMDbID = add.Ref.MediaType, add.Ref.TMDbID
		case add.Unmatched:
			unmatchedAt := at
			row.UnmatchedAt = &unmatchedAt
		}
		rows[i] = row
	}
	return rows
}

// Counts describe a user's rows.
type Counts struct {
	Stored, Matched, Unmatched, Pending int
}

// Count counts rows: matched to a TMDb title, unmatched (TMDb does not know
// the title) or pending (not looked up yet, or the lookup failed).
func Count(rows []*models.IMDbRating) Counts {
	c := Counts{Stored: len(rows)}
	for _, row := range rows {
		switch {
		case row.TMDbID > 0:
			c.Matched++
		case row.UnmatchedAt != nil:
			c.Unmatched++
		default:
			c.Pending++
		}
	}
	return c
}

// Simulate returns the rows as they would be after every write of the plan
// succeeded, for a dry run's counts.
func Simulate(userID primitive.ObjectID, existing []*models.IMDbRating, p Plan, at time.Time) []*models.IMDbRating {
	byID := make(map[primitive.ObjectID]*models.IMDbRating, len(existing))
	var out []*models.IMDbRating
	for _, row := range existing {
		cp := *row
		byID[row.ID] = &cp
		out = append(out, &cp)
	}
	for _, m := range p.Match {
		if row := byID[m.ID]; row != nil {
			row.MediaType, row.TMDbID, row.UnmatchedAt = m.Ref.MediaType, m.Ref.TMDbID, nil
		}
	}
	for _, id := range p.MarkUnmatched {
		if row := byID[id]; row != nil {
			t := at
			row.UnmatchedAt = &t
		}
	}
	removed := make(map[primitive.ObjectID]bool, len(p.Remove))
	for _, rm := range p.Remove {
		removed[rm.ID] = true
	}
	kept := out[:0]
	for _, row := range out {
		if !removed[row.ID] {
			kept = append(kept, row)
		}
	}
	return append(kept, newRows(userID, primitive.NilObjectID, p.Insert, at)...)
}
