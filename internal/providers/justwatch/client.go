// Package justwatch asks JustWatch which providers stream a title right now.
//
// TMDb's watch-provider data comes from JustWatch but is a copy, and the copy
// is wrong in a way that matters: for some providers it lists titles the
// provider does not have (see models.NeedsConfirmation). This client is the
// second opinion the refresher uses for those providers only. JustWatch and
// TMDb share provider IDs, so the answers compare directly.
package justwatch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/neilsmahajan/watchlist-notify/internal/models"
)

const (
	defaultURL = "https://apis.justwatch.com/graphql"
	// searchResults is how many search hits are scanned for the title. The
	// match is on TMDb ID, so a larger page only costs bytes.
	searchResults = 20
	maxBody       = 4 << 20
)

const searchQuery = `query($q: String!, $country: Country!, $types: [ObjectType!], $first: Int!) {
  popularTitles(country: $country, first: $first, filter: {searchQuery: $q, objectTypes: $types}) {
    edges { node {
      content(country: $country, language: "en") { externalIds { tmdbId } }
      offers(country: $country, platform: WEB) { monetizationType package { packageId } }
    } }
  }
}`

// Client is a minimal client for JustWatch's GraphQL endpoint.
type Client struct {
	url        string
	httpClient *http.Client
}

// Option customizes a Client.
type Option func(*Client)

// WithURL overrides the endpoint (used by tests).
func WithURL(url string) Option {
	return func(c *Client) { c.url = url }
}

// New returns a Client. JustWatch needs no credentials.
func New(opts ...Option) *Client {
	c := &Client{url: defaultURL, httpClient: &http.Client{Timeout: 7 * time.Second}}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

type searchResp struct {
	Data struct {
		PopularTitles struct {
			Edges []struct {
				Node struct {
					Content struct {
						ExternalIDs struct {
							TMDbID string `json:"tmdbId"`
						} `json:"externalIds"`
					} `json:"content"`
					Offers []struct {
						MonetizationType string `json:"monetizationType"`
						Package          struct {
							PackageID int `json:"packageId"`
						} `json:"package"`
					} `json:"offers"`
				} `json:"node"`
			} `json:"edges"`
		} `json:"popularTitles"`
	} `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

// StreamingProviders returns the IDs of the providers that stream the title
// in region: subscription, free and ad-supported offers, never rent or buy.
//
// The title is found by searching for its name and matching the TMDb ID, so
// a namesake can never answer for it. found is false when no search hit
// carries that ID; the caller then knows nothing, which is different from
// "no provider streams it" (found with an empty set).
func (c *Client) StreamingProviders(ctx context.Context, mediaType string, tmdbID int, title, region string) (ids map[int]bool, found bool, err error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, false, errors.New("justwatch: title is empty")
	}
	objectType := "MOVIE"
	if mediaType == models.MediaTypeTV {
		objectType = "SHOW"
	}
	body, err := json.Marshal(map[string]any{
		"query": searchQuery,
		"variables": map[string]any{
			"q":       title,
			"country": region,
			"types":   []string{objectType},
			"first":   searchResults,
		},
	})
	if err != nil {
		return nil, false, fmt.Errorf("justwatch: encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return nil, false, fmt.Errorf("justwatch: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "watchlist-notify (+https://watchlistnotify.com)")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, false, fmt.Errorf("justwatch: search: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBody))
		return nil, false, fmt.Errorf("justwatch: search failed: status %d", resp.StatusCode)
	}
	var parsed searchResp
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&parsed); err != nil {
		return nil, false, fmt.Errorf("justwatch: decode response: %w", err)
	}
	if len(parsed.Errors) > 0 {
		return nil, false, fmt.Errorf("justwatch: search failed: %s", parsed.Errors[0].Message)
	}

	want := strconv.Itoa(tmdbID)
	for _, edge := range parsed.Data.PopularTitles.Edges {
		if edge.Node.Content.ExternalIDs.TMDbID != want {
			continue
		}
		ids = make(map[int]bool)
		for _, offer := range edge.Node.Offers {
			switch offer.MonetizationType {
			case "FLATRATE", "FREE", "ADS":
				ids[offer.Package.PackageID] = true
			}
		}
		return ids, true, nil
	}
	return nil, false, nil
}
