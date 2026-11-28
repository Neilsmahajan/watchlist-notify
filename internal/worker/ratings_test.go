package worker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/neilsmahajan/watchlist-notify/internal/availability"
	"github.com/neilsmahajan/watchlist-notify/internal/imdbsync"
	"github.com/neilsmahajan/watchlist-notify/internal/models"
	"github.com/neilsmahajan/watchlist-notify/internal/providers/imdb"
	"github.com/neilsmahajan/watchlist-notify/internal/ratingsync"
	"github.com/neilsmahajan/watchlist-notify/internal/storetest"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

// fakeRatings serves IMDb ratings by user ID: every title is a movie the
// user scored 8.
type fakeRatings struct {
	ratings map[string][]string
	errs    map[string]error
	read    []string
	onRead  func(imdbUserID string)
}

func (f *fakeRatings) FetchRatedTitles(_ context.Context, userID string) (imdb.List, error) {
	f.read = append(f.read, userID)
	if f.onRead != nil {
		f.onRead(userID)
	}
	if err := f.errs[userID]; err != nil {
		return imdb.List{}, err
	}
	ids := f.ratings[userID]
	list := imdb.List{SourceID: userID, Total: len(ids), Complete: true}
	for _, id := range ids {
		list.Entries = append(list.Entries, imdb.Entry{IMDbID: id, TypeID: "movie"})
	}
	return list, nil
}

func (f *fakeRatings) FetchUserRatings(_ context.Context, _ string, ids []string) (map[string]imdb.UserRating, error) {
	out := map[string]imdb.UserRating{}
	for _, id := range ids {
		out[id] = imdb.UserRating{Score: 8, RatedAt: time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)}
	}
	return out, nil
}

type ratingsWorld struct {
	t         *testing.T
	store     *storetest.Store
	imdb      *fakeRatings
	baselines *fakeBaselines
	now       time.Time
	logs      bytes.Buffer
	pauses    int
	task      *RatingsTask
}

func newRatingsWorld(t *testing.T) *ratingsWorld {
	w := &ratingsWorld{
		t:         t,
		store:     storetest.New(),
		imdb:      &fakeRatings{ratings: map[string][]string{}, errs: map[string]error{}},
		baselines: &fakeBaselines{},
		now:       time.Date(2026, 3, 10, 6, 0, 0, 0, time.UTC),
	}
	clock := func() time.Time { return w.now }
	w.task = &RatingsTask{
		Store:         w.store,
		Syncer:        ratingsync.New(w.store, w.imdb, imdbsync.New(w.store, finder{}, imdbsync.WithClock(clock)), ratingsync.WithClock(clock)),
		Baselines:     w.baselines,
		DefaultRegion: "US",
		Logger:        slog.New(slog.NewJSONHandler(&w.logs, nil)),
		Now:           clock,
		Sleep:         func(context.Context, time.Duration) { w.pauses++ },
	}
	return w
}

// link adds a user whose ratings were linked a month ago and last read `ago`
// before now (never, when zero).
func (w *ratingsWorld) link(email, region, urID string, ago time.Duration, ids ...string) primitive.ObjectID {
	user := &models.User{Email: email, Region: region, IMDbRatings: &models.IMDbRatingsLink{
		IMDbUserID: urID, LinkedAt: w.now.Add(-30 * 24 * time.Hour),
	}}
	if ago > 0 {
		at := w.now.Add(-ago)
		user.IMDbRatingsAttemptAt = &at
	}
	w.imdb.ratings[urID] = ids
	return w.store.AddUser(user).ID
}

func (w *ratingsWorld) run() error { return w.task.Run(context.Background()) }

