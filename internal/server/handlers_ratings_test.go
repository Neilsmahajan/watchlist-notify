package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/neilsmahajan/watchlist-notify/internal/models"
	"github.com/neilsmahajan/watchlist-notify/internal/providers/imdb"
	"github.com/neilsmahajan/watchlist-notify/internal/storetest"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

// --- fakes and harness for the IMDb ratings endpoints ---

// fakeRating is one title a fake IMDb user rated.
type fakeRating struct {
	id     string
	typeID string
	score  int
}

// fakeRatingsReader is IMDb's ratings: it serves a user's rated titles and
// scores and counts the reads.
type fakeRatingsReader struct {
	mu       sync.Mutex
	titles   map[string]imdb.List
	scores   map[string]map[string]imdb.UserRating
	listErr  map[string]error
	scoreErr map[string]error
	reads    int
}

func newFakeRatingsReader() *fakeRatingsReader {
	return &fakeRatingsReader{
		titles:   map[string]imdb.List{},
		scores:   map[string]map[string]imdb.UserRating{},
		listErr:  map[string]error{},
		scoreErr: map[string]error{},
	}
}

func (f *fakeRatingsReader) FetchRatedTitles(_ context.Context, userID string) (imdb.List, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	list, ok := f.titles[userID]
	if err := f.listErr[userID]; err != nil {
		return list, err
	}
	if !ok {
		return imdb.List{SourceID: userID}, imdb.ErrNotFound
	}
	return list, nil
}

func (f *fakeRatingsReader) FetchUserRatings(_ context.Context, userID string, ids []string) (map[string]imdb.UserRating, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.scoreErr[userID]; err != nil {
		return nil, err // the first batch failed
	}
	out := map[string]imdb.UserRating{}
	for _, id := range ids {
		if r, ok := f.scores[userID][id]; ok {
			out[id] = r
		}
	}
	return out, nil
}

// put makes the user's ratings public: a complete read of these titles.
func (f *fakeRatingsReader) put(userID string, ratings ...fakeRating) {
	f.mu.Lock()
	defer f.mu.Unlock()
	list := imdb.List{SourceID: userID, Total: len(ratings), Complete: true}
	scores := map[string]imdb.UserRating{}
	for i, r := range ratings {
		list.Entries = append(list.Entries, imdb.Entry{IMDbID: r.id, Title: "IMDb's title", TypeID: r.typeID})
		scores[r.id] = imdb.UserRating{Score: r.score, RatedAt: base.AddDate(0, 0, -i)}
	}
	f.titles[userID], f.scores[userID] = list, scores
}

func (f *fakeRatingsReader) readCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

const (
	testRater  = "ur12345678"
	otherRater = "ur87654321"
)

// ratingsHarness is the sync harness with IMDb ratings and their routes.
type ratingsHarness struct {
	*syncHarness
	reader *fakeRatingsReader
}

func newRatingsHarness(t *testing.T) *ratingsHarness {
	t.Helper()
	h := &ratingsHarness{syncHarness: newSyncHarness(t), reader: newFakeRatingsReader()}
	h.route()
	return h
}

// route gives the server the ratings reader and serves the ratings
// endpoints, after build replaced the server.
func (h *ratingsHarness) route() {
	h.server.imdbRatings = h.reader
	r := gin.New()
	api := r.Group("/api", func(c *gin.Context) { c.Set("user_email", viewerEmail) })
	api.GET("/me", h.server.meHandler)
	api.PUT("/me/imdb/ratings", h.server.linkIMDbRatingsHandler)
	api.DELETE("/me/imdb/ratings", h.server.unlinkIMDbRatingsHandler)
	api.GET("/ratings", h.server.listRatingsHandler)
	api.GET("/watchlist", h.server.listWatchlistItemsHandler)
	h.router = r
}

func (h *ratingsHarness) linkRatings(source string) *httptest.ResponseRecorder {
	h.t.Helper()
	body, _ := json.Marshal(map[string]string{"source": source})
	return h.request(http.MethodPut, "/api/me/imdb/ratings", string(body))
}

// rewindRatings moves the user's last ratings read into the past.
func (h *ratingsHarness) rewindRatings(d time.Duration) {
	user := h.store.User(h.user.ID)
	if user.IMDbRatingsAttemptAt != nil {
		at := user.IMDbRatingsAttemptAt.Add(-d)
		user.IMDbRatingsAttemptAt = &at
	}
	h.store.AddUser(user)
}

// rows returns the user's stored ratings by IMDb ID.
func (h *ratingsHarness) rows() map[string]*models.IMDbRating {
	out := map[string]*models.IMDbRating{}
	for _, r := range h.store.Ratings(h.user.ID) {
		out[r.IMDbID] = r
	}
	return out
}

