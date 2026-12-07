package availability

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/neilsmahajan/watchlist-notify/internal/models"
	"github.com/neilsmahajan/watchlist-notify/internal/providers/tmdb"
)

var disney = tmdb.Provider{ProviderID: 337, ProviderName: "Disney Plus"}

// fakeVerifier answers StreamingProviders with whatever the test last set.
type fakeVerifier struct {
	ids   map[int]bool
	found bool
	err   error
	calls int
	title string
}

func (v *fakeVerifier) StreamingProviders(_ context.Context, _ string, _ int, title, _ string) (map[int]bool, bool, error) {
	v.calls++
	v.title = title
	return v.ids, v.found, v.err
}

func (v *fakeVerifier) says(ids ...int) {
	v.ids, v.found, v.err = map[int]bool{}, true, nil
	for _, id := range ids {
		v.ids[id] = true
	}
}

func newVerifiedHarness(t *testing.T) (*harness, *fakeVerifier) {
	h := newHarness(t)
	v := &fakeVerifier{}
	WithVerifier(v)(h.r)
	return h, v
}

func TestRefreshDropsDisneyOfferJustWatchDoesNotList(t *testing.T) {
	h, v := newVerifiedHarness(t)
	h.fetcher.streams(matrix, disney, hulu)
	v.says(15)

	h.mustRefresh(matrix)
	if got := h.streamingCodes(matrix); !reflect.DeepEqual(got, []string{models.ServiceHulu}) {
		t.Errorf("stored services = %v, want only hulu", got)
	}
	if v.title != "Title movie:603" {
		t.Errorf("verifier was asked about %q", v.title)
	}

	// Once JustWatch lists it too, the title arrives on Disney+ like any other.
	v.says(15, 337)
	if res := h.mustRefresh(matrix); res.Events != 1 {
		t.Errorf("events = %d, want 1 (disney_plus added)", res.Events)
	}
	if got := h.streamingCodes(matrix); !reflect.DeepEqual(got, []string{models.ServiceDisneyPlus, models.ServiceHulu}) {
		t.Errorf("stored services = %v, want disney_plus and hulu", got)
	}
}

func TestRefreshRemovesStoredDisneyOfferOnceContradicted(t *testing.T) {
	h := newHarness(t)
	h.fetcher.streams(matrix, disney)
	h.mustRefresh(matrix) // stored before there was a verifier

	v := &fakeVerifier{}
	WithVerifier(v)(h.r)
	v.says()
	if res := h.mustRefresh(matrix); res.Events != 1 {
		t.Errorf("events = %d, want 1 (disney_plus removed)", res.Events)
	}
	if got := h.streamingCodes(matrix); len(got) != 0 {
		t.Errorf("stored services = %v, want none", got)
	}
}

func TestRefreshAsksVerifierOnlyAboutDisney(t *testing.T) {
	h, v := newVerifiedHarness(t)
	v.says()
	h.fetcher.streams(matrix, netflix, hulu)

	h.mustRefresh(matrix)
	if v.calls != 0 {
		t.Errorf("verifier calls = %d, want 0", v.calls)
	}
	if got := h.streamingCodes(matrix); len(got) != 2 {
		t.Errorf("stored services = %v, want netflix and hulu untouched", got)
	}
}

// With no answer from the verifier nothing may change: not on the first
// snapshot, and not in either direction afterwards.
func TestRefreshWithoutVerifierAnswerKeepsStoredState(t *testing.T) {
	noAnswers := map[string]func(v *fakeVerifier){
		"outage":        func(v *fakeVerifier) { v.ids, v.found, v.err = nil, false, errors.New("boom") },
		"unknown title": func(v *fakeVerifier) { v.ids, v.found, v.err = nil, false, nil },
	}
	for name, noAnswer := range noAnswers {
		t.Run(name+"/first snapshot trusts tmdb", func(t *testing.T) {
			h, v := newVerifiedHarness(t)
			noAnswer(v)
			h.fetcher.streams(matrix, disney)
			h.mustRefresh(matrix)
			if got := h.streamingCodes(matrix); !reflect.DeepEqual(got, []string{models.ServiceDisneyPlus}) {
				t.Errorf("stored services = %v, want disney_plus", got)
			}
		})
		t.Run(name+"/stored offer stays", func(t *testing.T) {
			h, v := newVerifiedHarness(t)
			v.says(337)
			h.fetcher.streams(matrix, disney)
			h.mustRefresh(matrix)

			noAnswer(v)
			if res := h.mustRefresh(matrix); res.Events != 0 {
				t.Errorf("events = %d, want 0", res.Events)
			}
			if got := h.streamingCodes(matrix); !reflect.DeepEqual(got, []string{models.ServiceDisneyPlus}) {
				t.Errorf("stored services = %v, want disney_plus", got)
			}
		})
		t.Run(name+"/dropped offer stays dropped", func(t *testing.T) {
			h, v := newVerifiedHarness(t)
			v.says()
			h.fetcher.streams(matrix, disney)
			h.mustRefresh(matrix)

			noAnswer(v)
			if res := h.mustRefresh(matrix); res.Events != 0 {
				t.Errorf("events = %d, want 0", res.Events)
			}
			if got := h.streamingCodes(matrix); len(got) != 0 {
				t.Errorf("stored services = %v, want none", got)
			}
		})
	}
}

func TestPeekConfirmsOffers(t *testing.T) {
	h, v := newVerifiedHarness(t)
	v.says()
	h.fetcher.streams(matrix, disney, netflix)

	snap, err := h.r.Peek(context.Background(), matrix, "US")
	if err != nil {
		t.Fatal(err)
	}
	if snap.HasService(models.ServiceDisneyPlus) || !snap.HasService(models.ServiceNetflix) {
		t.Errorf("peeked services = %+v, want netflix only", snap.Services())
	}
}
