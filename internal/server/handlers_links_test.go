package server

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"testing"

	"github.com/neilsmahajan/watchlist-notify/internal/providers/justwatch"
	"github.com/neilsmahajan/watchlist-notify/internal/providers/tmdb"
)

type fakeOffers struct {
	offers []justwatch.Offer
	err    error
	calls  []string
}

func (f *fakeOffers) Offers(_ context.Context, mediaType string, _ int, title, region string) ([]justwatch.Offer, bool, error) {
	f.calls = append(f.calls, mediaType+"/"+title+"/"+region)
	return f.offers, f.err == nil, f.err
}

func TestAvailabilityLinks(t *testing.T) {
	h := newHarness(t)
	source := &fakeOffers{offers: []justwatch.Offer{
		{ProviderID: 9, URL: "https://watch.amazon.com/buy"}, // a purchase: the streaming page wins
		{ProviderID: 2100, Streaming: true, URL: "https://watch.amazon.com/stream"},
		{ProviderID: 2, URL: "https://tv.apple.com/us/movie/x"},
		{ProviderID: 73, Streaming: true, URL: "https://tubitv.com/movies/1"}, // not in the snapshot
		{ProviderID: 538, Streaming: true},                                    // no page
	}}
	h.offers = source
	h.router = h.newRouter(h.tmdb)
	h.tmdb.streamsOn("movie", 603,
		tmdb.Provider{ProviderID: 9, ProviderName: "Amazon Prime Video"},
		tmdb.Provider{ProviderID: 2, ProviderName: "Apple TV Store"},
		tmdb.Provider{ProviderID: 538, ProviderName: "Plex"},
	)

	// Not stored yet: nothing to link, and nobody is asked.
	body := h.get("/api/availability/603/links?type=movie", http.StatusOK)
	if links := body["links"].([]any); len(links) != 0 || len(source.calls) != 0 {
		t.Fatalf("links = %v, calls = %v; want none", links, source.calls)
	}

	h.get("/api/availability/603?type=movie", http.StatusOK) // stores it
	body = h.get("/api/availability/603/links?type=movie", http.StatusOK)
	want := []any{
		map[string]any{"code": "prime_video", "name": "Prime Video", "url": "https://watch.amazon.com/stream"},
		map[string]any{"name": "Apple TV Store", "url": "https://tv.apple.com/us/movie/x"},
	}
	if !reflect.DeepEqual(body["links"], want) {
		t.Errorf("links = %v, want %v", body["links"], want)
	}
	if !reflect.DeepEqual(source.calls, []string{"movie/Fetched/US"}) {
		t.Errorf("calls = %v", source.calls)
	}

	source.err = errors.New("down")
	h.get("/api/availability/603/links?type=movie", http.StatusBadGateway)
	h.get("/api/availability/603/links?type=show", http.StatusBadRequest)
	h.get("/api/availability/0/links?type=movie", http.StatusBadRequest)
}