func (h *ratingsHarness) storedLink() *models.IMDbRatingsLink {
	return h.store.User(h.user.ID).IMDbRatings
}

// --- PUT /api/me/imdb/ratings ---

func TestLinkIMDbRatingsStoresTheRatings(t *testing.T) {
	h := newRatingsHarness(t)
	h.reader.put(testRater,
		fakeRating{ttID(603), "movie", 9},
		fakeRating{ttID(1399), "tvSeries", 10},
		fakeRating{ttID(42), "tvEpisode", 6},
		fakeRating{unknownTitle, "movie", 5},
	)

	body := h.json(h.linkRatings(testRater), http.StatusOK)

	result := body["result"].(map[string]any)
	want := map[string]any{
		"total": 4.0, "skipped": 1.0, "stored": 3.0, "matched": 2.0,
		"unmatched": 1.0, "pending": 0.0, "complete": true,
	}
	if !reflect.DeepEqual(result, want) {
		t.Errorf("result = %v, want %v", result, want)
	}
	link := body["imdb_ratings"].(map[string]any)
	if link["imdb_user_id"] != testRater || link["last_status"] != models.IMDbStatusOK {
		t.Errorf("imdb_ratings = %v; want linked to %s with status ok", link, testRater)
	}

	rows := h.rows()
	if len(rows) != 3 {
		t.Fatalf("stored %d rows, want 3 (the episode is skipped): %v", len(rows), rows)
	}
	if r := rows[ttID(603)]; r.Score != 9 || r.TMDbID != 603 || r.RatedAt.IsZero() {
		t.Errorf("row %s = %+v; want score 9, matched to 603, with its date", ttID(603), r)
	}
	if r := rows[unknownTitle]; r.UnmatchedAt == nil || r.TMDbID != 0 {
		t.Errorf("row %s = %+v; want it unmatched", unknownTitle, r)
	}
	if stored := h.storedLink(); stored == nil || stored.IMDbUserID != testRater || stored.Matched != 2 {
		t.Errorf("stored link = %+v", stored)
	}
	if items := h.store.Items(h.user.ID); len(items) != 0 {
		t.Errorf("the watchlist got %d items; ratings must never touch it", len(items))
	}
	if n := h.reader.readCount(); n != 1 {
		t.Errorf("IMDb read %d times, want 1", n)
	}

	// GET /api/me shows the link, and not the time of the last read.
	me := h.json(h.request(http.MethodGet, "/api/me", ""), http.StatusOK)
	if got, ok := me["imdb_ratings"].(map[string]any); !ok || got["imdb_user_id"] != testRater || got["matched"] != 2.0 {
		t.Errorf("GET /api/me imdb_ratings = %v", me["imdb_ratings"])
	}
	if _, ok := me["imdb_ratings_attempt_at"]; ok {
		t.Error("GET /api/me exposes imdb_ratings_attempt_at")
	}
}

func TestLinkIMDbRatingsAcceptsAURL(t *testing.T) {
	h := newRatingsHarness(t)
	h.reader.put(testRater, fakeRating{ttID(603), "movie", 9})

	body := h.json(h.linkRatings("https://www.imdb.com/user/"+testRater+"/ratings/?ref_=nv_usr_rt_4"), http.StatusOK)

	if link := body["imdb_ratings"].(map[string]any); link["imdb_user_id"] != testRater {
		t.Errorf("imdb_user_id = %v, want %s", link["imdb_user_id"], testRater)
	}
}

func TestLinkIMDbRatingsRefusals(t *testing.T) {
	tests := []struct {
		name   string
		source string
		setup  func(*ratingsHarness)
		status int
	}{
		{name: "not an IMDb user", source: "ls042518938", status: http.StatusBadRequest},
		{name: "empty", source: "", status: http.StatusBadRequest},
		{name: "private ratings", source: testRater, status: http.StatusNotFound},
		{
			name: "private scores", source: testRater, status: http.StatusNotFound,
			setup: func(h *ratingsHarness) {
				h.reader.put(testRater, fakeRating{ttID(603), "movie", 9})
				h.reader.scoreErr[testRater] = imdb.ErrNotFound
			},
		},
		{
			name: "too many ratings", source: testRater, status: http.StatusBadRequest,
			setup: func(h *ratingsHarness) { h.reader.listErr[testRater] = imdb.ErrTooLarge },
		},
		{
			name: "IMDb unreachable", source: testRater, status: http.StatusBadGateway,
			setup: func(h *ratingsHarness) { h.reader.listErr[testRater] = &imdb.APIError{StatusCode: 503} },
		},
		{
			name: "score query retired", source: testRater, status: http.StatusBadGateway,
			setup: func(h *ratingsHarness) {
				h.reader.put(testRater, fakeRating{ttID(603), "movie", 9})
				h.reader.scoreErr[testRater] = imdb.ErrScoreQueryOutdated
			},
		},
		{
			name: "no ratings reader", source: testRater, status: http.StatusServiceUnavailable,
			setup: func(h *ratingsHarness) { h.reader.put(testRater); h.server.imdbRatings = nil },
		},
		{
			name: "no TMDb", source: testRater, status: http.StatusServiceUnavailable,
			setup: func(h *ratingsHarness) { h.reader.put(testRater); h.build(nil); h.route() },
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newRatingsHarness(t)
			if tc.setup != nil {
				tc.setup(h)
			}

			h.json(h.linkRatings(tc.source), tc.status)

			if link := h.storedLink(); link != nil {
				t.Errorf("link stored: %+v", link)
			}
			if rows := h.rows(); len(rows) != 0 {
				t.Errorf("stored %d rows, want none", len(rows))
			}
		})
	}
}

