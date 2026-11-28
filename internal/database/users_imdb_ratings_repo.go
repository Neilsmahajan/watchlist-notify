package database

import (
	"context"
	"errors"
	"time"

	"github.com/neilsmahajan/watchlist-notify/internal/models"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// The link to a user's IMDb ratings, on the user document. It mirrors the
// link to an IMDb list (users_imdb_repo.go) with its own fields, so the two
// are throttled, locked out and unlinked independently.

// ClaimIMDbRatingsAttempt records that a read of the user's IMDb ratings
// starts now, unless one started less than minGap ago. It reports whether the
// caller may read. Like ClaimIMDbAttempt it is one atomic update, so two
// runs, or a run and a link request, cannot both read.
func (s *service) ClaimIMDbRatingsAttempt(ctx context.Context, userID primitive.ObjectID, now time.Time, minGap time.Duration) (bool, error) {
	collection := s.db.Database(databaseName).Collection(collUsers)
	res, err := collection.UpdateOne(ctx, bson.M{
		"_id": userID,
		"$or": notAttemptedSinceOn(fieldIMDbRatingsAttemptAt, now.Add(-minGap)),
	}, bson.M{"$set": bson.M{fieldIMDbRatingsAttemptAt: now}})
	if err != nil {
		return false, err
	}
	return res.MatchedCount == 1, nil
}

// LinkIMDbRatings stores the user's link to their IMDb ratings, replacing any
// earlier one.
func (s *service) LinkIMDbRatings(ctx context.Context, userID primitive.ObjectID, link models.IMDbRatingsLink) error {
	collection := s.db.Database(databaseName).Collection(collUsers)
	res, err := collection.UpdateOne(ctx, bson.M{"_id": userID}, bson.M{
		"$set": bson.M{"imdb_ratings": link, "updated_at": time.Now()},
	})
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		return ErrUserNotFound
	}
	return nil
}

// GetIMDbRatingsLink returns the user's ratings link as stored right now, or
// nil when there is none. A worker run reads it after claiming its read, to
// learn which link its lease covers.
func (s *service) GetIMDbRatingsLink(ctx context.Context, userID primitive.ObjectID) (*models.IMDbRatingsLink, error) {
	collection := s.db.Database(databaseName).Collection(collUsers)
	var doc struct {
		Link *models.IMDbRatingsLink `bson:"imdb_ratings"`
	}
	err := collection.FindOne(ctx, bson.M{"_id": userID},
		options.FindOne().SetProjection(bson.M{"imdb_ratings": 1})).Decode(&doc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if doc.Link == nil || doc.Link.IMDbUserID == "" {
		return nil, nil
	}
	return doc.Link, nil
}

// UpdateIMDbRatingsLink stores the outcome of a read, but only if the link is
// still the one the read was for: the same IMDb user and generation, linked
// at the same moment. It reports false when the user unlinked or linked again
// meanwhile.
func (s *service) UpdateIMDbRatingsLink(ctx context.Context, userID primitive.ObjectID, link models.IMDbRatingsLink) (bool, error) {
	collection := s.db.Database(databaseName).Collection(collUsers)
	res, err := collection.UpdateOne(ctx, bson.M{
		"_id":                       userID,
		"imdb_ratings.imdb_user_id": link.IMDbUserID,
		"imdb_ratings.linked_at":    link.LinkedAt,
		"imdb_ratings.generation":   generationValue(link.Generation),
	}, bson.M{"$set": bson.M{"imdb_ratings": link}})
	if err != nil {
		return false, err
	}
	return res.MatchedCount == 1, nil
}

// UnlinkIMDbRatings removes the ratings link, unless a read of the ratings
// was claimed less than lockout ago. It reports whether it did. The refusal
// is part of the atomic update, for the reason given at UnlinkIMDb: a run
// that claimed its read a moment ago may be writing the user's ratings, and
// relies on the link not changing for as long as its lease lasts.
//
// In the same update the unlink takes the lockout itself: it sets
// imdb_ratings_attempt_at to now, as a claim would. No link request can then
// claim a read, store a link and write rows for lockout, which is the time
// the caller has to delete the stored ratings without deleting a new link's.
// The stored ratings are not touched here.
func (s *service) UnlinkIMDbRatings(ctx context.Context, userID primitive.ObjectID, now time.Time, lockout time.Duration) (bool, error) {
	collection := s.db.Database(databaseName).Collection(collUsers)
	res, err := collection.UpdateOne(ctx, bson.M{
		"_id": userID,
		"$or": notAttemptedSinceOn(fieldIMDbRatingsAttemptAt, now.Add(-lockout)),
	}, bson.M{
		"$unset": bson.M{"imdb_ratings": ""},
		"$set":   bson.M{"updated_at": time.Now(), fieldIMDbRatingsAttemptAt: now},
	})
	if err != nil {
		return false, err
	}
	return res.MatchedCount == 1, nil
}

// ListIMDbRatingsLinkedUsers returns the users with linked ratings whose last
// read started at or before attemptedBefore (or never), longest wait first.
func (s *service) ListIMDbRatingsLinkedUsers(ctx context.Context, attemptedBefore time.Time) ([]*models.User, error) {
	collection := s.db.Database(databaseName).Collection(collUsers)
	cursor, err := collection.Find(ctx, bson.M{
		"imdb_ratings.imdb_user_id": bson.M{"$gt": ""},
		"$or":                       notAttemptedSinceOn(fieldIMDbRatingsAttemptAt, attemptedBefore),
	}, options.Find().SetSort(bson.D{{Key: fieldIMDbRatingsAttemptAt, Value: 1}, {Key: "_id", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var users []*models.User
	if err := cursor.All(ctx, &users); err != nil {
		return nil, err
	}
	return users, nil
}
