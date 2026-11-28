package imdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// A user's ratings are read in two steps, both from the endpoint the list
// reads use:
//
//  1. FetchRatedTitles pages through a title search constrained to the
//     titles the user rated, 250 at a time. It says which titles, not the
//     score: the search has no field for another user's rating.
//  2. FetchUserRatings asks for the user's score and the date they gave it,
//     250 titles per request, through the query IMDb's own ratings page uses.
//
// A user with 344 ratings costs four requests.

// MaxRatings is the most ratings FetchRatedTitles reads. A user with more is
// ErrTooLarge after the first page: reading them every day would be more load
// on IMDb than this service means to put on it (see the package comment).
const MaxRatings = 5000

// ratedTitlesQuery lists the titles a user rated. The search answers with an
// "entitlements" extension that reads DENY for advancedTitleSearch; it returns
// the data all the same, and the extension is not an error.
const ratedTitlesQuery = `query($user: ID!, $after: String) { advancedTitleSearch(first: 250, after: $after, constraints: { singleUserRatingConstraint: { filterType: INCLUDE, userId: $user } }) { total pageInfo { hasNextPage endCursor } edges { node { title { id titleType { id isSeries } } } } } }`

// The score query is a persisted query: IMDb's web client sends only its
// hash, and the endpoint runs the query it has stored under that hash. IMDb
// can retire a hash whenever it ships a new web client. When it does, every
// request answers PERSISTED_QUERY_NOT_FOUND, FetchUserRatings returns
// ErrScoreQueryOutdated, and nothing a user stored is removed (a fetch without
// scores is never complete).
//
// To capture the current hash: sign in to imdb.com, open
// https://www.imdb.com/user/<your ur…>/ratings with the browser's developer
// tools on the Network tab, and find the POST to api.graphql.imdb.com whose
// operationName is "PersonalizedUserData". Its extensions.persistedQuery
// .sha256Hash is the value for this constant; check that its variables still
// take idArray, otherUserId and fetchOtherUserRating.
const (
	scoreQueryOperation = "PersonalizedUserData"
	scoreQueryHash      = "7c4e0771d67f21fc27fd44fc46d49cc589225a9c5e63e51cc0b8d42f39ee99cc"
	// scoreBatchSize is the most titles one score request asks about.
	scoreBatchSize = 250
)

// ErrScoreQueryOutdated means IMDb no longer recognises the persisted query
// that reads a user's scores: scoreQueryHash must be captured again.
var ErrScoreQueryOutdated = errors.New("imdb: the persisted query for user ratings is no longer recognised")

var userIDPattern = regexp.MustCompile(`^ur\d{5,12}$`)

// ParseUserID extracts an IMDb user ID from what a user typed or pasted: a
// bare user ID (ur101082417) or an imdb.com URL with one in its path, such as
// https://www.imdb.com/user/ur101082417/ratings. A list ID or a list URL is
// ErrInvalidSource: ratings belong to a user, not a list.
func ParseUserID(input string) (string, error) {
	id, err := ParseSource(input)
	if err != nil || !userIDPattern.MatchString(id) {
		return "", ErrInvalidSource
	}
	return id, nil
}

// FetchRatedTitles reads the IDs of every title the user rated, page by page,
// with the same completeness rules as FetchList: the List is Complete only
// when every page arrived, the total did not change, no title came twice and
// the count adds up.
//
// A user whose ratings are private is ErrNotFound. A user ID that does not
// exist is not: IMDb answers it with a retryable server error, so it ends as
// an *APIError after the client's retries. A user with more than MaxRatings
// ratings is ErrTooLarge.
func (c *Client) FetchRatedTitles(ctx context.Context, userID string) (List, error) {
	if !userIDPattern.MatchString(userID) {
		return List{SourceID: userID}, ErrInvalidSource
	}
	return c.fetchAll(ctx, source{
		query:    ratedTitlesQuery,
		variable: "user",
		root:     "advancedTitleSearch",
		flat:     true,
		maxTotal: MaxRatings,
	}, userID)
}

// UserRating is a user's own rating of one title.
type UserRating struct {
	Score   int       // 1 to 10
	RatedAt time.Time // UTC
}