func TestLinkIMDbRatingsRefusesASecondReadWithinAMinute(t *testing.T) {
	h := newRatingsHarness(t)
	h.reader.put(testRater, fakeRating{ttID(603), "movie", 9})
	h.json(h.linkRatings(testRater), http.StatusOK)

	rec := h.linkRatings(testRater)

	h.json(rec, http.StatusTooManyRequests)
	if got := rec.Header().Get("Retry-After"); got != "60" {
		t.Errorf("Retry-After = %q, want 60", got)
	}
	if n := h.reader.readCount(); n != 1 {
		t.Errorf("IMDb read %d times, want 1", n)
	}

	h.rewindRatings(time.Minute)
	h.json(h.linkRatings(testRater), http.StatusOK)
}

func TestLinkIMDbRatingsOfAnotherUserReplacesTheOldRatings(t *testing.T) {
	h := newRatingsHarness(t)
	h.reader.put(testRater, fakeRating{ttID(603), "movie", 9}, fakeRating{ttID(604), "movie", 8})
	h.reader.put(otherRater, fakeRating{ttID(605), "movie", 7})
	h.json(h.linkRatings(testRater), http.StatusOK)
	h.rewindRatings(time.Hour)

	h.json(h.linkRatings(otherRater), http.StatusOK)

	rows := h.rows()
	if len(rows) != 1 || rows[ttID(605)] == nil {
		t.Errorf("rows = %v; want only %s's", rows, otherRater)
	}
	if link := h.storedLink(); link.IMDbUserID != otherRater {
		t.Errorf("linked to %s, want %s", link.IMDbUserID, otherRater)
	}
}

// Linking the same IMDb user again starts a fresh link: strikes against rows
// that a read under the old link no longer had are cleared, and nothing is
// removed.
func TestLinkIMDbRatingsAgainClearsOldStrikesAndRemovesNothing(t *testing.T) {
	h := newRatingsHarness(t)
	h.reader.put(testRater, fakeRating{ttID(603), "movie", 9}, fakeRating{ttID(604), "movie", 8})
	h.json(h.linkRatings(testRater), http.StatusOK)
	h.rewindRatings(time.Hour)
	since := base.Add(-48 * time.Hour)
	h.store.EditRating(h.rows()[ttID(604)].ID, func(r *models.IMDbRating) { r.MissingSince = &since })
	h.reader.put(testRater, fakeRating{ttID(603), "movie", 9}) // 604 no longer rated

	h.json(h.linkRatings(testRater), http.StatusOK)

	rows := h.rows()
	if r := rows[ttID(604)]; r == nil || r.MissingSince != nil {
		t.Errorf("row %s = %+v; want it kept, without its strike", ttID(604), r)
	}
}

func TestLinkIMDbRatingsIsNotStoredWhenThePreviousRowsCannotBeCleared(t *testing.T) {
	for _, tc := range []struct{ name, source, method string }{
		{"same user, marks not cleared", testRater, "ClearIMDbRatingMissingMarks"},
		{"same user, link not stored", testRater, "LinkIMDbRatings"},
		// The earlier shelf must survive a replacement that fails.
		{"another user, link not stored", otherRater, "LinkIMDbRatings"},
		{"another user, link not read", otherRater, "GetIMDbRatingsLink"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newRatingsHarness(t)
			h.reader.put(testRater, fakeRating{ttID(603), "movie", 9})
			h.reader.put(otherRater, fakeRating{ttID(605), "movie", 7})
			h.json(h.linkRatings(testRater), http.StatusOK)
			before := h.storedLink()
			h.rewindRatings(time.Hour)
			h.store.Fail[tc.method] = errors.New("mongo: connection reset")

			h.json(h.linkRatings(tc.source), http.StatusInternalServerError)

			if link := h.storedLink(); link.IMDbUserID != testRater || !link.LinkedAt.Equal(before.LinkedAt) {
				t.Errorf("link = %+v; want the earlier one left in place", link)
			}
			if rows := h.rows(); len(rows) != 1 || rows[ttID(603)] == nil {
				t.Errorf("rows = %v; want the earlier ones", rows)
			}
			delete(h.store.Fail, tc.method)
			list := h.json(h.request(http.MethodGet, "/api/ratings", ""), http.StatusOK)
			if items := list["items"].([]any); len(items) != 1 || items[0].(map[string]any)["imdb_id"] != ttID(603) {
				t.Errorf("shelf = %v; want the earlier link's", items)
			}
		})
	}
}

