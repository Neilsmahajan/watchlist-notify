package ratingsync

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/neilsmahajan/watchlist-notify/internal/imdbsync"
	"github.com/neilsmahajan/watchlist-notify/internal/models"
	"github.com/neilsmahajan/watchlist-notify/internal/providers/imdb"
	"github.com/neilsmahajan/watchlist-notify/internal/storetest"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

const urID = "ur10000001"

type fakeReader struct {
	list      imdb.List
	listErr   error
	scores    map[string]imdb.UserRating
	scoreErr  error
	askedFor  []string
	listCalls int
}

func (f *fakeReader) FetchRatedTitles(ctx context.Context, userID string) (imdb.List, error) {
	f.listCalls++
	return f.list, f.listErr
}

func (f *fakeReader) FetchUserRatings(ctx context.Context, userID string, ids []string) (map[string]imdb.UserRating, error) {
	f.askedFor = append(f.askedFor, ids...)
	return f.scores, f.scoreErr
}

type fakeResolver struct {
	mu        sync.Mutex
	targets   map[string]imdbsync.Target
	unmatched map[string]bool
	asked     [][]string
	budgets   []time.Duration
	err       error
}

func (f *fakeResolver) Resolve(ctx context.Context, ids []string, budget time.Duration) (map[string]imdbsync.Target, map[string]bool, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, ids)
	f.budgets = append(f.budgets, budget)
	if f.err != nil {
		return nil, nil, 0, f.err
	}
	res, un := map[string]imdbsync.Target{}, map[string]bool{}
	for _, id := range ids {
		if t, ok := f.targets[id]; ok {
			res[id] = t
		} else if f.unmatched[id] {
			un[id] = true
		}
	}
	return res, un, len(ids), nil
}

type entry struct {
	id, typ string
	score   int
}

func readOf(entries ...entry) *fakeReader {
	r := &fakeReader{scores: map[string]imdb.UserRating{}}
	for _, e := range entries {
		r.list.Entries = append(r.list.Entries, imdb.Entry{IMDbID: e.id, TypeID: e.typ, IsSeries: e.typ == "tvSeries"})
		if e.score > 0 {
			r.scores[e.id] = imdb.UserRating{Score: e.score, RatedAt: linkedAt}
		}
	}
	r.list.Total, r.list.Complete = len(entries), true
	return r
}

// clock is a settable time source.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

type fixture struct {
	store    *storetest.Store
	reader   *fakeReader
	resolver *fakeResolver
	clock    *clock
	syncer   *Syncer
	user     *models.User
	link     models.IMDbRatingsLink
}

func newFixture(t *testing.T, reader *fakeReader) *fixture {
	t.Helper()
	f := &fixture{
		store:  storetest.New(),
		reader: reader,
		resolver: &fakeResolver{
			targets:   map[string]imdbsync.Target{"tt0000001": {Ref: movieRef}, "tt0000002": {Ref: showRef}},
			unmatched: map[string]bool{"tt0000003": true},
		},
		clock: &clock{t: now},
	}
	f.syncer = New(f.store, f.reader, f.resolver, WithClock(f.clock.now))
	f.user = f.store.AddUser(&models.User{Email: "rater@example.com"})
	f.link = models.IMDbRatingsLink{IMDbUserID: urID, LinkedAt: linkedAt}
	if err := f.store.LinkIMDbRatings(context.Background(), f.user.ID, f.link); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) run(mode Mode, at time.Time) Result {
	f.clock.set(at)
	read := f.syncer.Read(context.Background(), urID)
	return f.syncer.Sync(context.Background(), Request{UserID: f.user.ID, Link: f.link, Mode: mode, Read: read, At: at})
}

func (f *fixture) rows() map[string]*models.IMDbRating {
	m := map[string]*models.IMDbRating{}
	for _, r := range f.store.Ratings(f.user.ID) {
		m[r.IMDbID] = r
	}
	return m
}