// FetchUserRatings reads the user's score and rating date for each of ids,
// scoreBatchSize titles per request, one request after another.
//
// A title is in the result only when IMDb returned a score from 1 to 10 and a
// date for it. One that is missing was not rated by the user (any more), or
// its rating could not be read; the caller cannot tell which, and must not
// conclude anything from it.
//
// On an error the result holds the batches read before it. A user whose
// ratings are private is ErrNotFound; a retired persisted query is
// ErrScoreQueryOutdated.
func (c *Client) FetchUserRatings(ctx context.Context, userID string, ids []string) (map[string]UserRating, error) {
	ratings := make(map[string]UserRating, len(ids))
	if !userIDPattern.MatchString(userID) {
		return ratings, ErrInvalidSource
	}
	var valid []string
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if ValidTitleID(id) && !seen[id] {
			seen[id] = true
			valid = append(valid, id)
		}
	}
	for start := 0; start < len(valid); start += scoreBatchSize {
		batch := valid[start:min(start+scoreBatchSize, len(valid))]
		if err := c.fetchScores(ctx, userID, batch, ratings); err != nil {
			return ratings, err
		}
	}
	return ratings, nil
}

type persistedQueryRequest struct {
	OperationName string         `json:"operationName"`
	Extensions    map[string]any `json:"extensions"`
	Variables     map[string]any `json:"variables"`
}

type scoredTitle struct {
	ID              string `json:"id"`
	OtherUserRating *struct {
		Date  string `json:"date"`
		Value int    `json:"value"`
	} `json:"otherUserRating"`
}

// fetchScores asks for one batch and adds what it read to into.
func (c *Client) fetchScores(ctx context.Context, userID string, batch []string, into map[string]UserRating) error {
	body, err := json.Marshal(persistedQueryRequest{
		OperationName: scoreQueryOperation,
		Extensions: map[string]any{
			"persistedQuery": map[string]any{"version": 1, "sha256Hash": scoreQueryHash},
		},
		// The persisted query declares every one of these variables. Only
		// the user's rating is read from the answer; the location is there
		// because the query also asks where a title is showing, which this
		// client ignores.
		Variables: map[string]any{
			"locale":               "en-US",
			"idArray":              batch,
			"includeUserData":      false,
			"includeWatchedData":   false,
			"location":             map[string]any{"postalCodeLocation": map[string]any{"country": "US", "postalCode": "27701"}},
			"otherUserId":          userID,
			"fetchOtherUserRating": true,
		},
	})
	if err != nil {
		return fmt.Errorf("imdb: encode request: %w", err)
	}
	asked := make(map[string]bool, len(batch))
	for _, id := range batch {
		asked[id] = true
	}
	var titles []scoredTitle
	err = c.post(ctx, body, func(decoded graphQLResponse) error {
		var err error
		titles, err = scoresOf(decoded)
		return err
	})
	if err != nil {
		return err
	}
	for _, t := range titles {
		if !asked[t.ID] || t.OtherUserRating == nil {
			continue
		}
		score := t.OtherUserRating.Value
		ratedAt, err := time.Parse(time.RFC3339Nano, t.OtherUserRating.Date)
		if score < 1 || score > 10 || err != nil {
			continue
		}
		into[t.ID] = UserRating{Score: score, RatedAt: ratedAt.UTC()}
	}
	return nil
}

// scoresOf takes the titles out of a score response.
func scoresOf(decoded graphQLResponse) ([]scoredTitle, error) {
	for _, e := range decoded.Errors {
		switch strings.ToUpper(e.Extensions.Code) {
		case "PERSISTED_QUERY_NOT_FOUND", "PERSISTED_QUERY_NOT_SUPPORTED":
			return nil, ErrScoreQueryOutdated
		case "FORBIDDEN":
			// "Ratings data fetch permission denied", once per title: the
			// user made their ratings private since the search read them.
			return nil, ErrNotFound
		}
	}
	if len(decoded.Errors) > 0 {
		// Some field could not be resolved; the batch is not used.
		return nil, graphQLFailure(decoded.Errors)
	}
	raw := decoded.Data["titles"]
	if len(raw) == 0 || string(raw) == "null" {
		return nil, &decodeError{errors.New("no titles in the response")}
	}
	var titles []scoredTitle
	if err := json.Unmarshal(raw, &titles); err != nil {
		return nil, &decodeError{err}
	}
	return titles, nil
}