// Replacing the link stores the new link before the earlier rows go. If they
// cannot be deleted then, they stay stored but never surface: they are not of
// the new link's generation (and the daily sync deletes them).
func TestLinkIMDbRatingsOfAnotherUserHidesRowsItCouldNotDelete(t *testing.T) {
	h := newRatingsHarness(t)
	h.reader.put(testRater, fakeRating{ttID(603), "movie", 9}, fakeRating{ttID(605), "movie", 2})
	h.reader.put(otherRater, fakeRating{ttID(605), "movie", 7})
	h.json(h.linkRatings(testRater), http.StatusOK)
	first := h.storedLink().Generation
	h.rewindRatings(time.Hour)
	h.store.Fail["DeleteIMDbRatingGenerations"] = errors.New("mongo: connection reset")

	body := h.json(h.linkRatings(otherRater), http.StatusOK)

	link := h.storedLink()
	if link.IMDbUserID != otherRater || link.Generation.IsZero() || link.Generation == first {
		t.Errorf("link = %+v; want %s under a new generation", link, otherRater)
	}
	if stored := body["result"].(map[string]any)["stored"]; stored != 1.0 {
		t.Errorf("result.stored = %v, want 1 (the earlier rows do not count)", stored)
	}
	if n := len(h.store.Ratings(h.user.ID)); n != 3 {
		t.Errorf("%d rows stored, want 3: the new one beside the two left behind", n)
	}
	delete(h.store.Fail, "DeleteIMDbRatingGenerations")
	list := h.json(h.request(http.MethodGet, "/api/ratings", ""), http.StatusOK)
	items := list["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["score"] != 7.0 {
		t.Errorf("shelf = %v; want only %s's rating of %s (7)", items, otherRater, ttID(605))
	}
}

// Linking the same IMDb user again keeps the generation, and with it the
// rows.
func TestLinkIMDbRatingsAgainKeepsTheGeneration(t *testing.T) {
	h := newRatingsHarness(t)
	h.reader.put(testRater, fakeRating{ttID(603), "movie", 9})
	h.json(h.linkRatings(testRater), http.StatusOK)
	first, row := h.storedLink().Generation, h.rows()[ttID(603)]
	h.rewindRatings(time.Hour)

	h.json(h.linkRatings(testRater), http.StatusOK)

	if gen := h.storedLink().Generation; gen != first || first.IsZero() {
		t.Errorf("generation %s, want %s kept", gen.Hex(), first.Hex())
	}
	if again := h.rows()[ttID(603)]; again == nil || again.ID != row.ID {
		t.Errorf("row = %+v; want the same row kept", again)
	}
}

// --- DELETE /api/me/imdb/ratings ---

func TestUnlinkIMDbRatingsDeletesTheRatings(t *testing.T) {
	h := newRatingsHarness(t)
	h.reader.put(testRater, fakeRating{ttID(603), "movie", 9}, fakeRating{ttID(604), "movie", 8})
	h.json(h.linkRatings(testRater), http.StatusOK)
	h.rewindRatings(time.Hour)

	if rec := h.request(http.MethodDelete, "/api/me/imdb/ratings", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204; body: %s", rec.Code, rec.Body)
	}

	if link := h.storedLink(); link != nil {
		t.Errorf("link = %+v, want none", link)
	}
	if rows := h.rows(); len(rows) != 0 {
		t.Errorf("%d rows left, want none", len(rows))
	}
	me := h.json(h.request(http.MethodGet, "/api/me", ""), http.StatusOK)
	if v, ok := me["imdb_ratings"]; ok && v != nil {
		t.Errorf("GET /api/me imdb_ratings = %v after unlinking", v)
	}

	// The unlink holds the lockout while it deletes: no link and no second
	// unlink for a minute.
	h.json(h.linkRatings(testRater), http.StatusTooManyRequests)
	h.json(h.request(http.MethodDelete, "/api/me/imdb/ratings", ""), http.StatusTooManyRequests)
	if n := h.reader.readCount(); n != 1 {
		t.Errorf("IMDb read %d times, want 1", n)
	}

	// After it, unlinking again succeeds and changes nothing, and linking
	// works again.
	h.rewindRatings(time.Minute)
	if rec := h.request(http.MethodDelete, "/api/me/imdb/ratings", ""); rec.Code != http.StatusNoContent {
		t.Errorf("second unlink: status = %d, want 204", rec.Code)
	}
	h.rewindRatings(time.Minute)
	h.json(h.linkRatings(testRater), http.StatusOK)
}

