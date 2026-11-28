package ratingsync

import (
	"reflect"
	"testing"
	"time"

	"github.com/neilsmahajan/watchlist-notify/internal/imdbsync"
	"github.com/neilsmahajan/watchlist-notify/internal/models"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

var (
	now      = time.Date(2026, 11, 20, 4, 0, 0, 0, time.UTC)
	linkedAt = now.Add(-30 * 24 * time.Hour)
	movieRef = models.TitleRef{MediaType: models.MediaTypeMovie, TMDbID: 603}
	showRef  = models.TitleRef{MediaType: models.MediaTypeTV, TMDbID: 1396}
)

func ago(d time.Duration) *time.Time { t := now.Add(-d); return &t }

func row(imdbID string, score int, mut ...func(*models.IMDbRating)) *models.IMDbRating {
	r := &models.IMDbRating{
		ID: primitive.NewObjectID(), IMDbID: imdbID, MediaType: models.MediaTypeMovie,
		Score: score, RatedAt: linkedAt, FirstSeenAt: linkedAt, UpdatedAt: linkedAt,
	}
	for _, m := range mut {
		m(r)
	}
	return r
}

func matched(ref models.TitleRef) func(*models.IMDbRating) {
	return func(r *models.IMDbRating) { r.MediaType, r.TMDbID = ref.MediaType, ref.TMDbID }
}

func unmatchedSince(d time.Duration) func(*models.IMDbRating) {
	return func(r *models.IMDbRating) { r.UnmatchedAt = ago(d) }
}

func missingSince(t time.Time) func(*models.IMDbRating) {
	return func(r *models.IMDbRating) { r.MissingSince = &t }
}

func inc(imdbID string, score int) Incoming {
	return Incoming{IMDbID: imdbID, Score: score, RatedAt: linkedAt, MediaType: models.MediaTypeMovie}
}

func seenOf(ids ...string) map[string]bool {
	m := map[string]bool{}
	for _, id := range ids {
		m[id] = true
	}
	return m
}

func TestKept(t *testing.T) {
	for typ, want := range map[string]bool{
		"movie": true, "tvSeries": true, "tvMiniSeries": true, "tvMovie": true, "tvSpecial": true,
		"short": true, "video": true, "": true,
		"tvEpisode": false, "videoGame": false, "podcastSeries": false, "podcastEpisode": false, "musicVideo": false,
	} {
		if got := Kept(typ); got != want {
			t.Errorf("Kept(%q) = %v, want %v", typ, got, want)
		}
	}
}

func TestLookupIDs(t *testing.T) {
	existing := []*models.IMDbRating{
		row("tt0000001", 9, matched(movieRef)),            // matched: never again
		row("tt0000002", 8, unmatchedSince(24*time.Hour)), // unmatched yesterday: not yet
		row("tt0000003", 3, unmatchedSince(8*24*time.Hour)),
		row("tt0000004", 6), // pending: never looked up
	}
	incoming := []Incoming{
		inc("tt0000001", 9), inc("tt0000002", 8), inc("tt0000003", 3), inc("tt0000004", 6),
		inc("tt0000006", 10), inc("tt0000005", 6), inc("tt0000007", 1),
	}
	got := LookupIDs(existing, incoming, now)
	want := []string{"tt0000006", "tt0000004", "tt0000005", "tt0000003", "tt0000007"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("LookupIDs = %v, want %v (score first, then ID)", got, want)
	}
	if got := LookupIDs(existing[:1], incoming[:1], now); len(got) != 0 {
		t.Errorf("a matched row was looked up again: %v", got)
	}
}

// ids returns the IMDb IDs of the rows with the given row IDs, for readable
// comparisons.
func ids(existing []*models.IMDbRating, rowIDs []primitive.ObjectID) []string {
	byID := map[primitive.ObjectID]string{}
	for _, r := range existing {
		byID[r.ID] = r.IMDbID
	}
	out := []string{}
	for _, id := range rowIDs {
		out = append(out, byID[id])
	}
	return out
}

func TestBuildPlanStoring(t *testing.T) {
	changed := row("tt0000010", 6)
	same := row("tt0000011", 7)
	waiting := row("tt0000012", 8)
	gone := row("tt0000013", 5, unmatchedSince(8*24*time.Hour))
	existing := []*models.IMDbRating{changed, same, waiting, gone}
	later := linkedAt.Add(time.Hour)
	in := Input{
		Mode: ModeLink, Now: now, LinkedAt: linkedAt, Existing: existing,
		Incoming: []Incoming{
			{IMDbID: "tt0000010", Score: 9, RatedAt: later, MediaType: models.MediaTypeMovie},
			inc("tt0000011", 7),
			inc("tt0000012", 8),
			inc("tt0000013", 5),
			inc("tt0000020", 10),
			{IMDbID: "tt0000021", Score: 4, RatedAt: linkedAt, MediaType: models.MediaTypeTV},
			inc("tt0000022", 2),
			inc("tt0000020", 10), // read twice: stored once
		},
		Seen:      seenOf("tt0000010", "tt0000011", "tt0000012", "tt0000013", "tt0000020", "tt0000021", "tt0000022"),
		Complete:  true,
		Resolved:  map[string]imdbsync.Target{"tt0000012": {Ref: showRef}, "tt0000020": {Ref: movieRef}, "tt0000013": {Ref: models.TitleRef{MediaType: "person", TMDbID: 1}}},
		Unmatched: map[string]bool{"tt0000021": true, "tt0000013": true},
	}
	plan := BuildPlan(in)

	if want := []models.IMDbRatingScore{{ID: changed.ID, Score: 9, RatedAt: later}}; !reflect.DeepEqual(plan.Scores, want) {
		t.Errorf("Scores = %+v, want only the changed row", plan.Scores)
	}
	if want := []models.IMDbRatingMatch{{ID: waiting.ID, IMDbID: "tt0000012", Ref: showRef}}; !reflect.DeepEqual(plan.Match, want) {
		t.Errorf("Match = %+v, want %+v", plan.Match, want)
	}
	if got := ids(existing, plan.MarkUnmatched); !reflect.DeepEqual(got, []string{"tt0000013"}) {
		t.Errorf("MarkUnmatched = %v (an invalid TMDb match counts as none)", got)
	}
	if len(plan.Insert) != 3 {
		t.Fatalf("Insert = %+v, want three rows", plan.Insert)
	}
	if a := plan.Insert[0]; a.IMDbID != "tt0000020" || a.Ref == nil || *a.Ref != movieRef || a.Unmatched || a.Score != 10 {
		t.Errorf("matched insert = %+v", a)
	}
	if a := plan.Insert[1]; a.IMDbID != "tt0000021" || a.Ref != nil || !a.Unmatched || a.MediaType != models.MediaTypeTV {
		t.Errorf("unmatched insert = %+v", a)
	}
	if a := plan.Insert[2]; a.IMDbID != "tt0000022" || a.Ref != nil || a.Unmatched {
		t.Errorf("pending insert = %+v", a)
	}
	if plan.Prune != PruneSkippedMode || len(plan.MarkMissing)+len(plan.Remove)+len(plan.ClearMissing) != 0 {
		t.Errorf("the link request planned marks: %+v", plan)
	}
}

func TestBuildPlanRemoving(t *testing.T) {
	fresh := linkedAt.Add(24 * time.Hour)
	tests := []struct {
		name     string
		mode     Mode
		linkedAt time.Time
		complete bool
		seen     map[string]bool
		row      *models.IMDbRating
		prune    PruneDecision
		mark     bool
		clear    bool
		remove   bool
	}{
		{name: "absent, unmarked: first strike", mode: ModeSync, complete: true, row: row("tt1", 5), prune: PruneConsidered, mark: true},
		{name: "absent, marked 12h ago: second strike", mode: ModeSync, complete: true, row: row("tt1", 5, missingSince(now.Add(-MinMissingAge))), prune: PruneConsidered, remove: true},
		{name: "absent, marked 11h ago: wait", mode: ModeSync, complete: true, row: row("tt1", 5, missingSince(now.Add(-11*time.Hour))), prune: PruneConsidered},
		{name: "absent, mark from an earlier link: cleared", mode: ModeSync, complete: true, row: row("tt1", 5, missingSince(linkedAt.Add(-time.Hour))), prune: PruneConsidered, clear: true},
		{name: "seen again: mark cleared", mode: ModeSync, complete: true, seen: seenOf("tt1", "tt2"), row: row("tt1", 5, missingSince(fresh)), prune: PruneConsidered, clear: true},
		{name: "seen again in an incomplete read: mark cleared", mode: ModeSync, seen: seenOf("tt1", "tt2"), row: row("tt1", 5, missingSince(fresh)), prune: PruneSkippedIncomplete, clear: true},
		{name: "incomplete read: no strike", mode: ModeSync, row: row("tt1", 5), prune: PruneSkippedIncomplete},
		{name: "incomplete read: no removal", mode: ModeSync, row: row("tt1", 5, missingSince(fresh)), prune: PruneSkippedIncomplete},
		{name: "link request: no strike", mode: ModeLink, complete: true, row: row("tt1", 5), prune: PruneSkippedMode},
		{name: "link request: no removal", mode: ModeLink, complete: true, row: row("tt1", 5, missingSince(fresh)), prune: PruneSkippedMode},
		{name: "no ratings read at all: no strike", mode: ModeSync, complete: true, seen: seenOf(), row: row("tt1", 5, missingSince(fresh)), prune: PruneSkippedEmpty},
		{name: "no link time: no strike", mode: ModeSync, linkedAt: time.Time{}, complete: true, row: row("tt1", 5), prune: PruneSkippedNoLink},
		{name: "read as another kind of title: kept", mode: ModeSync, complete: true, seen: seenOf("tt2", "tt1"), row: row("tt1", 5), prune: PruneConsidered},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			seen := tc.seen
			if seen == nil {
				seen = seenOf("tt2")
			}
			link := linkedAt
			if tc.prune == PruneSkippedNoLink {
				link = tc.linkedAt
			}
			plan := BuildPlan(Input{
				Mode: tc.mode, Now: now, LinkedAt: link, Existing: []*models.IMDbRating{tc.row},
				Incoming: []Incoming{inc("tt2", 7)}, Seen: seen, Complete: tc.complete,
			})
			if plan.Prune != tc.prune {
				t.Errorf("Prune = %s, want %s", plan.Prune, tc.prune)
			}
			if got := len(plan.MarkMissing) == 1; got != tc.mark {
				t.Errorf("marked = %v, want %v", got, tc.mark)
			}
			if got := len(plan.ClearMissing) == 1; got != tc.clear {
				t.Errorf("cleared = %v, want %v", got, tc.clear)
			}
			if got := len(plan.Remove) == 1; got != tc.remove {
				t.Errorf("removed = %v, want %v", got, tc.remove)
			}
			if tc.remove && !plan.Remove[0].MissingSince.Equal(*tc.row.MissingSince) {
				t.Errorf("removal carries mark %v, want %v", plan.Remove[0].MissingSince, *tc.row.MissingSince)
			}
		})
	}
}
