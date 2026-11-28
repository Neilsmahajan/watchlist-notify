// Package ratingsync keeps a user's stored IMDb ratings in step with what
// IMDb shows: the rated titles, the user's score for each and when they gave
// it. It is the ratings counterpart of imdbsync, and follows the same rules
// for when anything may be removed.
//
// BuildPlan decides what to write from what was read and what is stored; it
// is pure. Syncer reads IMDb, looks titles up on TMDb, plans and applies the
// plan under the lease of the read's claim (imdbsync.OwnershipLease).
package ratingsync

import (
	"sort"
	"time"

	"github.com/neilsmahajan/watchlist-notify/internal/imdbsync"
	"github.com/neilsmahajan/watchlist-notify/internal/models"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

const (
	// MinMissingAge is how old the first strike against a row must be before
	// a second complete read without it removes the row. It is the IMDb list
	// sync's: two daily runs, never two reads in quick succession.
	MinMissingAge = imdbsync.MinMissingAge
	// UnmatchedRetry is how long a title TMDb did not know is left alone
	// before it is looked up again. TMDb gains titles, but rarely.
	UnmatchedRetry = 7 * 24 * time.Hour
)

// Mode says who reads the ratings.
type Mode int

const (
	// ModeLink is the API's read when the user links (or links again). It
	// stores and updates rows but never marks or removes one.
	ModeLink Mode = iota + 1
	// ModeSync is the worker's daily read. It may mark and remove.
	ModeSync
)

func (m Mode) String() string {
	switch m {
	case ModeLink:
		return "link"
	case ModeSync:
		return "sync"
	default:
		return "unknown"
	}
}

// ratedTypes are the IMDb title types whose ratings are kept: films and
// series in their various forms. Episodes, games, podcasts and music videos
// are not, since a title on the shelf is something one would sit down and
// watch again from the start. An empty type (IMDb did not say) is kept: the
// TMDb lookup decides.
var ratedTypes = map[string]bool{
	"":             true,
	"movie":        true,
	"tvMovie":      true,
	"short":        true,
	"tvShort":      true,
	"tvSpecial":    true,
	"video":        true,
	"tvSeries":     true,
	"tvMiniSeries": true,
}

// Kept reports whether ratings of an IMDb title type are stored.
func Kept(typeID string) bool { return ratedTypes[typeID] }

// Incoming is one rating read from IMDb, of a kept title type, with its
// score.
type Incoming struct {
	IMDbID  string
	Score   int
	RatedAt time.Time
	// MediaType is what the IMDb title type suggests (MediaTypeTV for a
	// series, MediaTypeMovie otherwise), until TMDb says.
	MediaType string
}

// Input is everything BuildPlan decides on.
type Input struct {
	Mode Mode
	// Now is the time of the read's claim. Marks are stamped with it.
	Now time.Time
	// LinkedAt names the link this run is for. A mark older than it was made
	// for an earlier link and counts for nothing. ModeSync does not mark or
	// remove without it.
	LinkedAt time.Time
	// Existing is every row the user has.
	Existing []*models.IMDbRating
	// Incoming are the scored ratings of kept titles that were read.
	Incoming []Incoming
	// Seen holds every title ID that was read, of any type and scored or
	// not: a row whose ID is in it is certainly still rated.
	Seen map[string]bool
	// Complete says the whole of the user's ratings was read, with a score
	// for every kept title. Only then is absence evidence of anything.
	Complete bool
	// Resolved and Unmatched are what the TMDb lookup of LookupIDs found. An
	// ID in neither is pending.
	Resolved  map[string]imdbsync.Target
	Unmatched map[string]bool
}

// PruneDecision says whether a plan considered marking and removing rows,
// and if not, why not.
type PruneDecision string

const (
	PruneConsidered        PruneDecision = "considered"
	PruneSkippedMode       PruneDecision = "mode"       // the link request never removes
	PruneSkippedNoLink     PruneDecision = "no_link"    // no LinkedAt to tie a strike to
	PruneSkippedIncomplete PruneDecision = "incomplete" // not every rating was read and scored
	PruneSkippedEmpty      PruneDecision = "empty"      // IMDb showed no ratings at all
)

// NewRating is a row to insert. Ref is set when the title was matched;
// Unmatched when TMDb does not know it. Neither means pending.
type NewRating struct {
	Incoming
	Ref       *models.TitleRef
	Unmatched bool
}

// Removal is a row to remove on its second strike: only if it still has the
// mark the plan read.
type Removal struct {
	ID           primitive.ObjectID
	IMDbID       string
	MissingSince time.Time
}

// Plan is every write a run will make.
type Plan struct {
	Mode          Mode
	Insert        []NewRating
	Scores        []models.IMDbRatingScore
	Match         []models.IMDbRatingMatch
	MarkUnmatched []primitive.ObjectID
	ClearMissing  []primitive.ObjectID
	MarkMissing   []primitive.ObjectID
	Remove        []Removal
	Prune         PruneDecision
}

// LookupIDs returns the IMDb IDs that need a TMDb lookup, highest score
// first, so a run that runs out of lookup time has matched the titles most
// likely to be rewatched. They are the incoming titles with no row yet, and
// rows not matched yet that were never looked up or were looked up at least
// UnmatchedRetry ago.
func LookupIDs(existing []*models.IMDbRating, incoming []Incoming, now time.Time) []string {
	rows := make(map[string]*models.IMDbRating, len(existing))
	for _, row := range existing {
		rows[row.IMDbID] = row
	}
	var ask []Incoming
	for _, in := range incoming {
		row := rows[in.IMDbID]
		if row == nil || needsLookup(row, now) {
			ask = append(ask, in)
		}
	}
	sort.SliceStable(ask, func(i, j int) bool {
		if ask[i].Score != ask[j].Score {
			return ask[i].Score > ask[j].Score
		}
		return ask[i].IMDbID < ask[j].IMDbID
	})
	ids := make([]string, len(ask))
	for i, in := range ask {
		ids[i] = in.IMDbID
	}
	return ids
}

func needsLookup(row *models.IMDbRating, now time.Time) bool {
	if row.TMDbID > 0 {
		return false
	}
	return row.UnmatchedAt == nil || now.Sub(*row.UnmatchedAt) >= UnmatchedRetry
}

// BuildPlan decides what a run writes. It reads nothing but its input.
//
// Storing. A kept, scored title with no row becomes a row, matched, marked
// unmatched or pending as the lookup found. A row whose score or date
// differs from IMDb's gets IMDb's, in any mode and whether or not the read
// was complete: a score that was read is certainly current. A row not
// matched yet is matched, or marked unmatched, when the lookup says so.
//
// Removing happens in ModeSync only, and a row is removed only when all of
// these hold:
//
//  1. It is absent from a read that is Complete (every page of rated titles,
//     and a score for every kept one) and that is not empty.
//  2. An earlier such read for the same link already marked it missing, at
//     least MinMissingAge ago. A mark older than LinkedAt is stale: it is
//     cleared, never acted on, and a later run may mark the row afresh.
//
// Reading the title again, in any read, complete or not, clears its mark.
func BuildPlan(in Input) Plan {
	plan := Plan{Mode: in.Mode}
	rows := make(map[string]*models.IMDbRating, len(in.Existing))
	for _, row := range in.Existing {
		rows[row.IMDbID] = row
	}

	planned := make(map[string]bool, len(in.Incoming))
	for _, inc := range in.Incoming {
		if planned[inc.IMDbID] {
			continue
		}
		planned[inc.IMDbID] = true
		target, resolved := in.Resolved[inc.IMDbID]
		resolved = resolved && validRef(target.Ref)
		row := rows[inc.IMDbID]
		if row == nil {
			add := NewRating{Incoming: inc}
			switch {
			case resolved:
				ref := target.Ref
				add.Ref = &ref
			case in.Unmatched[inc.IMDbID]:
				add.Unmatched = true
			}
			plan.Insert = append(plan.Insert, add)
			continue
		}
		if row.Score != inc.Score || !row.RatedAt.Equal(inc.RatedAt) {
			plan.Scores = append(plan.Scores, models.IMDbRatingScore{ID: row.ID, Score: inc.Score, RatedAt: inc.RatedAt})
		}
		if row.TMDbID > 0 {
			continue
		}
		switch {
		case resolved:
			plan.Match = append(plan.Match, models.IMDbRatingMatch{ID: row.ID, IMDbID: row.IMDbID, Ref: target.Ref})
		case in.Unmatched[inc.IMDbID]:
			plan.MarkUnmatched = append(plan.MarkUnmatched, row.ID)
		}
	}

	plan.Prune = pruneDecision(in)
	for _, row := range in.Existing {
		marked := row.MissingSince != nil
		seen := in.Seen[row.IMDbID]
		stale := marked && row.MissingSince.Before(in.LinkedAt)
		switch {
		case marked && (seen || stale):
			plan.ClearMissing = append(plan.ClearMissing, row.ID)
		case plan.Prune != PruneConsidered || seen:
			// No grounds to mark or remove.
		case !marked:
			plan.MarkMissing = append(plan.MarkMissing, row.ID)
		case in.Now.Sub(*row.MissingSince) >= MinMissingAge:
			plan.Remove = append(plan.Remove, Removal{ID: row.ID, IMDbID: row.IMDbID, MissingSince: *row.MissingSince})
		}
	}
	return plan
}

func pruneDecision(in Input) PruneDecision {
	switch {
	case in.Mode != ModeSync:
		return PruneSkippedMode
	case in.LinkedAt.IsZero():
		return PruneSkippedNoLink
	case !in.Complete:
		return PruneSkippedIncomplete
	case len(in.Seen) == 0:
		return PruneSkippedEmpty
	default:
		return PruneConsidered
	}
}

func validRef(ref models.TitleRef) bool {
	return ref.TMDbID > 0 && (ref.MediaType == models.MediaTypeMovie || ref.MediaType == models.MediaTypeTV)
}