// deletingStore runs a hook when a delete of rows is under way, before the
// database carries it out: a delete that is slow, or that reaches the
// database late.
type deletingStore struct {
	*storetest.Store
	duringDelete func()
}

func (s *deletingStore) DeleteIMDbRatingGenerations(ctx context.Context, userID primitive.ObjectID, generations []primitive.ObjectID) (int, error) {
	if hook := s.duringDelete; hook != nil {
		s.duringDelete = nil
		hook()
	}
	return s.Store.DeleteIMDbRatingGenerations(ctx, userID, generations)
}

// A link request that arrives while an unlink deletes the ratings is refused:
// if it could claim, store its link and write rows, the delete would take its
// rows and leave the new link with an empty shelf.
func TestUnlinkIMDbRatingsRefusesALinkWhileItDeletes(t *testing.T) {
	h := newRatingsHarness(t)
	h.reader.put(testRater, fakeRating{ttID(603), "movie", 9})
	h.reader.put(otherRater, fakeRating{ttID(605), "movie", 7})
	h.json(h.linkRatings(testRater), http.StatusOK)
	h.rewindRatings(time.Hour)
	var during *httptest.ResponseRecorder
	h.server.db = &deletingStore{Store: h.store, duringDelete: func() {
		during = h.linkRatings(otherRater)
	}}

	if rec := h.request(http.MethodDelete, "/api/me/imdb/ratings", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("unlink: status = %d, want 204; body: %s", rec.Code, rec.Body)
	}

	if during == nil || during.Code != http.StatusTooManyRequests {
		t.Fatalf("link during the delete: %v; want 429", during)
	}
	if link, rows := h.storedLink(), h.rows(); link != nil || len(rows) != 0 {
		t.Errorf("after the unlink: link %+v, rows %v; want neither", link, rows)
	}
	if n := h.reader.readCount(); n != 1 {
		t.Errorf("IMDb read %d times, want 1 (the refused link reads nothing)", n)
	}
}

// A Go deadline does not stop a delete the database already has. If the
// unlink's delete is carried out late, after its lockout is over and the
// user linked again, it takes only what was there before: never the new
// link's rows.
func TestUnlinkIMDbRatingsDeletingLateLeavesARelinksRatings(t *testing.T) {
	h := newRatingsHarness(t)
	h.reader.put(testRater, fakeRating{ttID(603), "movie", 9})
	h.reader.put(otherRater, fakeRating{ttID(605), "movie", 7})
	h.json(h.linkRatings(testRater), http.StatusOK)
	h.rewindRatings(time.Hour)
	h.server.db = &deletingStore{Store: h.store, duringDelete: func() {
		h.rewindRatings(time.Minute) // the unlink's lockout is over
		h.json(h.linkRatings(otherRater), http.StatusOK)
	}}

	if rec := h.request(http.MethodDelete, "/api/me/imdb/ratings", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("unlink: status = %d, want 204; body: %s", rec.Code, rec.Body)
	}

	if link := h.storedLink(); link == nil || link.IMDbUserID != otherRater {
		t.Fatalf("link = %+v; want the relink to %s", link, otherRater)
	}
	rows := h.rows()
	if len(rows) != 1 || rows[ttID(605)] == nil {
		t.Errorf("rows = %v; want only the relink's %s", rows, ttID(605))
	}
}

