// Package justwatch asks JustWatch which providers offer a title right now, and
// where on each provider's site the title is.
//
// TMDb's watch-provider data comes from JustWatch but is a copy, and the copy
// is wrong in a way that matters: for some providers it lists titles the
// provider does not have (see models.NeedsConfirmation). This client is the
// second opinion the refresher uses for those providers only. TMDb also leaves
// out the providers' own URLs, which the API reads from here. JustWatch and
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
	"net/url"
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
      offers(country: $country, platform: WEB) { monetizationType standardWebURL package { packageId } }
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
						StandardWebURL   string `json:"standardWebURL"`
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

// Offer is one provider offering a title on the web.
type Offer struct {
	ProviderID int
	// Streaming is true for subscription, free and ad-supported offers, false
	// for everything else (rent, buy, cinema).
	Streaming bool
	// URL is the title's page on the provider's own site. It is empty when
	// JustWatch has no such page.
	URL string
}

// StreamingProviders returns the IDs of the providers that stream the title
// in region: subscription, free and ad-supported offers, never rent or buy.
// found is as in Offers.
func (c *Client) StreamingProviders(ctx context.Context, mediaType string, tmdbID int, title, region string) (ids map[int]bool, found bool, err error) {
	offers, found, err := c.Offers(ctx, mediaType, tmdbID, title, region)
	if err != nil || !found {
		return nil, false, err
	}
	ids = make(map[int]bool)
	for _, offer := range offers {
		if offer.Streaming {
			ids[offer.ProviderID] = true
		}
	}
	return ids, true, nil
}

// Offers returns every offer for the title in region, in JustWatch's order. A
// provider appears once per price and picture quality.
//
// The title is found by searching for its name and matching the TMDb ID, so
// a namesake can never answer for it. found is false when no search hit
// carries that ID; the caller then knows nothing, which is different from
// "no provider streams it" (found with an empty set).
func (c *Client) Offers(ctx context.Context, mediaType string, tmdbID int, title, region string) (offers []Offer, found bool, err error) {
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
		offers = make([]Offer, 0, len(edge.Node.Offers))
		for _, offer := range edge.Node.Offers {
			streaming := false
			switch offer.MonetizationType {
			case "FLATRATE", "FREE", "ADS":
				streaming = true
			}
			offers = append(offers, Offer{
				ProviderID: offer.Package.PackageID,
				Streaming:  streaming,
				URL:        providerURL(offer.StandardWebURL),
			})
		}
		return offers, true, nil
	}
	return nil, false, nil
}

// providerURL returns raw if it is a web page about a title, else "". The
// result ends up in a link's href, so nothing but https passes. JustWatch
// fills in a site's bare address (its own, usually) when it has no page for
// the title.
func providerURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Host == "" || strings.Trim(u.Path, "/") == "" {
		return ""
	}
	return u.String()
}