func standardRead() *fakeReader {
	return readOf(
		entry{"tt0000001", "movie", 9},
		entry{"tt0000002", "tvSeries", 8},
		entry{"tt0000003", "short", 4},
		entry{"tt0000004", "tvMovie", 7}, // the resolver cannot say: pending
		entry{"tt0000005", "tvEpisode", 10},
		entry{"tt0000006", "videoGame", 6},
	)
}

func TestSyncStoresTheRatings(t *testing.T) {
	f := newFixture(t, standardRead())
	res := f.run(ModeLink, now)
	if res.Err != nil {
		t.Fatalf("Sync: %v", res.Err)
	}
	if got := f.reader.askedFor; len(got) != 4 {
		t.Errorf("scores were asked for %v; want only the four kept titles", got)
	}
	rows := f.rows()
	if len(rows) != 4 || rows["tt0000005"] != nil || rows["tt0000006"] != nil {
		t.Fatalf("rows = %v; want the four films and series only", rows)
	}
	if r := rows["tt0000001"]; r.TMDbID != movieRef.TMDbID || r.MediaType != models.MediaTypeMovie || r.Score != 9 || !r.RatedAt.Equal(linkedAt) || !r.FirstSeenAt.Equal(now) || r.UserID != f.user.ID {
		t.Errorf("matched row = %+v", r)
	}
	if r := rows["tt0000002"]; r.TMDbID != showRef.TMDbID || r.MediaType != models.MediaTypeTV {
		t.Errorf("matched series = %+v", r)
	}
	if r := rows["tt0000003"]; r.TMDbID != 0 || r.UnmatchedAt == nil {
		t.Errorf("unmatched row = %+v", r)
	}
	if r := rows["tt0000004"]; r.TMDbID != 0 || r.UnmatchedAt != nil {
		t.Errorf("pending row = %+v", r)
	}
	s := res.State
	if s.Total != 6 || s.Skipped != 2 || s.Stored != 4 || s.Matched != 2 || s.Unmatched != 1 || s.Pending != 1 {
		t.Errorf("state counts = %+v", s)
	}
	if s.LastStatus != models.IMDbStatusPartial || s.LastError != models.RatingsErrLookupsPending {
		t.Errorf("status = %s/%s, want partial/lookups_pending", s.LastStatus, s.LastError)
	}
	if s.LastSyncedAt == nil || !s.LastSyncedAt.Equal(now) || s.LastAttemptAt == nil || !s.LastAttemptAt.Equal(now) {
		t.Errorf("times = %v / %v", s.LastSyncedAt, s.LastAttemptAt)
	}
	if s.IMDbUserID != urID || !s.LinkedAt.Equal(linkedAt) {
		t.Errorf("the state names another link: %+v", s)
	}
	if len(res.NewTitles) != 2 {
		t.Errorf("NewTitles = %v; want the two matched titles", res.NewTitles)
	}
	if got := f.resolver.asked[0]; len(got) != 4 || got[0] != "tt0000001" {
		t.Errorf("looked up %v; want the four new titles, highest score first", got)
	}

	// The next day only the pending one is looked up, and it matches.
	f.resolver.targets["tt0000004"] = imdbsync.Target{Ref: models.TitleRef{MediaType: models.MediaTypeMovie, TMDbID: 77}}
	res = f.run(ModeSync, now.Add(24*time.Hour))
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if got := f.resolver.asked[1]; len(got) != 1 || got[0] != "tt0000004" {
		t.Errorf("second run looked up %v; want only the pending title", got)
	}
	if res.State.LastStatus != models.IMDbStatusOK || res.State.Pending != 0 || res.State.Matched != 3 || res.Matched != 1 {
		t.Errorf("after the second run: %+v (matched %d)", res.State, res.Matched)
	}
	if res.Inserted != 0 || res.MarkedMissing != 0 {
		t.Errorf("second run inserted %d and marked %d", res.Inserted, res.MarkedMissing)
	}
}

