package database

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/neilsmahajan/watchlist-notify/internal/models"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

// These tests pin what the ratings sync relies on MongoDB for: the unique
// index that makes inserts idempotent, the conditions carried by the match,
// mark and removal writes, and the link's throttle and lockout.

func ratingRow(user primitive.ObjectID, imdbID string, score int, at time.Time) *models.IMDbRating {
	return &models.IMDbRating{
		UserID: user, IMDbID: imdbID, MediaType: models.MediaTypeMovie,
		Score: score, RatedAt: at, FirstSeenAt: at, UpdatedAt: at,
	}
}

// mustListRatings lists the user's rows of the zero generation, which the
// rows of these tests have unless they say otherwise.
func mustListRatings(t *testing.T, srv Service, user primitive.ObjectID) map[string]*models.IMDbRating {
	t.Helper()
	return mustListGeneration(t, srv, user, primitive.NilObjectID)
}

func mustListGeneration(t *testing.T, srv Service, user, gen primitive.ObjectID) map[string]*models.IMDbRating {
	t.Helper()
	rows, err := srv.ListIMDbRatings(context.Background(), user, gen)
	if err != nil {
		t.Fatalf("ListIMDbRatings: %v", err)
	}
	byID := make(map[string]*models.IMDbRating, len(rows))
	for i, row := range rows {
		if i > 0 && rows[i-1].IMDbID >= row.IMDbID {
			t.Errorf("rows not sorted by IMDb ID: %s before %s", rows[i-1].IMDbID, row.IMDbID)
		}
		if row.UserID != user {
			t.Errorf("another user's row was listed: %+v", row)
		}
		if row.Generation != gen {
			t.Errorf("a row of generation %s was listed for %s", row.Generation.Hex(), gen.Hex())
		}
		byID[row.IMDbID] = row
	}
	return byID
}