func TestRatingsTaskReadsDueUsersOnceADay(t *testing.T) {
	w := newRatingsWorld(t)
	alice := w.link("alice@example.com", "US", "ur0000001", 0, "tt0000603", "tt0000604", "tt0009001")
	bob := w.link("bob@example.com", "GB", "ur0000002", 30*time.Hour, "tt0000605")
	carol := w.link("carol@example.com", "US", "ur0000003", 10*time.Hour, "tt0000606")
	w.store.AddUser(&models.User{Email: "dave@example.com"}) // not linked

	if err := w.run(); err != nil {
		t.Fatal(err)
	}
	if want := []string{"ur0000001", "ur0000002"}; !reflect.DeepEqual(w.imdb.read, want) {
		t.Errorf("read %v, want %v (never-read first; carol was read 10 h ago)", w.imdb.read, want)
	}
	if w.pauses != 1 {
		t.Errorf("paused %d times between two users, want 1", w.pauses)
	}
	rows := w.store.Ratings(alice)
	if len(rows) != 3 || rows[0].Score != 8 || rows[0].TMDbID != 603 || rows[2].TMDbID != 0 || rows[2].UnmatchedAt == nil {
		t.Errorf("alice's rows = %+v", rows)
	}
	link := w.store.User(alice).IMDbRatings
	if link.LastStatus != models.IMDbStatusOK || link.Stored != 3 || link.Matched != 2 || link.Unmatched != 1 || link.LastSyncedAt == nil {
		t.Errorf("alice's status = %+v", link)
	}
	if at := w.store.User(bob).IMDbRatingsAttemptAt; at == nil || !at.Equal(w.now) {
		t.Errorf("bob's read was not claimed: %v", at)
	}
	if len(w.store.Ratings(carol)) != 0 {
		t.Error("carol was read again within the day")
	}
	if got := w.baselines.regions; !reflect.DeepEqual(got, map[string][]string{"US": {"movie:603", "movie:604"}, "GB": {"movie:605"}}) {
		t.Errorf("baselines = %v; want newly matched titles per region", got)
	}
	if strings.Contains(w.logs.String(), "ur000000") || strings.Contains(w.logs.String(), "example.com") {
		t.Error("the log names an IMDb user or an email address")
	}

	// A second run the same day reads nobody.
	w.imdb.read = nil
	w.now = w.now.Add(time.Hour)
	if err := w.run(); err != nil {
		t.Fatal(err)
	}
	if len(w.imdb.read) != 0 {
		t.Errorf("a second run read %v", w.imdb.read)
	}
}

func TestRatingsTaskClaimIsTheGate(t *testing.T) {
	w := newRatingsWorld(t)
	alice := w.link("alice@example.com", "US", "ur0000001", 0, "tt0000603")
	// Another run (or the user relinking) claims the read after the listing.
	w.task.Store = &claimFirst{Store: w.store, userID: alice, at: w.now}
	if err := w.run(); err != nil {
		t.Fatal(err)
	}
	if len(w.imdb.read) != 0 || len(w.store.Ratings(alice)) != 0 {
		t.Errorf("read %v although the claim was lost", w.imdb.read)
	}
}

// claimFirst claims a user's read just before the task tries to.
type claimFirst struct {
	*storetest.Store
	userID primitive.ObjectID
	at     time.Time
}

func (c *claimFirst) ClaimIMDbRatingsAttempt(ctx context.Context, userID primitive.ObjectID, now time.Time, minGap time.Duration) (bool, error) {
	if userID == c.userID {
		_, _ = c.Store.ClaimIMDbRatingsAttempt(ctx, userID, c.at, minGap)
	}
	return c.Store.ClaimIMDbRatingsAttempt(ctx, userID, now, minGap)
}

func TestRatingsTaskStopsStartingUsersAtTheBudget(t *testing.T) {
	w := newRatingsWorld(t)
	w.link("alice@example.com", "US", "ur0000001", 72*time.Hour, "tt0000603")
	bob := w.link("bob@example.com", "US", "ur0000002", 48*time.Hour, "tt0000604")
	w.imdb.onRead = func(string) { w.now = w.now.Add(ratingsTaskBudget) }
	if err := w.run(); err != nil {
		t.Fatal(err)
	}
	if len(w.imdb.read) != 1 {
		t.Errorf("read %v, want only the longest-waiting user", w.imdb.read)
	}
	if at := w.store.User(bob).IMDbRatingsAttemptAt; at == nil || !at.Equal(w.now.Add(-ratingsTaskBudget-48*time.Hour)) {
		t.Errorf("a deferred user was claimed: %v", at)
	}
	if !strings.Contains(w.logs.String(), `"deferred":1`) {
		t.Errorf("summary does not count the deferred user: %s", w.logs.String())
	}
}

