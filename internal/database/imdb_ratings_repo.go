package database

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/neilsmahajan/watchlist-notify/internal/models"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// The imdb_ratings collection: one document per user and IMDb title they
// rated. Only the ratings sync writes it, apart from the unlink, which
// deletes a user's rows. Every write is scoped by user_id, and the ones that
// mark or remove carry their safety condition in the filter, like the IMDb
// list sync's writes (watchlist_sync_repo.go).

// generationValue is the value a filter matches a row's generation by: the
// zero generation is an absent field, which a nil matches.
func generationValue(gen primitive.ObjectID) any {
	if gen.IsZero() {
		return nil
	}
	return gen
}

// unmatchedTMDb matches a rating that is not linked to a TMDb title yet.
var unmatchedTMDb = bson.A{
	bson.M{"tmdb_id": nil}, // missing or null
	bson.M{"tmdb_id": 0},
}

// ListIMDbRatings returns the user's stored ratings of one link generation,
// by IMDb ID. Rows of other generations are leftovers of an earlier link,
// waiting to be deleted, and are never returned.
func (s *service) ListIMDbRatings(ctx context.Context, userID, generation primitive.ObjectID) ([]*models.IMDbRating, error) {
	coll := s.db.Database(databaseName).Collection(collRatings)
	cursor, err := coll.Find(ctx, bson.M{"user_id": userID, "generation": generationValue(generation)},
		options.Find().SetSort(bson.D{{Key: "imdb_id", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var rows []*models.IMDbRating
	if err := cursor.All(ctx, &rows); err != nil {
		return nil, err
	}
	return rows, nil
}

// InsertIMDbRatings inserts new rows in one unordered batch and returns the
// ones that were inserted. Each row carries its link generation. A row the
// unique index on (user_id, generation, imdb_id) refuses is one that is already stored: it is left out of the result and is
// not an error. Any other failure is returned with the rows that did go in.
func (s *service) InsertIMDbRatings(ctx context.Context, rows []*models.IMDbRating) ([]*models.IMDbRating, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	docs := make([]any, len(rows))
	for i, row := range rows {
		if row.UserID.IsZero() || row.IMDbID == "" {
			return nil, fmt.Errorf("rating %d: user and IMDb ID are required", i)
		}
		row.ID = primitive.NewObjectID()
		docs[i] = row
	}
	coll := s.db.Database(databaseName).Collection(collRatings)
	_, err := coll.InsertMany(ctx, docs, options.InsertMany().SetOrdered(false))
	if err == nil {
		return rows, nil
	}
	var bulkErr mongo.BulkWriteException
	if !errors.As(err, &bulkErr) || bulkErr.WriteConcernError != nil {
		return nil, err
	}
	failed := make(map[int]bool, len(bulkErr.WriteErrors))
	var firstErr error
	for _, writeErr := range bulkErr.WriteErrors {
		failed[writeErr.Index] = true
		if writeErr.Code != duplicateKeyCode && firstErr == nil {
			firstErr = fmt.Errorf("insert rating: %s", writeErr.Message)
		}
	}
	inserted := make([]*models.IMDbRating, 0, len(rows)-len(failed))
	for i, row := range rows {
		if !failed[i] {
			inserted = append(inserted, row)
		}
	}
	return inserted, firstErr
}

// UpdateIMDbRatingScores sets new scores and dates on the user's rows, in one
// batch, and reports how many rows matched.
func (s *service) UpdateIMDbRatingScores(ctx context.Context, userID primitive.ObjectID, scores []models.IMDbRatingScore, at time.Time) (int, error) {
	if len(scores) == 0 {
		return 0, nil
	}
	ops := make([]mongo.WriteModel, len(scores))
	for i, sc := range scores {
		ops[i] = mongo.NewUpdateOneModel().
			SetFilter(bson.M{"_id": sc.ID, "user_id": userID}).
			SetUpdate(bson.M{"$set": bson.M{"score": sc.Score, "rated_at": sc.RatedAt, "updated_at": at}})
	}
	coll := s.db.Database(databaseName).Collection(collRatings)
	res, err := coll.BulkWrite(ctx, ops, options.BulkWrite().SetOrdered(false))
	if res == nil {
		return 0, err
	}
	return int(res.MatchedCount), err
}

// MatchIMDbRatings links rows to their TMDb titles, in one batch, and reports
// how many it linked. A row is linked only if it still has no TMDb title and
// still has the IMDb ID it was matched by.
func (s *service) MatchIMDbRatings(ctx context.Context, userID primitive.ObjectID, matches []models.IMDbRatingMatch, at time.Time) (int, error) {
	if len(matches) == 0 {
		return 0, nil
	}
	ops := make([]mongo.WriteModel, len(matches))
	for i, m := range matches {
		ops[i] = mongo.NewUpdateOneModel().
			SetFilter(bson.M{"_id": m.ID, "user_id": userID, "imdb_id": m.IMDbID, "$or": unmatchedTMDb}).
			SetUpdate(bson.M{
				"$set":   bson.M{"media_type": m.Ref.MediaType, "tmdb_id": m.Ref.TMDbID, "updated_at": at},
				"$unset": bson.M{"unmatched_at": ""},
			})
	}
	coll := s.db.Database(databaseName).Collection(collRatings)
	res, err := coll.BulkWrite(ctx, ops, options.BulkWrite().SetOrdered(false))
	if res == nil {
		return 0, err
	}
	return int(res.ModifiedCount), err
}

// MarkIMDbRatingsUnmatched records that TMDb has no film or show for these
// rows, so they are not asked about again for a week. Rows that were matched
// meanwhile are left alone. It reports how many were marked.
func (s *service) MarkIMDbRatingsUnmatched(ctx context.Context, userID primitive.ObjectID, ids []primitive.ObjectID, at time.Time) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	coll := s.db.Database(databaseName).Collection(collRatings)
	res, err := coll.UpdateMany(ctx, bson.M{
		"_id":     bson.M{"$in": ids},
		"user_id": userID,
		"$or":     unmatchedTMDb,
	}, bson.M{"$set": bson.M{"unmatched_at": at}})
	if err != nil {
		return 0, err
	}
	return int(res.MatchedCount), nil
}

// MarkIMDbRatingMissing sets missing_since on a row that has none: the first
// strike. A row that is already marked keeps its first mark.
func (s *service) MarkIMDbRatingMissing(ctx context.Context, userID, id primitive.ObjectID, since time.Time) (bool, error) {
	coll := s.db.Database(databaseName).Collection(collRatings)
	res, err := coll.UpdateOne(ctx, bson.M{
		"_id":           id,
		"user_id":       userID,
		"missing_since": nil,
	}, bson.M{"$set": bson.M{"missing_since": since}})
	if err != nil {
		return false, err
	}
	return res.MatchedCount == 1, nil
}

// ClearIMDbRatingMissing removes a row's mark. It reports whether it had one.
func (s *service) ClearIMDbRatingMissing(ctx context.Context, userID, id primitive.ObjectID) (bool, error) {
	coll := s.db.Database(databaseName).Collection(collRatings)
	res, err := coll.UpdateOne(ctx, bson.M{
		"_id":           id,
		"user_id":       userID,
		"missing_since": bson.M{"$ne": nil},
	}, bson.M{"$unset": bson.M{"missing_since": ""}})
	if err != nil {
		return false, err
	}
	return res.MatchedCount == 1, nil
}

// ClearIMDbRatingMissingMarks removes every mark from the user's rows of a
// generation and reports how many had one. Linking clears them all, so both
// strikes against a row always come from reads made for the link in force.
func (s *service) ClearIMDbRatingMissingMarks(ctx context.Context, userID, generation primitive.ObjectID) (int, error) {
	coll := s.db.Database(databaseName).Collection(collRatings)
	res, err := coll.UpdateMany(ctx, bson.M{
		"user_id":       userID,
		"generation":    generationValue(generation),
		"missing_since": bson.M{"$ne": nil},
	}, bson.M{"$unset": bson.M{"missing_since": ""}})
	if err != nil {
		return 0, err
	}
	return int(res.ModifiedCount), nil
}

// DeleteMissingIMDbRating removes a row on its second strike, and only if it
// still carries exactly the mark the caller read: a row that was read again
// (and unmarked) or marked afresh since stays.
func (s *service) DeleteMissingIMDbRating(ctx context.Context, userID, id primitive.ObjectID, missingSince time.Time) (bool, error) {
	coll := s.db.Database(databaseName).Collection(collRatings)
	res, err := coll.DeleteOne(ctx, bson.M{
		"_id":           id,
		"user_id":       userID,
		"missing_since": missingSince,
	})
	if err != nil {
		return false, err
	}
	return res.DeletedCount == 1, nil
}

// ListIMDbRatingGenerations returns the link generations the user has rows
// of, the zero generation standing for rows without one.
func (s *service) ListIMDbRatingGenerations(ctx context.Context, userID primitive.ObjectID) ([]primitive.ObjectID, error) {
	coll := s.db.Database(databaseName).Collection(collRatings)
	cursor, err := coll.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.M{"user_id": userID}}},
		{{Key: "$group", Value: bson.M{"_id": "$generation"}}}, // null when absent
		{{Key: "$sort", Value: bson.M{"_id": 1}}},
	})
	if err != nil {
		return nil, err
	}
	var rows []struct {
		ID *primitive.ObjectID `bson:"_id"`
	}
	if err := cursor.All(ctx, &rows); err != nil {
		return nil, err
	}
	gens := make([]primitive.ObjectID, len(rows))
	for i, row := range rows {
		if row.ID != nil {
			gens[i] = *row.ID
		}
	}
	return gens, nil
}

