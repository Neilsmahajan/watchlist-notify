package storetest

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/neilsmahajan/watchlist-notify/internal/database"
	"github.com/neilsmahajan/watchlist-notify/internal/models"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

// --- IMDb ratings: seeding and inspection ---

// AddRating stores a rating row as is, assigning an ID when it has none.
func (s *Store) AddRating(r *models.IMDbRating) *models.IMDbRating {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.ID.IsZero() {
		r.ID = primitive.NewObjectID()
	}
	s.ratings = append(s.ratings, cloneRating(r))
	return r
}

// Ratings returns copies of the user's rating rows, by IMDb ID.
func (s *Store) Ratings(userID primitive.ObjectID) []*models.IMDbRating {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ratingsOf(userID)
}

func (s *Store) ratingsOf(userID primitive.ObjectID) []*models.IMDbRating {
	var out []*models.IMDbRating
	for _, r := range s.ratings {
		if r.UserID == userID {
			out = append(out, cloneRating(r))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].IMDbID < out[j].IMDbID })
	return out
}

// EditRating changes a stored row in place, as another writer would.
func (s *Store) EditRating(id primitive.ObjectID, edit func(*models.IMDbRating)) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.ratings {
		if r.ID == id {
			edit(r)
			return true
		}
	}
	return false
}

func cloneRating(r *models.IMDbRating) *models.IMDbRating {
	cp := *r
	cp.RatedAt, cp.FirstSeenAt, cp.UpdatedAt = ms(r.RatedAt), ms(r.FirstSeenAt), ms(r.UpdatedAt)
	cp.UnmatchedAt, cp.MissingSince = msPtr(r.UnmatchedAt), msPtr(r.MissingSince)
	return &cp
}

func (s *Store) findRating(userID, id primitive.ObjectID) *models.IMDbRating {
	for _, r := range s.ratings {
		if r.ID == id && r.UserID == userID {
			return r
		}
	}
	return nil
}

// --- IMDb ratings link ---

func (s *Store) ClaimIMDbRatingsAttempt(ctx context.Context, userID primitive.ObjectID, now time.Time, minGap time.Duration) (bool, error) {
	unlock, err := s.begin(ctx, "ClaimIMDbRatingsAttempt")
	defer unlock()
	if err != nil {
		return false, err
	}
	u, ok := s.users[userID]
	if !ok {
		return false, nil
	}
	if u.IMDbRatingsAttemptAt != nil && u.IMDbRatingsAttemptAt.After(ms(now.Add(-minGap))) {
		return false, nil
	}
	u.IMDbRatingsAttemptAt = msPtr(&now)
	s.Writes++
	return true, nil
}

func (s *Store) LinkIMDbRatings(ctx context.Context, userID primitive.ObjectID, link models.IMDbRatingsLink) error {
	unlock, err := s.begin(ctx, "LinkIMDbRatings")
	defer unlock()
	if err != nil {
		return err
	}
	u, ok := s.users[userID]
	if !ok {
		return database.ErrUserNotFound
	}
	u.IMDbRatings = &link
	s.Writes++
	return nil
}

func (s *Store) GetIMDbRatingsLink(ctx context.Context, userID primitive.ObjectID) (*models.IMDbRatingsLink, error) {
	unlock, err := s.begin(ctx, "GetIMDbRatingsLink")
	defer unlock()
	if err != nil {
		return nil, err
	}
	u, ok := s.users[userID]
	if !ok || u.IMDbRatings == nil || u.IMDbRatings.IMDbUserID == "" {
		return nil, nil
	}
	return cloneUser(u).IMDbRatings, nil
}

func (s *Store) UpdateIMDbRatingsLink(ctx context.Context, userID primitive.ObjectID, link models.IMDbRatingsLink) (bool, error) {
	unlock, err := s.begin(ctx, "UpdateIMDbRatingsLink")
	defer unlock()
	if err != nil {
		return false, err
	}
	u, ok := s.users[userID]
	if !ok || u.IMDbRatings == nil || u.IMDbRatings.IMDbUserID != link.IMDbUserID || u.IMDbRatings.Generation != link.Generation ||
		!ms(u.IMDbRatings.LinkedAt).Equal(ms(link.LinkedAt)) {
		return false, nil
	}
	u.IMDbRatings = &link
	s.Writes++
	return true, nil
}

