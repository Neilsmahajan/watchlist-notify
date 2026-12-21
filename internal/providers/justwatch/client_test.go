package justwatch

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

const killBillPage = `{"data":{"popularTitles":{"edges":[
 {"node":{"content":{"externalIds":{"tmdbId":"393"}},"offers":[{"monetizationType":"FLATRATE","package":{"packageId":337}}]}},
 {"node":{"content":{"externalIds":{"tmdbId":"24"}},"offers":[
   {"monetizationType":"FLATRATE","package":{"packageId":2528}},
   {"monetizationType":"ADS","package":{"packageId":73}},
   {"monetizationType":"FREE","package":{"packageId":538}},
   {"monetizationType":"RENT","package":{"packageId":2}},
   {"monetizationType":"BUY","package":{"packageId":337}}]}}
]}}}`

func serve(t *testing.T, status int, body string, check func(vars map[string]any)) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Variables map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if check != nil {
			check(req.Variables)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return New(WithURL(srv.URL))
}

func TestStreamingProvidersMatchesOnTMDbID(t *testing.T) {
	c := serve(t, http.StatusOK, killBillPage, func(vars map[string]any) {
		if vars["q"] != "Kill Bill: Vol. 1" || vars["country"] != "US" {
			t.Errorf("variables = %v", vars)
		}
		if !reflect.DeepEqual(vars["types"], []any{"MOVIE"}) {
			t.Errorf("types = %v, want [MOVIE]", vars["types"])
		}
	})

	ids, found, err := c.StreamingProviders(context.Background(), "movie", 24, "Kill Bill: Vol. 1", "US")
	if err != nil || !found {
		t.Fatalf("found = %v, err = %v", found, err)
	}
	// Streaming offers only: the Disney+ entry is a purchase, and the first
	// hit is a different film.
	if want := map[int]bool{2528: true, 73: true, 538: true}; !reflect.DeepEqual(ids, want) {
		t.Errorf("ids = %v, want %v", ids, want)
	}
}

func TestOffersCarryTheProvidersPage(t *testing.T) {
	c := serve(t, http.StatusOK, `{"data":{"popularTitles":{"edges":[
 {"node":{"content":{"externalIds":{"tmdbId":"24"}},"offers":[
   {"monetizationType":"ADS","standardWebURL":"https://tubitv.com/movies/1","package":{"packageId":73}},
   {"monetizationType":"RENT","standardWebURL":"https://tv.apple.com/us/movie/x?at=1","package":{"packageId":2}},
   {"monetizationType":"ADS","standardWebURL":"https://www.justwatch.com","package":{"packageId":2618}},
   {"monetizationType":"ADS","standardWebURL":"javascript:alert(1)//x","package":{"packageId":9}},
   {"monetizationType":"FREE","standardWebURL":null,"package":{"packageId":538}}]}}
]}}}`, nil)
	offers, found, err := c.Offers(context.Background(), "movie", 24, "Kill Bill: Vol. 1", "US")
	if err != nil || !found {
		t.Fatalf("found = %v, err = %v", found, err)
	}
	want := []Offer{
		{ProviderID: 73, Streaming: true, URL: "https://tubitv.com/movies/1"},
		{ProviderID: 2, URL: "https://tv.apple.com/us/movie/x?at=1"},
		{ProviderID: 2618, Streaming: true}, // a placeholder, not a page
		{ProviderID: 9, Streaming: true},    // not a web page
		{ProviderID: 538, Streaming: true},
	}
	if !reflect.DeepEqual(offers, want) {
		t.Errorf("offers = %+v, want %+v", offers, want)
	}
}

func TestStreamingProvidersSearchesShowsAsShows(t *testing.T) {
	c := serve(t, http.StatusOK, killBillPage, func(vars map[string]any) {
		if !reflect.DeepEqual(vars["types"], []any{"SHOW"}) {
			t.Errorf("types = %v, want [SHOW]", vars["types"])
		}
	})
	if _, _, err := c.StreamingProviders(context.Background(), "tv", 24, "Kill Bill", "US"); err != nil {
		t.Fatal(err)
	}
}

func TestStreamingProvidersUnknownTitleIsNotFound(t *testing.T) {
	c := serve(t, http.StatusOK, killBillPage, nil)
	ids, found, err := c.StreamingProviders(context.Background(), "movie", 603, "The Matrix", "US")
	if err != nil || found || ids != nil {
		t.Errorf("ids = %v, found = %v, err = %v; want nothing known", ids, found, err)
	}
}

func TestStreamingProvidersFailures(t *testing.T) {
	cases := map[string]struct {
		status int
		body   string
	}{
		"http error":    {http.StatusTooManyRequests, `{}`},
		"graphql error": {http.StatusOK, `{"errors":[{"message":"bad country"}]}`},
		"not json":      {http.StatusOK, `<html>`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c := serve(t, tc.status, tc.body, nil)
			if _, found, err := c.StreamingProviders(context.Background(), "movie", 24, "Kill Bill", "US"); err == nil || found {
				t.Errorf("found = %v, err = %v; want an error", found, err)
			}
		})
	}
	if _, _, err := New().StreamingProviders(context.Background(), "movie", 24, "  ", "US"); err == nil {
		t.Error("empty title: want an error")
	}
}