func TestSyncUpdatesScoresAndRemovesOnTheSecondStrike(t *testing.T) {
	f := newFixture(t, standardRead())
	f.run(ModeLink, now)

	// The user changes a score and deletes a rating on IMDb.
	f.reader = readOf(
		entry{"tt0000001", "movie", 10},
		entry{"tt0000002", "tvSeries", 8},
		entry{"tt0000004", "tvMovie", 7},
	)
	f.syncer.reader = f.reader
	day1 := now.Add(24 * time.Hour)
	res := f.run(ModeSync, day1)
	if res.Err != nil || res.ScoresUpdated != 1 || res.MarkedMissing != 1 || res.Removed != 0 {
		t.Fatalf("first strike: %+v", res)
	}
	rows := f.rows()
	if rows["tt0000001"].Score != 10 {
		t.Errorf("score not updated: %+v", rows["tt0000001"])
	}
	if r := rows["tt0000003"]; r == nil || r.MissingSince == nil || !r.MissingSince.Equal(day1) {
		t.Fatalf("first strike = %+v", r)
	}

	// An incomplete read neither removes it nor clears the mark.
	f.reader.list.Complete = false
	res = f.run(ModeSync, day1.Add(13*time.Hour))
	if res.Removed != 0 || res.Unmarked != 0 || res.State.LastError != models.RatingsErrPartialRead || res.State.LastSyncedAt != nil && res.State.LastSyncedAt.After(day1) {
		t.Errorf("incomplete read: %+v", res)
	}
	if f.rows()["tt0000003"] == nil {
		t.Fatal("an incomplete read removed a row")
	}

	// A complete read less than MinMissingAge after the mark waits.
	f.reader.list.Complete = true
	res = f.run(ModeSync, day1.Add(MinMissingAge-time.Minute))
	if res.Removed != 0 || f.rows()["tt0000003"] == nil {
		t.Fatalf("removed before MinMissingAge: %+v", res)
	}
	// From then on it goes.
	res = f.run(ModeSync, day1.Add(MinMissingAge))
	if res.Err != nil || res.Removed != 1 || res.State.Stored != 3 || res.State.LastSyncedAt == nil {
		t.Fatalf("second strike: %+v", res)
	}
	if f.rows()["tt0000003"] != nil {
		t.Error("the row survived its second strike")
	}
}

func TestSyncClearsTheMarkWhenTheRatingComesBack(t *testing.T) {
	f := newFixture(t, readOf(entry{"tt0000001", "movie", 9}, entry{"tt0000002", "tvSeries", 8}))
	f.run(ModeLink, now)
	f.syncer.reader = readOf(entry{"tt0000001", "movie", 9})
	if res := f.run(ModeSync, now.Add(24*time.Hour)); res.MarkedMissing != 1 {
		t.Fatalf("not marked: %+v", res)
	}
	f.syncer.reader = readOf(entry{"tt0000001", "movie", 9}, entry{"tt0000002", "tvSeries", 8})
	f.syncer.reader.(*fakeReader).list.Complete = false // even an incomplete read clears it
	if res := f.run(ModeSync, now.Add(48*time.Hour)); res.Unmarked != 1 {
		t.Fatalf("not cleared: %+v", res)
	}
	if r := f.rows()["tt0000002"]; r.MissingSince != nil {
		t.Errorf("mark kept: %+v", r)
	}
}