func TestIMDbRatingRows(t *testing.T) {
	srv := New().(*service)
	ctx := context.Background()
	at := time.Now().UTC().Truncate(time.Millisecond)
	alice, bob := primitive.NewObjectID(), primitive.NewObjectID()

	if names := indexNames(t, srv.db.Database(databaseName).Collection(collRatings)); !names["uniq_user_generation_imdb_id"] {
		t.Errorf("imdb_ratings indexes = %v; want uniq_user_generation_imdb_id", names)
	}

	// Inserting: a row already stored is skipped, not an error, and another
	// user's copy of the title is a row of its own.
	inserted, err := srv.InsertIMDbRatings(ctx, []*models.IMDbRating{
		ratingRow(alice, "tt9100001", 9, at),
		ratingRow(alice, "tt9100002", 4, at),
		ratingRow(alice, "tt9100003", 7, at),
	})
	if err != nil || len(inserted) != 3 {
		t.Fatalf("first insert: %d rows, err = %v", len(inserted), err)
	}
	inserted, err = srv.InsertIMDbRatings(ctx, []*models.IMDbRating{
		ratingRow(alice, "tt9100001", 2, at), // already stored
		ratingRow(alice, "tt9100004", 8, at),
		ratingRow(bob, "tt9100001", 10, at),
	})
	if err != nil || len(inserted) != 2 || inserted[0].IMDbID != "tt9100004" || inserted[1].UserID != bob {
		t.Fatalf("second insert: %+v, err = %v; want tt9100004 for alice and tt9100001 for bob", inserted, err)
	}
	if inserted[0].ID.IsZero() {
		t.Error("an inserted row has no ID")
	}
	if got, err := srv.InsertIMDbRatings(ctx, nil); err != nil || got != nil {
		t.Errorf("empty insert = %v, %v", got, err)
	}
	if _, err := srv.InsertIMDbRatings(ctx, []*models.IMDbRating{{IMDbID: "tt9100009"}}); err == nil {
		t.Error("a row without a user was accepted")
	}
	rows := mustListRatings(t, srv, alice)
	if len(rows) != 4 || rows["tt9100001"].Score != 9 || !rows["tt9100001"].RatedAt.Equal(at) {
		t.Fatalf("alice's rows = %v", rows)
	}
	one, two, three, four := rows["tt9100001"], rows["tt9100002"], rows["tt9100003"], rows["tt9100004"]

	// Scores: only the user's own rows change.
	later := at.Add(time.Hour)
	n, err := srv.UpdateIMDbRatingScores(ctx, alice, []models.IMDbRatingScore{
		{ID: one.ID, Score: 10, RatedAt: later},
		{ID: primitive.NewObjectID(), Score: 1, RatedAt: later},
	}, later)
	if err != nil || n != 1 {
		t.Errorf("UpdateIMDbRatingScores: %d, %v; want 1", n, err)
	}
	if n, err := srv.UpdateIMDbRatingScores(ctx, bob, []models.IMDbRatingScore{{ID: two.ID, Score: 1, RatedAt: later}}, later); err != nil || n != 0 {
		t.Errorf("updating another user's row: %d, %v; want 0", n, err)
	}
	rows = mustListRatings(t, srv, alice)
	if r := rows["tt9100001"]; r.Score != 10 || !r.RatedAt.Equal(later) || !r.UpdatedAt.Equal(later) || !r.FirstSeenAt.Equal(at) {
		t.Errorf("updated row = %+v", r)
	}
	if rows["tt9100002"].Score != 4 {
		t.Errorf("another user's update changed alice's row: %+v", rows["tt9100002"])
	}

	// Matching: only a row that is still unmatched and has the IMDb ID it was
	// matched by.
	movie := models.TitleRef{MediaType: models.MediaTypeMovie, TMDbID: 910001}
	show := models.TitleRef{MediaType: models.MediaTypeTV, TMDbID: 910002}
	if n, err := srv.MarkIMDbRatingsUnmatched(ctx, alice, []primitive.ObjectID{two.ID, three.ID}, at); err != nil || n != 2 {
		t.Errorf("MarkIMDbRatingsUnmatched: %d, %v; want 2", n, err)
	}
	n, err = srv.MatchIMDbRatings(ctx, alice, []models.IMDbRatingMatch{
		{ID: one.ID, IMDbID: "tt9100001", Ref: movie},
		{ID: two.ID, IMDbID: "tt9100002", Ref: show},
		{ID: three.ID, IMDbID: "tt9999999", Ref: movie}, // another title's match
	}, later)
	if err != nil || n != 2 {
		t.Errorf("MatchIMDbRatings: %d, %v; want 2", n, err)
	}
	if n, err := srv.MatchIMDbRatings(ctx, alice, []models.IMDbRatingMatch{{ID: one.ID, IMDbID: "tt9100001", Ref: show}}, later); err != nil || n != 0 {
		t.Errorf("matching a matched row again: %d, %v; want 0", n, err)
	}
	if n, err := srv.MarkIMDbRatingsUnmatched(ctx, alice, []primitive.ObjectID{one.ID}, later); err != nil || n != 0 {
		t.Errorf("marking a matched row unmatched: %d, %v; want 0", n, err)
	}
	rows = mustListRatings(t, srv, alice)
	if ref, ok := rows["tt9100001"].TitleRef(); !ok || ref != movie || rows["tt9100001"].UnmatchedAt != nil {
		t.Errorf("matched row = %+v", rows["tt9100001"])
	}
	if ref, ok := rows["tt9100002"].TitleRef(); !ok || ref != show || rows["tt9100002"].UnmatchedAt != nil {
		t.Errorf("matched row that was unmatched = %+v; want the show and no unmatched mark", rows["tt9100002"])
	}
	if r := rows["tt9100003"]; r.TMDbID != 0 || r.UnmatchedAt == nil || !r.UnmatchedAt.Equal(at) {
		t.Errorf("row matched by another IMDb ID = %+v; want it unmatched", r)
	}

	// Distinct rated titles: matched rows only, each title once.
	if _, err := srv.MatchIMDbRatings(ctx, bob, []models.IMDbRatingMatch{{ID: mustListRatings(t, srv, bob)["tt9100001"].ID, IMDbID: "tt9100001", Ref: movie}}, later); err != nil {
		t.Fatal(err)
	}
	refs, err := srv.DistinctRatedTitles(ctx)
	if err != nil {
		t.Fatalf("DistinctRatedTitles: %v", err)
	}
	counts := map[models.TitleRef]int{}
	for _, ref := range refs {
		counts[ref]++
	}
	if counts[movie] != 1 || counts[show] != 1 {
		t.Errorf("DistinctRatedTitles = %v; want %v and %v once each", refs, movie, show)
	}
	for _, ref := range refs {
		if ref.TMDbID <= 0 {
			t.Errorf("an unmatched title was listed: %v", ref)
		}
	}

	// Two strikes: the first mark stays, a removal needs the exact mark.
	if ok, err := srv.MarkIMDbRatingMissing(ctx, alice, four.ID, at); err != nil || !ok {
		t.Errorf("first mark: %v, %v", ok, err)
	}
	if ok, err := srv.MarkIMDbRatingMissing(ctx, alice, four.ID, later); err != nil || ok {
		t.Errorf("second mark: %v, %v; want the first one kept", ok, err)
	}
	if ok, err := srv.MarkIMDbRatingMissing(ctx, bob, four.ID, at); err != nil || ok {
		t.Errorf("marking another user's row: %v, %v; want false", ok, err)
	}
	if ok, err := srv.DeleteMissingIMDbRating(ctx, alice, four.ID, later); err != nil || ok {
		t.Errorf("removal with another mark: %v, %v; want kept", ok, err)
	}
	if ok, err := srv.DeleteMissingIMDbRating(ctx, alice, three.ID, at); err != nil || ok {
		t.Errorf("removal of an unmarked row: %v, %v; want kept", ok, err)
	}
	if ok, err := srv.ClearIMDbRatingMissing(ctx, alice, four.ID); err != nil || !ok {
		t.Errorf("clearing the mark: %v, %v", ok, err)
	}
	if ok, err := srv.ClearIMDbRatingMissing(ctx, alice, four.ID); err != nil || ok {
		t.Errorf("clearing it twice: %v, %v; want false", ok, err)
	}
	if ok, err := srv.DeleteMissingIMDbRating(ctx, alice, four.ID, at); err != nil || ok {
		t.Errorf("removal after the row was seen again: %v, %v; want kept", ok, err)
	}
	if ok, err := srv.MarkIMDbRatingMissing(ctx, alice, four.ID, later); err != nil || !ok {
		t.Fatalf("marking again: %v, %v", ok, err)
	}
	if r := mustListRatings(t, srv, alice)["tt9100004"]; r == nil || r.MissingSince == nil || !r.MissingSince.Equal(later) {
		t.Fatalf("marked row = %+v", r)
	}
	if ok, err := srv.DeleteMissingIMDbRating(ctx, alice, four.ID, later); err != nil || !ok {
		t.Errorf("removal with the mark read: %v, %v", ok, err)
	}
	if _, still := mustListRatings(t, srv, alice)["tt9100004"]; still {
		t.Error("the removed row is still stored")
	}

	// Clearing every mark, as linking does.
	for _, id := range []primitive.ObjectID{one.ID, two.ID} {
		if ok, err := srv.MarkIMDbRatingMissing(ctx, alice, id, at); err != nil || !ok {
			t.Fatalf("mark: %v, %v", ok, err)
		}
	}
	if n, err := srv.ClearIMDbRatingMissingMarks(ctx, alice, primitive.NilObjectID); err != nil || n != 2 {
		t.Errorf("ClearIMDbRatingMissingMarks: %d, %v; want 2", n, err)
	}
	for id, r := range mustListRatings(t, srv, alice) {
		if r.MissingSince != nil {
			t.Errorf("%s kept its mark", id)
		}
	}

	// The opt-out: every generation of the user's rows goes, nobody else's.
	gens, err := srv.ListIMDbRatingGenerations(ctx, alice)
	if err != nil || len(gens) != 1 || !gens[0].IsZero() {
		t.Fatalf("ListIMDbRatingGenerations = %v, %v; want only the zero generation", gens, err)
	}
	if n, err := srv.DeleteIMDbRatingGenerations(ctx, alice, gens); err != nil || n != 3 {
		t.Errorf("DeleteIMDbRatingGenerations: %d, %v; want 3", n, err)
	}
	if rows := mustListRatings(t, srv, alice); len(rows) != 0 {
		t.Errorf("rows left after the opt-out: %v", rows)
	}
	if rows := mustListRatings(t, srv, bob); len(rows) != 1 {
		t.Errorf("another user's rows after the opt-out: %v", rows)
	}
	if gens, err := srv.ListIMDbRatingGenerations(ctx, alice); err != nil || len(gens) != 0 {
		t.Errorf("generations after the opt-out: %v, %v; want none", gens, err)
	}
	if n, err := srv.DeleteIMDbRatingGenerations(ctx, alice, nil); err != nil || n != 0 {
		t.Errorf("deleting no generation: %d, %v", n, err)
	}
}