// DeleteIMDbRatingGenerations removes the user's rows of exactly these
// generations and reports how many there were. The zero generation matches
// rows without one. Callers name the generations they mean to remove,
// never "all" or "all but": a Go deadline does not stop a delete the server
// already has, so one that runs late, after a relink, must not match the new
// link's rows.
func (s *service) DeleteIMDbRatingGenerations(ctx context.Context, userID primitive.ObjectID, generations []primitive.ObjectID) (int, error) {
	if len(generations) == 0 {
		return 0, nil
	}
	in := make(bson.A, len(generations))
	for i, gen := range generations {
		in[i] = generationValue(gen) // nil matches an absent field
	}
	coll := s.db.Database(databaseName).Collection(collRatings)
	res, err := coll.DeleteMany(ctx, bson.M{"user_id": userID, "generation": bson.M{"$in": in}})
	if err != nil {
		return 0, err
	}
	return int(res.DeletedCount), nil
}

// DistinctRatedTitles returns every TMDb title some user rated, for the
// availability refresh. Rows not matched yet are left out.
func (s *service) DistinctRatedTitles(ctx context.Context) ([]models.TitleRef, error) {
	coll := s.db.Database(databaseName).Collection(collRatings)
	cursor, err := coll.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.M{"tmdb_id": bson.M{"$gt": 0}}}},
		{{Key: "$group", Value: bson.M{"_id": bson.M{"media_type": "$media_type", "tmdb_id": "$tmdb_id"}}}},
	})
	if err != nil {
		return nil, err
	}
	var rows []struct {
		ID struct {
			MediaType string `bson:"media_type"`
			TMDbID    int    `bson:"tmdb_id"`
		} `bson:"_id"`
	}
	if err := cursor.All(ctx, &rows); err != nil {
		return nil, err
	}
	refs := make([]models.TitleRef, 0, len(rows))
	for _, row := range rows {
		if row.ID.MediaType != models.MediaTypeMovie && row.ID.MediaType != models.MediaTypeTV {
			continue
		}
		refs = append(refs, models.TitleRef{MediaType: row.ID.MediaType, TMDbID: row.ID.TMDbID})
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].Key() < refs[j].Key() })
	return refs, nil
}
