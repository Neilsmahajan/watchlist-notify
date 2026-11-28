package imdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseUserID(t *testing.T) {
	valid := map[string]string{
		"ur101082417":   "ur101082417",
		" ur101082417 ": "ur101082417",
		"https://www.imdb.com/user/ur101082417/ratings":                   "ur101082417",
		"https://www.imdb.com/user/ur101082417/ratings/?sort=user_rating": "ur101082417",
		"www.imdb.com/user/ur101082417/":                                  "ur101082417",
		"https://m.imdb.com/user/ur101082417/ratings":                     "ur101082417",
	}
	for input, want := range valid {
		if got, err := ParseUserID(input); err != nil || got != want {
			t.Errorf("ParseUserID(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
	for _, input := range []string{
		"",
		"ls042518938", // a list has no ratings
		"https://www.imdb.com/list/ls042518938/",
		"tt0133093",
		"ur1234",
		"https://example.com/user/ur101082417/ratings",
	} {
		if got, err := ParseUserID(input); !errors.Is(err, ErrInvalidSource) || got != "" {
			t.Errorf("ParseUserID(%q) = %q, %v; want ErrInvalidSource", input, got, err)
		}
	}
}

// ratedNode is one entry of the rated-titles search.
func ratedNode(id, typeID string, isSeries bool) string {
	return fmt.Sprintf(`{"title":{"id":%q,"titleType":{"id":%q,"isSeries":%t}}}`, id, typeID, isSeries)
}

func ratedPage(total int, cursor string, nodes ...string) response {
	edges := make([]string, len(nodes))
	for i, node := range nodes {
		edges[i] = `{"node":` + node + `}`
	}
	return response{body: fmt.Sprintf(
		`{"data":{"advancedTitleSearch":{"total":%d,"pageInfo":{"hasNextPage":%t,"endCursor":%q},"edges":[%s]}},"extensions":{"entitlements":{"fields":{"Query.advancedTitleSearch":"DENY"},"inUse":true}}}`,
		total, cursor != "", cursor, strings.Join(edges, ","),
	)}
}

// The fixture is a response recorded from IMDb for ur101082417, cut down to
// three entries. It carries the "entitlements … DENY" extension that every
// real answer has, which is not an error.
func TestFetchRatedTitlesReadsARecordedResponse(t *testing.T) {
	fake := newFakeIMDb(t, response{body: fixture(t, "ratings_page.json")})
	client, _ := fake.client()

	list, err := client.FetchRatedTitles(context.Background(), "ur101082417")
	if err != nil {
		t.Fatalf("FetchRatedTitles: %v", err)
	}
	want := List{
		SourceID: "ur101082417",
		Entries: []Entry{
			{IMDbID: "tt0903747", TypeID: "tvSeries", IsSeries: true},
			{IMDbID: "tt15435876", TypeID: "tvMiniSeries", IsSeries: true},
			{IMDbID: "tt33764258", TypeID: "movie"},
		},
		Total:    3,
		Complete: true,
	}
	// The order is IMDb's; compare as sets.
	got := map[string]Entry{}
	for _, e := range list.Entries {
		got[e.IMDbID] = e
	}
	for _, e := range want.Entries {
		if got[e.IMDbID] != e {
			t.Errorf("entry %s = %+v, want %+v", e.IMDbID, got[e.IMDbID], e)
		}
	}
	if len(list.Entries) != 3 || list.Total != 3 || !list.Complete {
		t.Errorf("list = %+v", list)
	}

	req := fake.requests[0]
	if got := req.Header.Get("X-Imdb-Client-Name"); got != "imdb-web-next" {
		t.Errorf("x-imdb-client-name = %q", got)
	}
	for _, part := range []string{"advancedTitleSearch(first: 250", "$after: String", "singleUserRatingConstraint", "userId: $user"} {
		if !strings.Contains(req.Query, part) {
			t.Errorf("query lacks %q: %s", part, req.Query)
		}
	}
	if !reflect.DeepEqual(req.Variables, map[string]any{"user": "ur101082417", "after": nil}) {
		t.Errorf("variables = %v", req.Variables)
	}
}

func TestFetchRatedTitlesFollowsPages(t *testing.T) {
	fake := newFakeIMDb(t,
		ratedPage(3, "c1", ratedNode("tt0000001", "movie", false), ratedNode("tt0000002", "tvSeries", true)),
		ratedPage(3, "", ratedNode("tt0000003", "tvEpisode", false)),
	)
	client, _ := fake.client()
	list, err := client.FetchRatedTitles(context.Background(), "ur101082417")
	if err != nil || !list.Complete || !reflect.DeepEqual(ids(list), []string{"tt0000001", "tt0000002", "tt0000003"}) {
		t.Fatalf("list = %+v, err = %v", list, err)
	}
	if got := fake.requests[1].Variables["after"]; got != "c1" {
		t.Errorf("second page after = %v, want c1", got)
	}
}

func TestFetchRatedTitlesCompleteness(t *testing.T) {
	tests := []struct {
		name  string
		pages []response
	}{
		{"total changed between pages", []response{
			ratedPage(3, "c1", ratedNode("tt0000001", "movie", false), ratedNode("tt0000002", "movie", false)),
			ratedPage(4, "", ratedNode("tt0000003", "movie", false)),
		}},
		{"fewer read than the total", []response{
			ratedPage(3, "", ratedNode("tt0000001", "movie", false), ratedNode("tt0000002", "movie", false)),
		}},
		{"a title twice", []response{
			ratedPage(3, "c1", ratedNode("tt0000001", "movie", false), ratedNode("tt0000002", "movie", false)),
			ratedPage(3, "", ratedNode("tt0000002", "movie", false)),
		}},
		{"an entry without an ID", []response{
			ratedPage(2, "", ratedNode("tt0000001", "movie", false), `{"title":null}`),
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := newFakeIMDb(t, tt.pages...)
			client, _ := fake.client()
			list, err := client.FetchRatedTitles(context.Background(), "ur101082417")
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if list.Complete {
				t.Errorf("list = %+v, want incomplete", list)
			}
		})
	}
}

// Recorded: a user whose ratings are private gets a FORBIDDEN client error.
func TestFetchRatedTitlesPrivateRatingsAreNotFound(t *testing.T) {
	fake := newFakeIMDb(t, response{body: fixture(t, "ratings_private.json")})
	client, _ := fake.client()
	_, err := client.FetchRatedTitles(context.Background(), "ur12345678")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	if n := fake.requestCount(); n != 1 {
		t.Errorf("requests = %d, want 1 (no retry)", n)
	}
}

// Recorded: a user ID that does not exist gets a retryable server error,
// which cannot be told from IMDb being down. It must not be reported as
// "make your ratings public".
func TestFetchRatedTitlesUnknownUserIsAFailure(t *testing.T) {
	body := fixture(t, "ratings_unknown_user.json")
	fake := newFakeIMDb(t, response{body: body}, response{body: body}, response{body: body})
	client, waits := fake.client()
	_, err := client.FetchRatedTitles(context.Background(), "ur999999999991")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "SERVICE_UNAVAILABLE_ERROR" || errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want an APIError SERVICE_UNAVAILABLE_ERROR", err)
	}
	if n := fake.requestCount(); n != defaultMaxAttempts {
		t.Errorf("requests = %d, want %d", n, defaultMaxAttempts)
	}
	if len(*waits) != defaultMaxAttempts-1 {
		t.Errorf("waits = %v", *waits)
	}
}

func TestFetchRatedTitlesRefusesTooManyAfterOnePage(t *testing.T) {
	fake := newFakeIMDb(t, ratedPage(MaxRatings+1, "c1", ratedNode("tt0000001", "movie", false)))
	client, _ := fake.client()
	_, err := client.FetchRatedTitles(context.Background(), "ur101082417")
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
	if n := fake.requestCount(); n != 1 {
		t.Errorf("requests = %d, want 1", n)
	}
}

func TestFetchRatedTitlesRejectsAListID(t *testing.T) {
	fake := newFakeIMDb(t)
	client, _ := fake.client()
	if _, err := client.FetchRatedTitles(context.Background(), "ls042518938"); !errors.Is(err, ErrInvalidSource) {
		t.Fatalf("err = %v", err)
	}
	if fake.requestCount() != 0 {
		t.Error("a request was made")
	}
}

// --- scores ---

// scoreRequest is the body of a persisted-query request.
type scoreRequest struct {
	OperationName string `json:"operationName"`
	Extensions    struct {
		PersistedQuery struct {
			Version    int    `json:"version"`
			SHA256Hash string `json:"sha256Hash"`
		} `json:"persistedQuery"`
	} `json:"extensions"`
	Variables struct {
		IDArray              []string `json:"idArray"`
		OtherUserID          string   `json:"otherUserId"`
		FetchOtherUserRating bool     `json:"fetchOtherUserRating"`
		Locale               string   `json:"locale"`
	} `json:"variables"`
}

func decodeScoreRequest(t *testing.T, r recorded) scoreRequest {
	t.Helper()
	var req scoreRequest
	if err := json.Unmarshal(r.Body, &req); err != nil {
		t.Fatalf("request body: %v", err)
	}
	return req
}

func scored(id string, value int, date string) string {
	return fmt.Sprintf(`{"id":%q,"otherUserRating":{"date":%q,"value":%d}}`, id, date, value)
}

func scoresPage(titles ...string) response {
	return response{body: `{"data":{"titles":[` + strings.Join(titles, ",") + `]}}`}
}

// The fixture is a response recorded from IMDb for three titles
// ur101082417 rated and one that does not exist.
func TestFetchUserRatingsReadsARecordedResponse(t *testing.T) {
	fake := newFakeIMDb(t, response{body: fixture(t, "scores_page.json")})
	client, _ := fake.client()

	asked := []string{"tt33764258", "tt34206385", "tt22084616", "tt0000000"}
	got, err := client.FetchUserRatings(context.Background(), "ur101082417", asked)
	if err != nil {
		t.Fatalf("FetchUserRatings: %v", err)
	}
	want := map[string]UserRating{
		"tt33764258": {Score: 7, RatedAt: time.Date(2026, 7, 18, 20, 25, 17, 958e6, time.UTC)},
		"tt34206385": {Score: 7, RatedAt: time.Date(2026, 10, 11, 19, 55, 34, 623e6, time.UTC)},
		"tt22084616": {Score: 7, RatedAt: time.Date(2026, 8, 29, 3, 54, 50, 820e6, time.UTC)},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ratings =\n%v\nwant\n%v", got, want)
	}

	req := decodeScoreRequest(t, fake.requests[0])
	if req.OperationName != "PersonalizedUserData" || req.Extensions.PersistedQuery.SHA256Hash != scoreQueryHash || req.Extensions.PersistedQuery.Version != 1 {
		t.Errorf("request = %+v", req)
	}
	if !reflect.DeepEqual(req.Variables.IDArray, asked) || req.Variables.OtherUserID != "ur101082417" || !req.Variables.FetchOtherUserRating {
		t.Errorf("variables = %+v", req.Variables)
	}
	if fake.requests[0].Query != "" {
		t.Errorf("a persisted query sends no query text, sent %q", fake.requests[0].Query)
	}
}

func TestFetchUserRatingsKeepsOnlyWellFormedScores(t *testing.T) {
	const date = "2024-11-25T17:51:29.428Z"
	tests := []struct {
		name  string
		title string
		keep  bool
	}{
		{"a score of 1", scored("tt0000001", 1, date), true},
		{"a score of 10", scored("tt0000001", 10, date), true},
		{"a score of 0", scored("tt0000001", 0, date), false},
		{"a score of 11", scored("tt0000001", 11, date), false},
		{"no date", `{"id":"tt0000001","otherUserRating":{"value":8}}`, false},
		{"a date that is not one", scored("tt0000001", 8, "yesterday"), false},
		{"no rating", `{"id":"tt0000001","otherUserRating":null}`, false},
		{"a title that was not asked about", scored("tt0000009", 8, date), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := newFakeIMDb(t, scoresPage(tt.title))
			client, _ := fake.client()
			got, err := client.FetchUserRatings(context.Background(), "ur101082417", []string{"tt0000001"})
			if err != nil {
				t.Fatal(err)
			}
			if _, kept := got["tt0000001"]; kept != tt.keep || len(got) > 1 {
				t.Errorf("ratings = %v, want kept=%v", got, tt.keep)
			}
		})
	}
}

func TestFetchUserRatingsAsksInBatchesOf250(t *testing.T) {
	var asked []string
	for i := 1; i <= 251; i++ {
		asked = append(asked, fmt.Sprintf("tt%07d", i))
	}
	// Repeats and IDs that are not title IDs are not sent.
	asked = append(asked, "tt0000001", "nm0000206")

	fake := newFakeIMDb(t,
		scoresPage(scored("tt0000001", 9, "2024-01-02T03:04:05Z")),
		scoresPage(scored("tt0000251", 4, "2024-01-02T03:04:05Z")),
	)
	client, _ := fake.client()
	got, err := client.FetchUserRatings(context.Background(), "ur101082417", asked)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["tt0000001"].Score != 9 || got["tt0000251"].Score != 4 {
		t.Errorf("ratings = %v", got)
	}
	first, second := decodeScoreRequest(t, fake.requests[0]), decodeScoreRequest(t, fake.requests[1])
	if len(first.Variables.IDArray) != 250 || !reflect.DeepEqual(second.Variables.IDArray, []string{"tt0000251"}) {
		t.Errorf("batches of %d and %v", len(first.Variables.IDArray), second.Variables.IDArray)
	}
}

func TestFetchUserRatingsErrors(t *testing.T) {
	serverError := response{body: `{"errors":[{"extensions":{"code":"INTERNAL","errorType":"SERVER","isRetryable":false}}],"data":{"titles":[{"id":"tt0000001","otherUserRating":null}]}}`}
	tests := []struct {
		name      string
		responses []response
		want      error
		requests  int
	}{
		// Recorded: IMDb retired the hash.
		{"persisted query retired", []response{{body: fixture(t, "scores_query_outdated.json")}}, ErrScoreQueryOutdated, 1},
		// Recorded: the user's ratings are private.
		{"ratings private", []response{{body: fixture(t, "scores_private.json")}}, ErrNotFound, 1},
		{"a field failed", []response{serverError}, nil, 1},
		{"no titles at all", []response{{body: `{"data":{"titles":null}}`}}, nil, 1},
		{"server error, retried", []response{{status: 503}, {status: 503}, {status: 503}}, nil, 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := newFakeIMDb(t, tt.responses...)
			client, _ := fake.client()
			got, err := client.FetchUserRatings(context.Background(), "ur101082417", []string{"tt0000001"})
			if err == nil || len(got) != 0 {
				t.Fatalf("ratings = %v, err = %v; want an error and nothing", got, err)
			}
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
			if tt.want == nil && (errors.Is(err, ErrNotFound) || errors.Is(err, ErrScoreQueryOutdated)) {
				t.Errorf("err = %v, want a plain failure", err)
			}
			if n := fake.requestCount(); n != tt.requests {
				t.Errorf("requests = %d, want %d", n, tt.requests)
			}
		})
	}
}