// Likewise the cleanup after replacing a link names the replaced link's
// generation: carried out late, after yet another link, it leaves that
// newer link's rows.
func TestLinkIMDbRatingsCleaningUpLateLeavesANewerLinksRatings(t *testing.T) {
	const thirdRater = "ur11223344"
	h := newRatingsHarness(t)
	h.reader.put(testRater, fakeRating{ttID(603), "movie", 9})
	h.reader.put(otherRater, fakeRating{ttID(605), "movie", 7})
	h.reader.put(thirdRater, fakeRating{ttID(607), "movie", 6})
	h.json(h.linkRatings(testRater), http.StatusOK)
	h.rewindRatings(time.Hour)
	h.server.db = &deletingStore{Store: h.store, duringDelete: func() {
		h.rewindRatings(time.Minute) // the replacing link's lockout is over
		h.json(h.linkRatings(thirdRater), http.StatusOK)
	}}

	h.linkRatings(otherRater) // its own rows lose to the newer link either way

	if link := h.storedLink(); link == nil || link.IMDbUserID != thirdRater {
		t.Fatalf("link = %+v; want the newest link, to %s", link, thirdRater)
	}
	rows := h.rows()
	if len(rows) != 1 || rows[ttID(607)] == nil {
		t.Errorf("rows = %v; want only the newest link's %s", rows, ttID(607))
	}
	list := h.json(h.request(http.MethodGet, "/api/ratings", ""), http.StatusOK)
	if items := list["items"].([]any); len(items) != 1 || items[0].(map[string]any)["imdb_id"] != ttID(607) {
		t.Errorf("shelf = %v; want the newest link's", items)
	}
}

func TestUnlinkIMDbRatingsDeletesWellWithinItsLockout(t *testing.T) {
	if ratingsUnlinkDeleteTimeout >= imdbLinkMinGap/2 {
		t.Errorf("the unlink's delete may take %v of a %v lockout", ratingsUnlinkDeleteTimeout, imdbLinkMinGap)
	}
}

func TestUnlinkIMDbRatingsWaitsOutARead(t *testing.T) {
	h := newRatingsHarness(t)
	h.reader.put(testRater, fakeRating{ttID(603), "movie", 9})
	h.json(h.linkRatings(testRater), http.StatusOK)

	rec := h.request(http.MethodDelete, "/api/me/imdb/ratings", "")

	h.json(rec, http.StatusTooManyRequests)
	if rec.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	if h.storedLink() == nil || len(h.rows()) != 1 {
		t.Error("a refused unlink changed the link or the rows")
	}
}

func TestUnlinkIMDbRatingsThatCannotDeleteTheRowsCanBeRepeated(t *testing.T) {
	h := newRatingsHarness(t)
	h.reader.put(testRater, fakeRating{ttID(603), "movie", 9})
	h.json(h.linkRatings(testRater), http.StatusOK)
	h.rewindRatings(time.Hour)
	h.store.Fail["DeleteIMDbRatingGenerations"] = errors.New("mongo: connection reset")

	h.json(h.request(http.MethodDelete, "/api/me/imdb/ratings", ""), http.StatusInternalServerError)

	// Unlinked, so the rows are not shown although they are still stored.
	if h.storedLink() != nil {
		t.Error("still linked")
	}
	list := h.json(h.request(http.MethodGet, "/api/ratings", ""), http.StatusOK)
	if items := list["items"].([]any); len(items) != 0 {
		t.Errorf("GET /api/ratings listed %d rows of an unlinked user", len(items))
	}

	delete(h.store.Fail, "DeleteIMDbRatingGenerations")
	h.rewindRatings(time.Minute) // past the failed unlink's lockout
	if rec := h.request(http.MethodDelete, "/api/me/imdb/ratings", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("retry: status = %d, want 204", rec.Code)
	}
	if rows := h.rows(); len(rows) != 0 {
		t.Errorf("%d rows left after the retry", len(rows))
	}
}

// --- GET /api/ratings ---

// seedShelf links ratings directly in the store: The Matrix on Netflix (the
// viewer's), Game of Thrones on HBO Max (not theirs), Arrival on Hulu (theirs),
// one title TMDb does not know and one not matched yet. Neither plan is marked
// as having ads, so The Matrix and Arrival are ad-free.
func (h *ratingsHarness) seedShelf() {
	user := h.store.User(h.user.ID)
	user.Services = []models.ServiceSubscription{
		{Code: models.ServiceNetflix, Active: true},
		{Code: models.ServiceHulu, Active: true},
	}
	user.IMDbRatings = &models.IMDbRatingsLink{IMDbUserID: testRater, LinkedAt: base.AddDate(0, -1, 0)}
	h.store.AddUser(user)

	add := func(imdbID, mediaType string, tmdbID, score, daysAgo int) *models.IMDbRating {
		return h.store.AddRating(&models.IMDbRating{
			UserID: h.user.ID, IMDbID: imdbID, MediaType: mediaType, TMDbID: tmdbID, Score: score,
			RatedAt: base.AddDate(0, 0, -daysAgo), FirstSeenAt: base, UpdatedAt: base,
		})
	}
	add("tt0133093", models.MediaTypeMovie, 603, 9, 30)
	add("tt0944947", models.MediaTypeTV, 1399, 10, 300)
	add("tt2543164", models.MediaTypeMovie, 329865, 7, 3)
	unmatched := add(unknownTitle, models.MediaTypeMovie, 0, 8, 1)
	h.store.EditRating(unmatched.ID, func(r *models.IMDbRating) { at := base; r.UnmatchedAt = &at })
	add("tt0000002", models.MediaTypeMovie, 0, 6, 2) // pending

	put := func(key, name string, rating float64, offers ...models.ProviderOffer) {
		h.store.PutTitle(&models.Title{
			ID:            key,
			TitleMetadata: models.TitleMetadata{Title: name, Year: 2000, PosterPath: "/p.jpg", Rating: rating},
			Providers: map[string]models.RegionSnapshot{
				"US": {Link: "https://example.test/" + key, Offers: offers, FetchedAt: base},
			},
		})
	}
	put("movie:603", "The Matrix", 8.2, offer(8, "Netflix", models.AccessSubscription))
	put("tv:1399", "Game of Thrones", 8.4, offer(1899, "HBO Max", models.AccessSubscription))
	put("movie:329865", "Arrival", 7.6, offer(15, "Hulu", models.AccessSubscription))
}

