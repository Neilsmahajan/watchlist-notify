package models

import (
	"time"

	"go.mongodb.org/mongo-driver/bson/primitive"
)

// IMDbRatingsLink is a user's link to their own public IMDb ratings, and the
// outcome of the last time they were read. It is stored on the user as
// imdb_ratings, apart from the link to a list (IMDbSync): a user may link a
// list for their watchlist and their user ID for their ratings, and the two
// are read and unlinked independently.
type IMDbRatingsLink struct {
	// IMDbUserID is the IMDb user whose ratings are read (ur…).
	IMDbUserID string    `bson:"imdb_user_id" json:"imdb_user_id"`
	LinkedAt   time.Time `bson:"linked_at" json:"linked_at"`
	// Generation identifies the rows stored under this link: each row carries
	// it, and only rows of the link's generation are read, listed or counted.
	// Linking another IMDb user starts a new generation, and the rows of
	// earlier ones are deleted only once the new link is stored. Linking the
	// same IMDb user again keeps it. Zero (absent) is the generation of rows
	// written before generations existed.
	Generation primitive.ObjectID `bson:"generation,omitempty" json:"-"`
	// LastAttemptAt is when the ratings were last read, successfully or not.
	LastAttemptAt *time.Time `bson:"last_attempt_at,omitempty" json:"last_attempt_at,omitempty"`
	// LastSyncedAt is when they were last read completely.
	LastSyncedAt *time.Time `bson:"last_synced_at,omitempty" json:"last_synced_at,omitempty"`
	// LastStatus is IMDbStatusOK, IMDbStatusPartial, IMDbStatusFailed or
	// IMDbStatusNotFound (the ratings are private).
	LastStatus string `bson:"last_status,omitempty" json:"last_status,omitempty"`
	// LastError is one of the RatingsErr codes, for a client to explain.
	LastError string `bson:"last_error,omitempty" json:"last_error,omitempty"`
	// Total is the number of ratings IMDb reported.
	Total int `bson:"total" json:"total"`
	// Skipped counts rated titles that are neither a film nor a series
	// (episodes, games, podcasts, …). They are not stored.
	Skipped int `bson:"skipped" json:"skipped"`
	// Stored counts the user's stored ratings after the last run. Of them,
	// Matched are linked to a TMDb title, Unmatched are titles TMDb has no
	// film or show for, and Pending have not been looked up yet.
	Stored    int `bson:"stored" json:"stored"`
	Matched   int `bson:"matched" json:"matched"`
	Unmatched int `bson:"unmatched" json:"unmatched"`
	Pending   int `bson:"pending" json:"pending"`
}

// Codes stored in IMDbRatingsLink.LastError. They are fixed strings, never
// text from an upstream error.
const (
	// RatingsErrNotPublic: IMDb will not show the ratings (status not_found).
	RatingsErrNotPublic = "not_public"
	// RatingsErrUnreachable: IMDb could not be read at all (status failed).
	RatingsErrUnreachable = "imdb_unreachable"
	// RatingsErrTooMany: the user has more ratings than are read (failed).
	RatingsErrTooMany = "too_many_ratings"
	// RatingsErrScoreQuery: IMDb no longer answers the query that reads
	// scores; the code needs updating (failed).
	RatingsErrScoreQuery = "score_query_outdated"
	// RatingsErrPartialRead: only part of the ratings could be read; what was
	// read is stored, nothing is removed (partial).
	RatingsErrPartialRead = "partial_read"
	// RatingsErrNotApplied: the ratings were read but not every change could
	// be stored (partial).
	RatingsErrNotApplied = "not_applied"
	// RatingsErrOutOfTime: the run ran out of time before it had stored every
	// change; the next run continues (partial).
	RatingsErrOutOfTime = "out_of_time"
	// RatingsErrLookupsPending: some titles are still to be matched on TMDb;
	// the next run continues (partial).
	RatingsErrLookupsPending = "lookups_pending"
)

// IMDbRating is one title a user rated on IMDb: a document in the
// imdb_ratings collection, one per user and IMDb title. It holds the user's
// own score and when they gave it, and which TMDb title the IMDb ID is.
// Nothing else from IMDb is stored; what a title is called, its poster and
// its rating come from the shared titles collection, which is TMDb's.
type IMDbRating struct {
	ID     primitive.ObjectID `bson:"_id,omitempty" json:"-"`
	UserID primitive.ObjectID `bson:"user_id" json:"-"`
	// Generation is the generation of the link the row was stored under
	// (IMDbRatingsLink.Generation).
	Generation primitive.ObjectID `bson:"generation,omitempty" json:"-"`
	IMDbID     string             `bson:"imdb_id" json:"imdb_id"`
	// MediaType is MediaTypeMovie or MediaTypeTV: TMDb's type once the title
	// is matched, until then what IMDb's title type suggests.
	MediaType string `bson:"media_type" json:"media_type"`
	// TMDbID is 0 (absent) until the title is matched on TMDb.
	TMDbID int `bson:"tmdb_id,omitempty" json:"tmdb_id,omitempty"`
	// Score is the user's rating, 1 to 10.
	Score   int       `bson:"score" json:"score"`
	RatedAt time.Time `bson:"rated_at" json:"rated_at"`
	// FirstSeenAt is when this service first read the rating; UpdatedAt is
	// when the row last changed.
	FirstSeenAt time.Time `bson:"first_seen_at" json:"first_seen_at"`
	UpdatedAt   time.Time `bson:"updated_at" json:"updated_at"`
	// UnmatchedAt is set when TMDb was asked and has no film or show for the
	// IMDb ID. The title is asked about again only once that is a week old.
	UnmatchedAt *time.Time `bson:"unmatched_at,omitempty" json:"-"`
	// MissingSince is set when a complete read of the user's ratings no
	// longer had this title: the first of the two strikes before the row is
	// removed. Reading the title again clears it.
	MissingSince *time.Time `bson:"missing_since,omitempty" json:"-"`
}

// TitleRef returns the TMDb title the rating is matched to. ok is false
// until it is matched.
func (r *IMDbRating) TitleRef() (ref TitleRef, ok bool) {
	if r.TMDbID <= 0 || (r.MediaType != MediaTypeMovie && r.MediaType != MediaTypeTV) {
		return TitleRef{}, false
	}
	return TitleRef{MediaType: r.MediaType, TMDbID: r.TMDbID}, true
}

// IMDbRatingScore is a new score or date for a stored rating.
type IMDbRatingScore struct {
	ID      primitive.ObjectID
	Score   int
	RatedAt time.Time
}

// IMDbRatingMatch links a stored rating that has no TMDb title yet to one.
type IMDbRatingMatch struct {
	ID     primitive.ObjectID
	IMDbID string
	Ref    TitleRef
}