func (s *Store) UnlinkIMDbRatings(ctx context.Context, userID primitive.ObjectID, now time.Time, lockout time.Duration) (bool, error) {
	unlock, err := s.begin(ctx, "UnlinkIMDbRatings")
	defer unlock()
	if err != nil {
		return false, err
	}
	u, ok := s.users[userID]
	if !ok || (u.IMDbRatingsAttemptAt != nil && u.IMDbRatingsAttemptAt.After(ms(now.Add(-lockout)))) {
		return false, nil
	}
	u.IMDbRatings = nil
	u.IMDbRatingsAttemptAt = msPtr(&now) // the unlink takes the lockout
	s.Writes++
	return true, nil
}

func (s *Store) ListIMDbRatingsLinkedUsers(ctx context.Context, attemptedBefore time.Time) ([]*models.User, error) {
	unlock, err := s.begin(ctx, "ListIMDbRatingsLinkedUsers")
	defer unlock()
	if err != nil {
		return nil, err
	}
	var users []*models.User
	for _, u := range s.users {
		if u.IMDbRatings == nil || u.IMDbRatings.IMDbUserID == "" {
			continue
		}
		if u.IMDbRatingsAttemptAt != nil && u.IMDbRatingsAttemptAt.After(ms(attemptedBefore)) {
			continue
		}
		users = append(users, cloneUser(u))
	}
	sort.Slice(users, func(i, j int) bool {
		a, b := users[i].IMDbRatingsAttemptAt, users[j].IMDbRatingsAttemptAt
		switch {
		case a == nil && b == nil, a != nil && b != nil && a.Equal(*b):
			return users[i].ID.Hex() < users[j].ID.Hex()
		case a == nil || b == nil:
			return a == nil
		default:
			return a.Before(*b)
		}
	})
	return users, nil
}

// --- IMDb rating rows ---

func (s *Store) ListIMDbRatings(ctx context.Context, userID, generation primitive.ObjectID) ([]*models.IMDbRating, error) {
	unlock, err := s.begin(ctx, "ListIMDbRatings")
	defer unlock()
	if err != nil {
		return nil, err
	}
	var out []*models.IMDbRating
	for _, r := range s.ratingsOf(userID) {
		if r.Generation == generation {
			out = append(out, r)
		}
	}
	return out, nil
}