// decodeAs is syncHarness.json for a subtest that shares a harness: it fails
// the subtest, not the parent.
func decodeAs(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int) map[string]any {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, wantStatus, rec.Body)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("response is not a JSON object: %v; body: %s", err, rec.Body)
	}
	return body
}

func ratedTitles(body map[string]any) []string {
	names := []string{}
	for _, raw := range body["items"].([]any) {
		names = append(names, raw.(map[string]any)["title"].(string))
	}
	return names
}

func TestListRatingsShowsTheShelf(t *testing.T) {
	h := newRatingsHarness(t)
	h.seedShelf()

	body := h.json(h.request(http.MethodGet, "/api/ratings", ""), http.StatusOK)

	if got, want := ratedTitles(body), []string{"Game of Thrones", "The Matrix", "Arrival"}; !reflect.DeepEqual(got, want) {
		t.Errorf("titles = %v, want %v (highest score first)", got, want)
	}
	meta := body["meta"].(map[string]any)
	for field, want := range map[string]any{
		"linked": true, "total": 3.0, "returned": 3.0, "unmatched": 1.0, "pending": 1.0, "region": "US",
	} {
		if meta[field] != want {
			t.Errorf("meta.%s = %v, want %v", field, meta[field], want)
		}
	}
	facets := meta["facets"].(map[string]any)
	wantFacets := map[string]any{
		"services":  map[string]any{"netflix": 1.0, "max": 1.0, "hulu": 1.0},
		"available": 2.0, "unavailable": 1.0, "ad_free": 2.0,
	}
	if !reflect.DeepEqual(facets, wantFacets) {
		t.Errorf("facets = %v, want %v", facets, wantFacets)
	}

	matrix := body["items"].([]any)[1].(map[string]any)
	if matrix["imdb_id"] != "tt0133093" || matrix["score"] != 9.0 || matrix["tmdb_id"] != 603.0 ||
		matrix["media_type"] != "movie" || matrix["rating"] != 8.2 || matrix["rated_at"] == "" {
		t.Errorf("The Matrix = %v", matrix)
	}
	providers := matrix["availability"].(map[string]any)["providers"].([]any)
	if len(providers) != 1 || providers[0].(map[string]any)["code"] != "netflix" {
		t.Errorf("The Matrix providers = %v; want Netflix", providers)
	}
}