// Rows are kept per link generation: a new link's rows sit beside the rows
// an earlier link left, without colliding, and only the earlier ones go.
func TestIMDbRatingGenerations(t *testing.T) {
	srv := New()
	ctx := context.Background()
	at := time.Now().UTC().Truncate(time.Millisecond)
	alice, bob := primitive.NewObjectID(), primitive.NewObjectID()
	genA, genB := primitive.NewObjectID(), primitive.NewObjectID()
	row := func(user, gen primitive.ObjectID, imdbID string) *models.IMDbRating {
		r := ratingRow(user, imdbID, 8, at)
		r.Generation = gen
		return r
	}

	inserted, err := srv.InsertIMDbRatings(ctx, []*models.IMDbRating{
		row(alice, primitive.NilObjectID, "tt9200001"), // before generations
		row(alice, genA, "tt9200001"),
		row(alice, genA, "tt9200002"),
		row(alice, genB, "tt9200001"), // the same title under a new link
		row(bob, genA, "tt9200001"),
	})
	if err != nil || len(inserted) != 5 {
		t.Fatalf("insert: %d rows, %v; want 5 (one title per generation is no duplicate)", len(inserted), err)
	}
	if again, err := srv.InsertIMDbRatings(ctx, []*models.IMDbRating{row(alice, genB, "tt9200001")}); err != nil || len(again) != 0 {
		t.Errorf("a duplicate within a generation: %d inserted, %v; want skipped", len(again), err)
	}

	for gen, want := range map[primitive.ObjectID]int{primitive.NilObjectID: 1, genA: 2, genB: 1} {
		if rows := mustListGeneration(t, srv, alice, gen); len(rows) != want {
			t.Errorf("generation %s: %d rows, want %d", gen.Hex(), len(rows), want)
		}
	}

	// Marks are cleared per generation.
	a := mustListGeneration(t, srv, alice, genA)["tt9200001"]
	b := mustListGeneration(t, srv, alice, genB)["tt9200001"]
	for _, id := range []primitive.ObjectID{a.ID, b.ID} {
		if ok, err := srv.MarkIMDbRatingMissing(ctx, alice, id, at); err != nil || !ok {
			t.Fatalf("mark: %v, %v", ok, err)
		}
	}
	if n, err := srv.ClearIMDbRatingMissingMarks(ctx, alice, genB); err != nil || n != 1 {
		t.Errorf("ClearIMDbRatingMissingMarks(genB): %d, %v; want 1", n, err)
	}
	if r := mustListGeneration(t, srv, alice, genA)["tt9200001"]; r.MissingSince == nil {
		t.Error("clearing generation B's marks cleared generation A's")
	}

	// The generations are listed, the zero one standing for rows without.
	gens, err := srv.ListIMDbRatingGenerations(ctx, alice)
	if err != nil || len(gens) != 3 {
		t.Fatalf("ListIMDbRatingGenerations = %v, %v; want zero, A and B", gens, err)
	}
	for _, want := range []primitive.ObjectID{primitive.NilObjectID, genA, genB} {
		if !slices.Contains(gens, want) {
			t.Errorf("generations %v lack %s", gens, want.Hex())
		}
	}

	// Deleting names generations: only those go, nobody else's. A
	// generation the user has no rows of deletes nothing.
	if n, err := srv.DeleteIMDbRatingGenerations(ctx, alice, []primitive.ObjectID{primitive.NewObjectID()}); err != nil || n != 0 {
		t.Errorf("DeleteIMDbRatingGenerations(unknown): %d, %v; want 0", n, err)
	}
	if n, err := srv.DeleteIMDbRatingGenerations(ctx, alice, []primitive.ObjectID{primitive.NilObjectID, genA}); err != nil || n != 3 {
		t.Errorf("DeleteIMDbRatingGenerations(zero, A): %d, %v; want 3", n, err)
	}
	if rows := mustListGeneration(t, srv, alice, genB); len(rows) != 1 {
		t.Errorf("generation B after the cleanup: %v", rows)
	}
	if rows := mustListGeneration(t, srv, alice, genA); len(rows) != 0 {
		t.Errorf("generation A after the cleanup: %v", rows)
	}
	if rows := mustListRatings(t, srv, alice); len(rows) != 0 {
		t.Errorf("rows from before generations after the cleanup: %v", rows)
	}
	if rows := mustListGeneration(t, srv, bob, genA); len(rows) != 1 {
		t.Errorf("another user's rows after the cleanup: %v", rows)
	}
	if n, err := srv.DeleteIMDbRatingGenerations(ctx, alice, []primitive.ObjectID{genB}); err != nil || n != 1 {
		t.Errorf("DeleteIMDbRatingGenerations(B): %d, %v; want 1", n, err)
	}
	if _, err := srv.DeleteIMDbRatingGenerations(ctx, bob, []primitive.ObjectID{genA}); err != nil {
		t.Fatal(err)
	}
}