// InsertIMDbRatings skips rows the unique index (user_id, generation,
// imdb_id) would refuse, like the real unordered insert.
func (s *Store) InsertIMDbRatings(ctx context.Context, rows []*models.IMDbRating) ([]*models.IMDbRating, error) {
	unlock, err := s.begin(ctx, "InsertIMDbRatings")
	defer unlock()
	if err != nil {
		return nil, err
	}
	var inserted []*models.IMDbRating
	for i, row := range rows {
		if row.UserID.IsZero() || row.IMDbID == "" {
			return inserted, fmt.Errorf("rating %d: user and IMDb ID are required", i)
		}
		dup := false
		for _, r := range s.ratings {
			if r.UserID == row.UserID && r.Generation == row.Generation && r.IMDbID == row.IMDbID {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		row.ID = primitive.NewObjectID()
		s.ratings = append(s.ratings, cloneRating(row))
		inserted = append(inserted, row)
		s.Writes++
	}
	return inserted, nil
}

func (s *Store) UpdateIMDbRatingScores(ctx context.Context, userID primitive.ObjectID, scores []models.IMDbRatingScore, at time.Time) (int, error) {
	unlock, err := s.begin(ctx, "UpdateIMDbRatingScores")
	defer unlock()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, sc := range scores {
		if r := s.findRating(userID, sc.ID); r != nil {
			r.Score, r.RatedAt, r.UpdatedAt = sc.Score, ms(sc.RatedAt), ms(at)
			n++
			s.Writes++
		}
	}
	return n, nil
}

// MatchIMDbRatings applies the real filter: the IMDb ID it was matched by,
// and no TMDb title yet.
func (s *Store) MatchIMDbRatings(ctx context.Context, userID primitive.ObjectID, matches []models.IMDbRatingMatch, at time.Time) (int, error) {
	unlock, err := s.begin(ctx, "MatchIMDbRatings")
	defer unlock()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, m := range matches {
		r := s.findRating(userID, m.ID)
		if r == nil || r.IMDbID != m.IMDbID || r.TMDbID != 0 {
			continue
		}
		r.MediaType, r.TMDbID, r.UpdatedAt, r.UnmatchedAt = m.Ref.MediaType, m.Ref.TMDbID, ms(at), nil
		n++
		s.Writes++
	}
	return n, nil
}

func (s *Store) MarkIMDbRatingsUnmatched(ctx context.Context, userID primitive.ObjectID, ids []primitive.ObjectID, at time.Time) (int, error) {
	unlock, err := s.begin(ctx, "MarkIMDbRatingsUnmatched")
	defer unlock()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, id := range ids {
		if r := s.findRating(userID, id); r != nil && r.TMDbID == 0 {
			r.UnmatchedAt = msPtr(&at)
			n++
			s.Writes++
		}
	}
	return n, nil
}

func (s *Store) MarkIMDbRatingMissing(ctx context.Context, userID, id primitive.ObjectID, since time.Time) (bool, error) {
	unlock, err := s.begin(ctx, "MarkIMDbRatingMissing")
	defer unlock()
	if err != nil {
		return false, err
	}
	r := s.findRating(userID, id)
	if r == nil || r.MissingSince != nil {
		return false, nil
	}
	r.MissingSince = msPtr(&since)
	s.Writes++
	return true, nil
}

func (s *Store) ClearIMDbRatingMissing(ctx context.Context, userID, id primitive.ObjectID) (bool, error) {
	unlock, err := s.begin(ctx, "ClearIMDbRatingMissing")
	defer unlock()
	if err != nil {
		return false, err
	}
	r := s.findRating(userID, id)
	if r == nil || r.MissingSince == nil {
		return false, nil
	}
	r.MissingSince = nil
	s.Writes++
	return true, nil
}

func (s *Store) ClearIMDbRatingMissingMarks(ctx context.Context, userID, generation primitive.ObjectID) (int, error) {
	unlock, err := s.begin(ctx, "ClearIMDbRatingMissingMarks")
	defer unlock()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range s.ratings {
		if r.UserID == userID && r.Generation == generation && r.MissingSince != nil {
			r.MissingSince = nil
			n++
			s.Writes++
		}
	}
	return n, nil
}

// DeleteMissingIMDbRating applies the real filter: exactly the mark the
// caller read.
func (s *Store) DeleteMissingIMDbRating(ctx context.Context, userID, id primitive.ObjectID, missingSince time.Time) (bool, error) {
	unlock, err := s.begin(ctx, "DeleteMissingIMDbRating")
	defer unlock()
	if err != nil {
		return false, err
	}
	for i, r := range s.ratings {
		if r.ID != id || r.UserID != userID {
			continue
		}
		if r.MissingSince == nil || !r.MissingSince.Equal(ms(missingSince)) {
			return false, nil
		}
		s.ratings = append(s.ratings[:i], s.ratings[i+1:]...)
		s.Writes++
		return true, nil
	}
	return false, nil
}

func (s *Store) ListIMDbRatingGenerations(ctx context.Context, userID primitive.ObjectID) ([]primitive.ObjectID, error) {
	unlock, err := s.begin(ctx, "ListIMDbRatingGenerations")
	defer unlock()
	if err != nil {
		return nil, err
	}
	seen := map[primitive.ObjectID]bool{}
	var gens []primitive.ObjectID
	for _, r := range s.ratings {
		if r.UserID == userID && !seen[r.Generation] {
			seen[r.Generation] = true
			gens = append(gens, r.Generation)
		}
	}
	sort.Slice(gens, func(i, j int) bool { return gens[i].Hex() < gens[j].Hex() })
	return gens, nil
}

func (s *Store) DeleteIMDbRatingGenerations(ctx context.Context, userID primitive.ObjectID, generations []primitive.ObjectID) (int, error) {
	unlock, err := s.begin(ctx, "DeleteIMDbRatingGenerations")
	defer unlock()
	if err != nil {
		return 0, err
	}
	named := map[primitive.ObjectID]bool{}
	for _, gen := range generations {
		named[gen] = true
	}
	return s.deleteRatings(func(r *models.IMDbRating) bool { return r.UserID == userID && named[r.Generation] }), nil
}

func (s *Store) deleteRatings(match func(*models.IMDbRating) bool) int {
	kept := s.ratings[:0]
	n := 0
	for _, r := range s.ratings {
		if match(r) {
			n++
			continue
		}
		kept = append(kept, r)
	}
	s.ratings = kept
	if n > 0 {
		s.Writes++
	}
	return n
}

func (s *Store) DistinctRatedTitles(ctx context.Context) ([]models.TitleRef, error) {
	unlock, err := s.begin(ctx, "DistinctRatedTitles")
	defer unlock()
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	var refs []models.TitleRef
	for _, r := range s.ratings {
		ref, ok := r.TitleRef()
		if !ok || seen[ref.Key()] {
			continue
		}
		seen[ref.Key()] = true
		refs = append(refs, ref)
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].Key() < refs[j].Key() })
	return refs, nil
}