func TestRatingsTaskDryRunWritesNothing(t *testing.T) {
	w := newRatingsWorld(t)
	alice := w.link("alice@example.com", "US", "ur0000001", 0, "tt0000603", "tt0000604")
	before := *w.store.User(alice).IMDbRatings
	writes := w.store.Writes
	w.task.DryRun = true
	if err := w.run(); err != nil {
		t.Fatal(err)
	}
	if w.store.Writes != writes || len(w.store.Ratings(alice)) != 0 {
		t.Errorf("a dry run wrote %d times", w.store.Writes-writes)
	}
	u := w.store.User(alice)
	if u.IMDbRatingsAttemptAt != nil || !reflect.DeepEqual(*u.IMDbRatings, before) {
		t.Errorf("a dry run changed the user: %+v", u)
	}
	if len(w.baselines.regions) != 0 {
		t.Error("a dry run stored baselines")
	}
	if !strings.Contains(w.logs.String(), `"inserted":2`) {
		t.Errorf("the dry run does not say what it would insert: %s", w.logs.String())
	}
}

func TestRatingsTaskDropsTheStatusOfALinkThatChanged(t *testing.T) {
	w := newRatingsWorld(t)
	alice := w.link("alice@example.com", "US", "ur0000001", 0, "tt0000603")
	w.imdb.onRead = func(string) {
		// The user unlinks between the listing and the writes (in real life
		// before the claim, since the lockout refuses it after).
		if ok, _ := w.store.UnlinkIMDbRatings(context.Background(), alice, w.now.Add(time.Hour), 0); !ok {
			t.Fatal("unlink")
		}
	}
	if err := w.run(); err != nil {
		t.Fatal(err)
	}
	if u := w.store.User(alice); u.IMDbRatings != nil || len(w.store.Ratings(alice)) != 0 {
		t.Errorf("after an unlink: link %+v, rows %d", u.IMDbRatings, len(w.store.Ratings(alice)))
	}
}

func TestRatingsTaskFailsOnlyWhenNobodyCouldBeRead(t *testing.T) {
	w := newRatingsWorld(t)
	w.link("alice@example.com", "US", "ur0000001", 0, "tt0000603")
	w.link("bob@example.com", "US", "ur0000002", 0, "tt0000604")
	w.imdb.errs["ur0000001"] = errors.New("imdb: status 503")
	if err := w.run(); err != nil {
		t.Errorf("one failure failed the task: %v", err)
	}

	w = newRatingsWorld(t)
	alice := w.link("alice@example.com", "US", "ur0000001", 0, "tt0000603")
	w.imdb.errs["ur0000001"] = errors.New("imdb: status 503")
	if err := w.run(); err == nil {
		t.Error("the task succeeded although nobody could be read")
	}
	if link := w.store.User(alice).IMDbRatings; link.LastStatus != models.IMDbStatusFailed || link.LastError != models.RatingsErrUnreachable {
		t.Errorf("status = %+v", link)
	}

	w = newRatingsWorld(t)
	private := w.link("alice@example.com", "US", "ur0000001", 0, "tt0000603")
	w.imdb.errs["ur0000001"] = imdb.ErrNotFound
	if err := w.run(); err != nil {
		t.Errorf("private ratings failed the task: %v", err)
	}
	if link := w.store.User(private).IMDbRatings; link.LastStatus != models.IMDbStatusNotFound || link.LastError != models.RatingsErrNotPublic {
		t.Errorf("status = %+v", link)
	}
}

func TestRefreshTaskAlsoRefreshesRatedTitles(t *testing.T) {
	store := refreshStore()
	user := store.AddUser(&models.User{Email: "rater@example.com", Region: "US"})
	for _, r := range []*models.IMDbRating{
		{UserID: user.ID, IMDbID: "tt1", MediaType: models.MediaTypeMovie, TMDbID: 603},                 // also on a watchlist
		{UserID: user.ID, IMDbID: "tt2", MediaType: models.MediaTypeMovie, TMDbID: 700},                 // rated only
		{UserID: user.ID, IMDbID: "tt3", MediaType: models.MediaTypeMovie},                              // unmatched
		{UserID: primitive.NewObjectID(), IMDbID: "tt2", MediaType: models.MediaTypeMovie, TMDbID: 700}, // rated twice
	} {
		store.AddRating(r)
	}
	refresher := &recordingRefresher{}
	task := &RefreshTask{Store: store, Refresher: refresher, Rated: store, DefaultRegion: "US"}
	if err := task.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := [][]models.TitleRef{
		{{MediaType: "movie", TMDbID: 603}, {MediaType: "tv", TMDbID: 1399}},
		{{MediaType: "movie", TMDbID: 700}},
	}
	if !reflect.DeepEqual(refresher.calls, want) {
		t.Errorf("refreshed %v, want the watchlist first, then rated titles on no watchlist", refresher.calls)
	}

	// A failure of the rated part never fails the task.
	store.Fail["DistinctRatedTitles"] = errors.New("down")
	if err := task.Run(context.Background()); err != nil {
		t.Errorf("a failed rated listing failed the task: %v", err)
	}
}