func sameTime(a, b *time.Time) bool {
	return (a == nil) == (b == nil) && (a == nil || a.Equal(*b))
}

func sameRatingsLink(got *models.IMDbRatingsLink, want models.IMDbRatingsLink) bool {
	if got == nil || !got.LinkedAt.Equal(want.LinkedAt) || !sameTime(got.LastAttemptAt, want.LastAttemptAt) || !sameTime(got.LastSyncedAt, want.LastSyncedAt) {
		return false
	}
	g, w := *got, want
	g.LinkedAt, g.LastAttemptAt, g.LastSyncedAt = time.Time{}, nil, nil
	w.LinkedAt, w.LastAttemptAt, w.LastSyncedAt = time.Time{}, nil, nil
	return g == w
}

func TestIMDbRatingsLink(t *testing.T) {
	srv := New()
	ctx := context.Background()
	const email = "it-imdb-ratings-link@example.com"
	load := func() *models.User {
		t.Helper()
		u, err := srv.GetUserByEmail(ctx, email)
		if err != nil || u == nil {
			t.Fatalf("GetUserByEmail: %v, %v", u, err)
		}
		return u
	}
	listed := func(attemptedBefore time.Time, id primitive.ObjectID) bool {
		t.Helper()
		users, err := srv.ListIMDbRatingsLinkedUsers(ctx, attemptedBefore)
		if err != nil {
			t.Fatalf("ListIMDbRatingsLinkedUsers: %v", err)
		}
		for _, u := range users {
			if u.IMDbRatings == nil {
				t.Errorf("a user without a ratings link was listed: %s", u.ID.Hex())
			}
			if u.ID == id {
				return true
			}
		}
		return false
	}
	claim := func(what string, id primitive.ObjectID, at time.Time, want bool) {
		t.Helper()
		got, err := srv.ClaimIMDbRatingsAttempt(ctx, id, at, time.Minute)
		if err != nil || got != want {
			t.Errorf("%s: claimed = %v, err = %v; want %v", what, got, err, want)
		}
	}

	if err := srv.UpsertUser(ctx, &models.User{Email: email, Name: "Ratings"}); err != nil {
		t.Fatal(err)
	}
	user := load()
	if user.IMDbRatings != nil || user.IMDbRatingsAttemptAt != nil {
		t.Fatalf("a new user has ratings state: %+v", user)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	far := now.Add(24 * time.Hour)

	// The ratings throttle is its own: a list claim does not take it.
	if ok, err := srv.ClaimIMDbAttempt(ctx, user.ID, now, time.Minute); err != nil || !ok {
		t.Fatalf("ClaimIMDbAttempt: %v, %v", ok, err)
	}
	claim("first claim", user.ID, now, true)
	claim("claim inside the gap", user.ID, now.Add(30*time.Second), false)
	claim("claim of an unknown user", primitive.NewObjectID(), now, false)
	attempt := now.Add(61 * time.Second)
	claim("claim after the gap", user.ID, attempt, true)
	if got := load().IMDbRatingsAttemptAt; got == nil || !got.Equal(attempt) {
		t.Errorf("imdb_ratings_attempt_at = %v, want %v", got, attempt)
	}
	if got := load().IMDbAttemptAt; got == nil || !got.Equal(now) {
		t.Errorf("a ratings claim moved the list throttle: %v, want %v", got, now)
	}

	link := models.IMDbRatingsLink{
		IMDbUserID: "ur91000001", LinkedAt: now, Generation: primitive.NewObjectID(), LastAttemptAt: &attempt, LastSyncedAt: &attempt,
		LastStatus: models.IMDbStatusOK, Total: 5, Skipped: 1, Stored: 4, Matched: 3, Unmatched: 1,
	}
	if err := srv.LinkIMDbRatings(ctx, primitive.NewObjectID(), link); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("linking an unknown user: err = %v, want ErrUserNotFound", err)
	}
	if listed(far, user.ID) {
		t.Error("a user without a ratings link is due")
	}
	if err := srv.LinkIMDbRatings(ctx, user.ID, link); err != nil {
		t.Fatalf("LinkIMDbRatings: %v", err)
	}
	if got := load().IMDbRatings; !sameRatingsLink(got, link) {
		t.Errorf("stored link = %+v, want %+v", got, link)
	}
	if load().IMDbSync != nil {
		t.Error("linking ratings linked a list")
	}
	if got, err := srv.GetIMDbRatingsLink(ctx, user.ID); err != nil || !sameRatingsLink(got, link) {
		t.Errorf("GetIMDbRatingsLink = %+v, %v", got, err)
	}
	if got, err := srv.GetIMDbRatingsLink(ctx, primitive.NewObjectID()); err != nil || got != nil {
		t.Errorf("link of an unknown user = %+v, %v; want none", got, err)
	}
	if listed(attempt.Add(-time.Second), user.ID) {
		t.Error("a user read after the cutoff is due")
	}
	if !listed(attempt, user.ID) {
		t.Error("a linked user read at the cutoff is not due")
	}

	// An outcome is stored only for the link in force.
	failed := link
	failed.LastStatus, failed.LastError, failed.LastSyncedAt = models.IMDbStatusFailed, models.RatingsErrUnreachable, nil
	if ok, err := srv.UpdateIMDbRatingsLink(ctx, user.ID, failed); err != nil || !ok {
		t.Errorf("UpdateIMDbRatingsLink: %v, %v", ok, err)
	}
	other := failed
	other.IMDbUserID = "ur91000002"
	if ok, err := srv.UpdateIMDbRatingsLink(ctx, user.ID, other); err != nil || ok {
		t.Errorf("outcome for another IMDb user: %v, %v; want dropped", ok, err)
	}
	regenerated := failed
	regenerated.Generation = primitive.NewObjectID()
	if ok, err := srv.UpdateIMDbRatingsLink(ctx, user.ID, regenerated); err != nil || ok {
		t.Errorf("outcome for another generation: %v, %v; want dropped", ok, err)
	}
	relinked := failed
	relinked.LinkedAt = now.Add(-time.Hour)
	if ok, err := srv.UpdateIMDbRatingsLink(ctx, user.ID, relinked); err != nil || ok {
		t.Errorf("outcome for an earlier link: %v, %v; want dropped", ok, err)
	}
	if got := load().IMDbRatings; got == nil || got.LastStatus != models.IMDbStatusFailed || got.LastError != models.RatingsErrUnreachable || got.LastSyncedAt != nil {
		t.Errorf("link after the updates = %+v", got)
	}

	// Unlinking is refused inside the lockout, then removes the link and
	// takes the lockout itself, so a second unlink right after is refused too.
	if ok, err := srv.UnlinkIMDbRatings(ctx, user.ID, attempt.Add(59*time.Second), time.Minute); err != nil || ok {
		t.Errorf("unlinking inside the lockout: %v, %v; want refused", ok, err)
	}
	if load().IMDbRatings == nil {
		t.Fatal("a refused unlink removed the link")
	}
	if ok, err := srv.UnlinkIMDbRatings(ctx, primitive.NewObjectID(), far, time.Minute); err != nil || ok {
		t.Errorf("unlinking an unknown user: %v, %v; want false", ok, err)
	}
	unlinkedAt := attempt.Add(time.Minute)
	if ok, err := srv.UnlinkIMDbRatings(ctx, user.ID, unlinkedAt, time.Minute); err != nil || !ok {
		t.Fatalf("UnlinkIMDbRatings: %v, %v", ok, err)
	}
	unlinked := load()
	if unlinked.IMDbRatings != nil {
		t.Errorf("link survived unlinking: %+v", unlinked.IMDbRatings)
	}
	if unlinked.IMDbRatingsAttemptAt == nil || !unlinked.IMDbRatingsAttemptAt.Equal(unlinkedAt) {
		t.Errorf("imdb_ratings_attempt_at after unlinking = %v, want %v", unlinked.IMDbRatingsAttemptAt, unlinkedAt)
	}
	if ok, err := srv.ClaimIMDbRatingsAttempt(ctx, user.ID, unlinkedAt.Add(59*time.Second), time.Minute); err != nil || ok {
		t.Errorf("a claim inside the unlink's lockout: %v, %v; want refused", ok, err)
	}
	if ok, err := srv.UnlinkIMDbRatings(ctx, user.ID, unlinkedAt.Add(59*time.Second), time.Minute); err != nil || ok {
		t.Errorf("a second unlink inside the lockout: %v, %v; want refused", ok, err)
	}
	if ok, err := srv.UnlinkIMDbRatings(ctx, user.ID, unlinkedAt.Add(time.Minute), time.Minute); err != nil || !ok {
		t.Errorf("unlinking again after the lockout: %v, %v; want done", ok, err)
	}
	if listed(far, user.ID) {
		t.Error("an unlinked user is due")
	}
	if ok, err := srv.UpdateIMDbRatingsLink(ctx, user.ID, failed); err != nil || ok {
		t.Errorf("outcome after unlinking: %v, %v; want dropped", ok, err)
	}
	if got, err := srv.GetIMDbRatingsLink(ctx, user.ID); err != nil || got != nil {
		t.Errorf("link after unlinking = %+v, %v", got, err)
	}
}