func TestSyncWritesNothingWhenTheReadFailed(t *testing.T) {
	tests := []struct {
		name   string
		reader *fakeReader
		status string
		code   string
	}{
		{"private ratings", &fakeReader{listErr: imdb.ErrNotFound}, models.IMDbStatusNotFound, models.RatingsErrNotPublic},
		{"IMDb down", &fakeReader{listErr: errors.New("imdb: status 503")}, models.IMDbStatusFailed, models.RatingsErrUnreachable},
		{"too many", func() *fakeReader { r := standardRead(); r.listErr = imdb.ErrTooLarge; return r }(), models.IMDbStatusFailed, models.RatingsErrTooMany},
		{"scores private", func() *fakeReader { r := standardRead(); r.scores, r.scoreErr = nil, imdb.ErrNotFound; return r }(), models.IMDbStatusNotFound, models.RatingsErrNotPublic},
		{"score query outdated", func() *fakeReader {
			r := standardRead()
			r.scores, r.scoreErr = nil, imdb.ErrScoreQueryOutdated
			return r
		}(), models.IMDbStatusFailed, models.RatingsErrScoreQuery},
		{"scores unreachable", func() *fakeReader { r := standardRead(); r.scores, r.scoreErr = nil, errors.New("timeout"); return r }(), models.IMDbStatusFailed, models.RatingsErrUnreachable},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, tc.reader)
			f.store.AddRating(&models.IMDbRating{UserID: f.user.ID, IMDbID: "tt0000009", Score: 5, MediaType: models.MediaTypeMovie})
			writes := f.store.Writes
			res := f.run(ModeSync, now)
			if res.State.LastStatus != tc.status || res.State.LastError != tc.code {
				t.Errorf("status = %s/%s, want %s/%s", res.State.LastStatus, res.State.LastError, tc.status, tc.code)
			}
			if f.store.Writes != writes || len(f.rows()) != 1 || f.rows()["tt0000009"].MissingSince != nil {
				t.Errorf("a failed read wrote: %d writes, rows %v", f.store.Writes-writes, f.rows())
			}
			if res.State.LastSyncedAt != nil {
				t.Error("a failed read counts as synced")
			}
			if len(f.resolver.asked) != 0 {
				t.Error("a failed read looked titles up")
			}
		})
	}
}

func TestSyncPartialScoresStoreWhatWasRead(t *testing.T) {
	r := standardRead()
	delete(r.scores, "tt0000002")
	r.scoreErr = errors.New("second batch failed")
	f := newFixture(t, r)
	f.store.AddRating(&models.IMDbRating{UserID: f.user.ID, IMDbID: "tt0000009", Score: 5, MediaType: models.MediaTypeMovie})
	res := f.run(ModeSync, now)
	if res.Err != nil || res.Complete || res.Inserted != 3 || res.Unscored != 1 {
		t.Fatalf("partial scores: %+v", res)
	}
	if res.MarkedMissing != 0 || f.rows()["tt0000009"].MissingSince != nil {
		t.Error("a partial read marked a row")
	}
	if res.State.LastStatus != models.IMDbStatusPartial || res.State.LastError != models.RatingsErrPartialRead {
		t.Errorf("status = %s/%s", res.State.LastStatus, res.State.LastError)
	}
}

func TestSyncWritesNothingForAChangedLink(t *testing.T) {
	for name, change := range map[string]func(f *fixture){
		"unlinked": func(f *fixture) {
			if ok, _ := f.store.UnlinkIMDbRatings(context.Background(), f.user.ID, now, 0); !ok {
				t.Fatal("unlink")
			}
		},
		"linked afresh": func(f *fixture) {
			l := f.link
			l.LinkedAt = now.Add(-time.Minute)
			_ = f.store.LinkIMDbRatings(context.Background(), f.user.ID, l)
		},
		"another IMDb user": func(f *fixture) {
			l := f.link
			l.IMDbUserID = "ur20000002"
			_ = f.store.LinkIMDbRatings(context.Background(), f.user.ID, l)
		},
		"another generation": func(f *fixture) {
			l := f.link
			l.Generation = primitive.NewObjectID()
			_ = f.store.LinkIMDbRatings(context.Background(), f.user.ID, l)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, standardRead())
			change(f)
			writes := f.store.Writes
			res := f.run(ModeSync, now)
			if !res.LinkChanged || f.store.Writes != writes || len(f.rows()) != 0 {
				t.Errorf("LinkChanged = %v, writes %d, rows %v", res.LinkChanged, f.store.Writes-writes, f.rows())
			}
			if len(f.resolver.asked) != 0 {
				t.Error("looked titles up for a link that is gone")
			}
		})
	}
}