// The rated refresh may not get through every title in its budget. It takes
// them stalest first, so the ones it misses are first in line the next day,
// instead of the same tail missing out every day.
func TestRefreshTaskRefreshesRatedTitlesStalestFirst(t *testing.T) {
	store := refreshStore()
	now := time.Now().UTC()
	// Users are in the US and Great Britain: a title was last checked when
	// its older region was.
	checked := func(usDaysAgo, gbDaysAgo int) map[string]models.RegionSnapshot {
		return map[string]models.RegionSnapshot{
			"US": {FetchedAt: now.AddDate(0, 0, -usDaysAgo)},
			"GB": {FetchedAt: now.AddDate(0, 0, -gbDaysAgo)},
		}
	}
	notFound := now.AddDate(0, 0, -5)
	for key, title := range map[string]*models.Title{
		"movie:701": {Providers: checked(1, 3)},
		"movie:703": {Providers: checked(1, 1)},
		"movie:704": {NotFoundAt: &notFound},
		"movie:705": {Providers: checked(2, 1)},
		"movie:706": {Providers: map[string]models.RegionSnapshot{"US": {FetchedAt: now}}}, // never checked in GB
		// movie:702 is not stored: never checked.
	} {
		title.ID = key
		store.PutTitle(title)
	}
	rater := primitive.NewObjectID()
	for _, id := range []int{701, 702, 703, 704, 705, 706} {
		store.AddRating(&models.IMDbRating{UserID: rater, IMDbID: fmt.Sprintf("tt%07d", id), MediaType: models.MediaTypeMovie, TMDbID: id})
	}
	refresher := &recordingRefresher{}
	task := &RefreshTask{Store: store, Refresher: refresher, Rated: store, DefaultRegion: "US"}
	if err := task.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	if len(refresher.calls) != 2 {
		t.Fatalf("%d refresh calls, want the watchlist's and the rated titles'", len(refresher.calls))
	}
	var got []int
	for _, ref := range refresher.calls[1] {
		got = append(got, ref.TMDbID)
	}
	if want := []int{702, 706, 704, 701, 705, 703}; !reflect.DeepEqual(got, want) {
		t.Errorf("rated titles refreshed in the order %v, want %v (never checked, then oldest first)", got, want)
	}

	// If the stored titles cannot be read, the run still refreshes them.
	store.Fail["GetTitles"] = errors.New("down")
	refresher.calls = nil
	if err := task.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(refresher.calls) != 2 || len(refresher.calls[1]) != 6 {
		t.Errorf("calls without the stored titles = %v; want all six rated titles", refresher.calls)
	}
}

func TestLastCheckedTakesTheOldestRegion(t *testing.T) {
	at := time.Date(2026, 3, 10, 6, 0, 0, 0, time.UTC)
	title := &models.Title{Providers: map[string]models.RegionSnapshot{
		"US": {FetchedAt: at},
		"GB": {FetchedAt: at.Add(-time.Hour)},
	}}
	for _, tc := range []struct {
		regions []string
		want    time.Time
	}{
		{[]string{"US"}, at},
		{[]string{"US", "GB"}, at.Add(-time.Hour)},
		{[]string{"US", "CA"}, time.Time{}}, // never checked in Canada
	} {
		if got := lastChecked(title, tc.regions); !got.Equal(tc.want) {
			t.Errorf("lastChecked(%v) = %v, want %v", tc.regions, got, tc.want)
		}
	}
	if got := lastChecked(nil, []string{"US"}); !got.IsZero() {
		t.Errorf("lastChecked(nil) = %v, want zero", got)
	}
}