func TestListIMDbRatingsLinkedUsersOrder(t *testing.T) {
	srv := New()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	attempts := []struct {
		email string
		ago   time.Duration // zero: never read
	}{
		{"it-ratings-order-recent@example.com", 48 * time.Hour},
		{"it-ratings-order-oldest@example.com", 72 * time.Hour},
		{"it-ratings-order-never@example.com", 0},
	}
	position := map[primitive.ObjectID]string{}
	for i, a := range attempts {
		if err := srv.UpsertUser(ctx, &models.User{Email: a.email, Name: "Order"}); err != nil {
			t.Fatal(err)
		}
		user, err := srv.GetUserByEmail(ctx, a.email)
		if err != nil || user == nil {
			t.Fatalf("GetUserByEmail: %v, %v", user, err)
		}
		position[user.ID] = a.email
		if a.ago > 0 {
			if ok, err := srv.ClaimIMDbRatingsAttempt(ctx, user.ID, now.Add(-a.ago), 0); err != nil || !ok {
				t.Fatalf("ClaimIMDbRatingsAttempt: %v, %v", ok, err)
			}
		}
		if err := srv.LinkIMDbRatings(ctx, user.ID, models.IMDbRatingsLink{IMDbUserID: fmt.Sprintf("ur9100010%d", i), LinkedAt: now}); err != nil {
			t.Fatalf("LinkIMDbRatings: %v", err)
		}
	}
	users, err := srv.ListIMDbRatingsLinkedUsers(ctx, now)
	if err != nil {
		t.Fatalf("ListIMDbRatingsLinkedUsers: %v", err)
	}
	var got []string
	for _, u := range users {
		if email, mine := position[u.ID]; mine {
			got = append(got, email)
		}
	}
	want := []string{attempts[2].email, attempts[1].email, attempts[0].email}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}