func TestListRatingsSortsFiltersAndPages(t *testing.T) {
	tests := []struct {
		query string
		want  []string
		total float64
	}{
		{"", []string{"Game of Thrones", "The Matrix", "Arrival"}, 3},
		{"sort=score", []string{"Arrival", "The Matrix", "Game of Thrones"}, 3},
		{"sort=-rating", []string{"Game of Thrones", "The Matrix", "Arrival"}, 3},
		{"sort=rating", []string{"Arrival", "The Matrix", "Game of Thrones"}, 3},
		{"sort=-rated_at", []string{"Arrival", "The Matrix", "Game of Thrones"}, 3},
		{"sort=rated_at", []string{"Game of Thrones", "The Matrix", "Arrival"}, 3},
		{"sort=title", []string{"Arrival", "Game of Thrones", "The Matrix"}, 3},
		{"available=true", []string{"The Matrix", "Arrival"}, 2},
		{"available=false", []string{"Game of Thrones", "The Matrix", "Arrival"}, 3},
		{"no_ads=true", []string{"The Matrix", "Arrival"}, 2},
		{"no_ads=false", []string{"Game of Thrones", "The Matrix", "Arrival"}, 3},
		{"no_ads=", []string{"Game of Thrones", "The Matrix", "Arrival"}, 3},
		{"no_ads=true&services=hulu", []string{"Arrival"}, 1},
		{"no_ads=true&sort=title&limit=1", []string{"Arrival"}, 2},
		{"services=max", []string{"Game of Thrones"}, 1},
		{"services=netflix,hulu&sort=title", []string{"Arrival", "The Matrix"}, 2},
		{"service=hulu", []string{"Arrival"}, 1},
		{"limit=1&offset=1", []string{"The Matrix"}, 3},
		{"offset=5", []string{}, 3},
	}
	h := newRatingsHarness(t)
	h.seedShelf()
	for _, tc := range tests {
		t.Run(tc.query, func(t *testing.T) {
			body := decodeAs(t, h.request(http.MethodGet, "/api/ratings?"+tc.query, ""), http.StatusOK)

			if got := ratedTitles(body); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("titles = %v, want %v", got, tc.want)
			}
			meta := body["meta"].(map[string]any)
			if meta["total"] != tc.total {
				t.Errorf("total = %v, want %v", meta["total"], tc.total)
			}
			// Facets ignore the filters.
			if facets := meta["facets"].(map[string]any); facets["available"] != 2.0 || facets["ad_free"] != 2.0 {
				t.Errorf("facets = %v; want them unfiltered", facets)
			}
		})
	}

	body := h.json(h.request(http.MethodGet, "/api/ratings?limit=2", ""), http.StatusOK)
	if next := body["meta"].(map[string]any)["next_offset"]; next != 2.0 {
		t.Errorf("next_offset = %v, want 2", next)
	}
}

// A plan the user marked as having ads is not ad-free: no_ads leaves its
// titles out, and the facet stops counting them.
func TestListRatingsNoAdsFollowsTheUsersPlans(t *testing.T) {
	h := newRatingsHarness(t)
	h.seedShelf()
	user := h.store.User(h.user.ID)
	for i := range user.Services {
		if user.Services[i].Code == models.ServiceHulu {
			user.Services[i].Plan = models.PlanAds
		}
	}
	h.store.AddUser(user)

	body := h.json(h.request(http.MethodGet, "/api/ratings?no_ads=true", ""), http.StatusOK)

	if got, want := ratedTitles(body), []string{"The Matrix"}; !reflect.DeepEqual(got, want) {
		t.Errorf("titles = %v, want %v", got, want)
	}
	if facets := body["meta"].(map[string]any)["facets"].(map[string]any); facets["ad_free"] != 1.0 || facets["available"] != 2.0 {
		t.Errorf("facets = %v; want ad_free 1 of 2 available", facets)
	}
	all := h.json(h.request(http.MethodGet, "/api/ratings?sort=title", ""), http.StatusOK)
	arrival := all["items"].([]any)[0].(map[string]any)["availability"].(map[string]any)
	if arrival["ad_free"] != false {
		t.Errorf("Arrival availability = %v; want ad_free false on a plan with ads", arrival)
	}
}

func TestListRatingsRejectsBadQueries(t *testing.T) {
	h := newRatingsHarness(t)
	h.seedShelf()
	for _, query := range []string{"sort=year", "sort=-title", "available=maybe", "services=netflix,nope", "limit=-1", "no_ads=maybe", "no_ads=yes"} {
		t.Run(query, func(t *testing.T) {
			decodeAs(t, h.request(http.MethodGet, "/api/ratings?"+query, ""), http.StatusBadRequest)
		})
	}
}

func TestListRatingsWithoutALinkIsEmpty(t *testing.T) {
	h := newRatingsHarness(t)
	// A row an unlink failed to delete is never shown.
	h.store.AddRating(&models.IMDbRating{UserID: h.user.ID, IMDbID: "tt0133093", MediaType: models.MediaTypeMovie, TMDbID: 603, Score: 9})

	body := h.json(h.request(http.MethodGet, "/api/ratings", ""), http.StatusOK)

	if items := body["items"].([]any); len(items) != 0 {
		t.Errorf("items = %v, want none", items)
	}
	meta := body["meta"].(map[string]any)
	if meta["linked"] != false || meta["total"] != 0.0 {
		t.Errorf("meta = %v; want linked false and nothing counted", meta)
	}
	if services := meta["facets"].(map[string]any)["services"]; !reflect.DeepEqual(services, map[string]any{}) {
		t.Errorf("facets.services = %v, want {}", services)
	}
}

func TestListRatingsDatabaseFailure(t *testing.T) {
	h := newRatingsHarness(t)
	h.seedShelf()
	h.store.Fail["ListIMDbRatings"] = errors.New("mongo: connection reset")

	h.json(h.request(http.MethodGet, "/api/ratings", ""), http.StatusInternalServerError)
}