func TestRefreshTaskBoundsTheRatedRefresh(t *testing.T) {
	store := refreshStore()
	store.AddRating(&models.IMDbRating{UserID: primitive.NewObjectID(), IMDbID: "tt2", MediaType: models.MediaTypeMovie, TMDbID: 700})
	refresher := &recordingRefresher{}
	task := &RefreshTask{Store: store, Refresher: refresher, Rated: store, DefaultRegion: "US", RatedBudget: time.Minute}
	if err := task.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(refresher.deadlines) != 2 || refresher.deadlines[0] || !refresher.deadlines[1] {
		t.Errorf("deadlines = %v; want none on the watchlist refresh and one on the rated refresh", refresher.deadlines)
	}
}

type recordingRefresher struct {
	calls     [][]models.TitleRef
	deadlines []bool
}

func (r *recordingRefresher) RefreshAll(ctx context.Context, refs []models.TitleRef, _ []string) (availability.Summary, error) {
	r.calls = append(r.calls, refs)
	_, has := ctx.Deadline()
	r.deadlines = append(r.deadlines, has)
	return availability.Summary{Titles: len(refs), Refreshed: len(refs)}, nil
}

// deadlineStore records the deadline of each listing and claim.
type deadlineStore struct {
	*storetest.Store
	list, claim []time.Duration // time left at the call; -1 for none
}

func timeLeft(ctx context.Context) time.Duration {
	if deadline, ok := ctx.Deadline(); ok {
		return time.Until(deadline)
	}
	return -1
}

func (s *deadlineStore) ListIMDbRatingsLinkedUsers(ctx context.Context, attemptedBefore time.Time) ([]*models.User, error) {
	s.list = append(s.list, timeLeft(ctx))
	return s.Store.ListIMDbRatingsLinkedUsers(ctx, attemptedBefore)
}

func (s *deadlineStore) ClaimIMDbRatingsAttempt(ctx context.Context, userID primitive.ObjectID, now time.Time, minGap time.Duration) (bool, error) {
	s.claim = append(s.claim, timeLeft(ctx))
	return s.Store.ClaimIMDbRatingsAttempt(ctx, userID, now, minGap)
}

// A database that stops answering must not hold the job until Cloud Run
// kills it: the listing and every claim have their own deadline, and the
// whole task one of ratingsWorstCase, even under a context without one.
func TestRatingsTaskBoundsItsDatabaseCalls(t *testing.T) {
	w := newRatingsWorld(t)
	w.link("alice@example.com", "US", "ur0000001", 0, "tt0000603")
	w.link("bob@example.com", "US", "ur0000002", 0, "tt0000604")
	store := &deadlineStore{Store: w.store}
	w.task.Store = store
	var paused []time.Duration
	w.task.Sleep = func(ctx context.Context, _ time.Duration) { paused = append(paused, timeLeft(ctx)) }

	if err := w.task.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	within := func(what string, got []time.Duration, want time.Duration, calls int) {
		t.Helper()
		if len(got) != calls {
			t.Fatalf("%s: %d calls, want %d", what, len(got), calls)
		}
		for _, left := range got {
			if left <= 0 || left > want {
				t.Errorf("%s ran with %v left; want a deadline of at most %v", what, left, want)
			}
		}
	}
	within("listing", store.list, ratingsListTimeout, 1)
	within("claim", store.claim, ratingsClaimTimeout, 2)
	within("the task", paused, ratingsWorstCase, 1)
	if paused[0] < ratingsWorstCase-time.Minute {
		t.Errorf("the task had %v left at the pause; want about %v", paused[0], ratingsWorstCase)
	}
}

// A hung listing fails the task once its deadline passes, instead of
// waiting for the job's.
func TestRatingsTaskFailsWhenTheListingHangs(t *testing.T) {
	w := newRatingsWorld(t)
	w.link("alice@example.com", "US", "ur0000001", 0, "tt0000603")
	w.store.Stall["ListIMDbRatingsLinkedUsers"] = true
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond) // stands in for ratingsListTimeout
	defer cancel()

	err := w.task.Run(ctx)

	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Run = %v; want the listing's deadline", err)
	}
	if len(w.imdb.read) != 0 {
		t.Error("read IMDb without a list of users")
	}
}