// A sync reads, writes and counts only the rows of its link's generation.
// What earlier links left is never read; the daily sync deletes it, linking
// leaves that to the link request.
func TestSyncKeepsToItsGenerationAndDeletesEarlierOnes(t *testing.T) {
	f := newFixture(t, standardRead())
	f.link.Generation = primitive.NewObjectID()
	if err := f.store.LinkIMDbRatings(context.Background(), f.user.ID, f.link); err != nil {
		t.Fatal(err)
	}
	earlier := primitive.NewObjectID()
	f.store.AddRating(&models.IMDbRating{UserID: f.user.ID, Generation: earlier, IMDbID: "tt0000001", MediaType: models.MediaTypeMovie, Score: 2})
	f.store.AddRating(&models.IMDbRating{UserID: f.user.ID, IMDbID: "tt0000099", MediaType: models.MediaTypeMovie, Score: 3})

	res := f.run(ModeLink, now)
	if res.Err != nil {
		t.Fatalf("link: %v", res.Err)
	}
	if res.Inserted != 4 || res.State.Stored != 4 || res.StaleRemoved != 0 {
		t.Errorf("link: inserted %d, stored %d, stale removed %d; want 4, 4, 0 (an earlier generation is no conflict)", res.Inserted, res.State.Stored, res.StaleRemoved)
	}
	if n := len(f.store.Ratings(f.user.ID)); n != 6 {
		t.Errorf("%d rows stored, want 6: linking leaves the earlier rows to the link request", n)
	}

	res = f.run(ModeSync, now.Add(24*time.Hour))
	if res.Err != nil {
		t.Fatalf("sync: %v", res.Err)
	}
	if res.StaleRemoved != 2 {
		t.Errorf("stale removed = %d, want 2", res.StaleRemoved)
	}
	rows := f.store.Ratings(f.user.ID)
	if len(rows) != 4 {
		t.Fatalf("%d rows after the sync, want 4", len(rows))
	}
	for _, r := range rows {
		if r.Generation != f.link.Generation {
			t.Errorf("row %s has generation %s, want the link's", r.IMDbID, r.Generation.Hex())
		}
		if r.IMDbID == "tt0000001" && r.Score != 9 {
			t.Errorf("tt0000001 score = %d; the earlier generation's row leaked in", r.Score)
		}
	}
}

// lateDeleteStore runs a hook when a delete of rows is under way, before the
// database carries it out.
type lateDeleteStore struct {
	*storetest.Store
	beforeDelete func()
}

func (s *lateDeleteStore) DeleteIMDbRatingGenerations(ctx context.Context, userID primitive.ObjectID, generations []primitive.ObjectID) (int, error) {
	if hook := s.beforeDelete; hook != nil {
		s.beforeDelete = nil
		hook()
	}
	return s.Store.DeleteIMDbRatingGenerations(ctx, userID, generations)
}

// The daily sync's cleanup names the generations it read under its claim. If
// the delete is carried out late, after a newer link wrote rows, those rows
// stay.
func TestSyncDeletesOnlyTheEarlierGenerationsItRead(t *testing.T) {
	f := newFixture(t, standardRead())
	f.link.Generation = primitive.NewObjectID()
	if err := f.store.LinkIMDbRatings(context.Background(), f.user.ID, f.link); err != nil {
		t.Fatal(err)
	}
	f.store.AddRating(&models.IMDbRating{UserID: f.user.ID, Generation: primitive.NewObjectID(), IMDbID: "tt0000001", MediaType: models.MediaTypeMovie, Score: 2})
	f.store.AddRating(&models.IMDbRating{UserID: f.user.ID, IMDbID: "tt0000099", MediaType: models.MediaTypeMovie, Score: 3})
	newer := primitive.NewObjectID()
	store := &lateDeleteStore{Store: f.store, beforeDelete: func() {
		f.store.AddRating(&models.IMDbRating{UserID: f.user.ID, Generation: newer, IMDbID: "tt0000005", MediaType: models.MediaTypeMovie, Score: 6})
	}}
	f.syncer = New(store, f.reader, f.resolver, WithClock(f.clock.now))

	res := f.run(ModeSync, now)

	if res.StaleRemoved != 2 {
		t.Errorf("stale removed = %d, want 2: the earlier generation and the rows without one", res.StaleRemoved)
	}
	var kept int
	for _, r := range f.store.Ratings(f.user.ID) {
		if r.Generation == newer {
			kept++
		} else if r.Generation != f.link.Generation {
			t.Errorf("row %s of generation %s was not deleted", r.IMDbID, r.Generation.Hex())
		}
	}
	if kept != 1 {
		t.Errorf("%d rows of the newer generation kept, want 1", kept)
	}
}