func TestFetchUserRatingsKeepsEarlierBatchesWhenALaterOneFails(t *testing.T) {
	var asked []string
	for i := 1; i <= 260; i++ {
		asked = append(asked, fmt.Sprintf("tt%07d", i))
	}
	fake := newFakeIMDb(t,
		scoresPage(scored("tt0000001", 9, "2024-01-02T03:04:05Z")),
		response{body: fixture(t, "scores_query_outdated.json")},
	)
	client, _ := fake.client()
	got, err := client.FetchUserRatings(context.Background(), "ur101082417", asked)
	if !errors.Is(err, ErrScoreQueryOutdated) || len(got) != 1 {
		t.Fatalf("ratings = %v, err = %v", got, err)
	}
}

// TestRealIMDbRatings reads a real user's ratings from IMDb, read-only, and
// prints counts. It makes about four requests, so it runs only when asked:
//
//	IMDB_RATINGS_LIVE=ur101082417 go test ./internal/providers/imdb -run TestRealIMDbRatings -v
func TestRealIMDbRatings(t *testing.T) {
	userID := os.Getenv("IMDB_RATINGS_LIVE")
	if userID == "" {
		t.Skip("set IMDB_RATINGS_LIVE to a public IMDb user ID to read their ratings from IMDb")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	client := New()

	list, err := client.FetchRatedTitles(ctx, userID)
	if err != nil {
		t.Fatalf("FetchRatedTitles: %v", err)
	}
	types := map[string]int{}
	for _, e := range list.Entries {
		types[e.TypeID]++
	}
	ratings, err := client.FetchUserRatings(ctx, userID, ids(list))
	if err != nil {
		t.Fatalf("FetchUserRatings: %v", err)
	}
	scores := map[int]int{}
	for _, r := range ratings {
		scores[r.Score]++
	}
	t.Logf("total=%d read=%d complete=%v types=%v scored=%d scores=%v",
		list.Total, len(list.Entries), list.Complete, types, len(ratings), scores)
}