func TestSyncStopsWhenTheLeaseIsOver(t *testing.T) {
	f := newFixture(t, standardRead())
	f.clock.set(now.Add(Lease))
	read := f.syncer.Read(context.Background(), urID)
	writes := f.store.Writes
	res := f.syncer.Sync(context.Background(), Request{UserID: f.user.ID, Link: f.link, Mode: ModeSync, Read: read, At: now})
	if !res.LeaseExpired || f.store.Writes != writes || res.State.LastError != models.RatingsErrOutOfTime {
		t.Errorf("after the lease: %+v, %d writes", res, f.store.Writes-writes)
	}
}

func TestSyncLookupBudgetLeavesTimeToWrite(t *testing.T) {
	f := newFixture(t, standardRead())
	f.clock.set(now.Add(20 * time.Second))
	read := f.syncer.Read(context.Background(), urID)
	f.syncer.Sync(context.Background(), Request{UserID: f.user.ID, Link: f.link, Mode: ModeLink, Read: read, At: now, LookupBudget: time.Minute})
	if want := Lease - 20*time.Second - WriteReserve; len(f.resolver.budgets) != 1 || f.resolver.budgets[0] != want {
		t.Errorf("lookup budgets = %v, want [%v]", f.resolver.budgets, want)
	}

	// Past the reserve no lookup starts; the rows are stored pending.
	f2 := newFixture(t, standardRead())
	f2.clock.set(now.Add(Lease - WriteReserve))
	read = f2.syncer.Read(context.Background(), urID)
	res := f2.syncer.Sync(context.Background(), Request{UserID: f2.user.ID, Link: f2.link, Mode: ModeLink, Read: read, At: now})
	if len(f2.resolver.asked) != 0 || res.Inserted != 4 || res.State.Pending != 4 {
		t.Errorf("past the reserve: asked %v, %+v", f2.resolver.asked, res.State)
	}
}

func TestSyncDryRunWritesNothing(t *testing.T) {
	f := newFixture(t, standardRead())
	writes := f.store.Writes
	f.clock.set(now)
	read := f.syncer.Read(context.Background(), urID)
	res := f.syncer.Sync(context.Background(), Request{UserID: f.user.ID, Link: f.link, Mode: ModeSync, Read: read, At: now, DryRun: true})
	if f.store.Writes != writes || len(f.rows()) != 0 {
		t.Fatalf("a dry run wrote %d times", f.store.Writes-writes)
	}
	if res.Inserted != 4 || res.State.Stored != 4 || res.State.Matched != 2 || res.State.Unmatched != 1 || res.State.Pending != 1 {
		t.Errorf("dry run counts: inserted %d, state %+v", res.Inserted, res.State)
	}
}

func TestSyncStopsAtTheFirstFailedWrite(t *testing.T) {
	f := newFixture(t, standardRead())
	f.run(ModeLink, now)
	f.syncer.reader = readOf(entry{"tt0000001", "movie", 3})
	f.store.Fail["UpdateIMDbRatingScores"] = errors.New("write failed")
	res := f.run(ModeSync, now.Add(24*time.Hour))
	if res.Err == nil || res.MarkedMissing != 0 || res.Removed != 0 {
		t.Fatalf("after a failed write: %+v", res)
	}
	for id, r := range f.rows() {
		if r.MissingSince != nil {
			t.Errorf("%s was marked after a failed write", id)
		}
	}
	if res.State.LastStatus != models.IMDbStatusPartial || res.State.LastError != models.RatingsErrNotApplied || res.State.LastSyncedAt != nil {
		t.Errorf("state = %+v", res.State)
	}
}

func TestSyncWithoutAResolverLeavesTitlesPending(t *testing.T) {
	f := newFixture(t, standardRead())
	f.syncer = New(f.store, f.reader, nil, WithClock(f.clock.now))
	res := f.run(ModeLink, now)
	if res.Err != nil || res.State.Pending != 4 || res.State.LastError != models.RatingsErrLookupsPending {
		t.Errorf("without TMDb: %+v", res.State)
	}
}
