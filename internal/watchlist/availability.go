// Package watchlist builds the view of a user's watchlist that the API
// serves: every item joined with its stored title metadata and streaming
// availability, then filtered, sorted and paged. It has no HTTP in it.
package watchlist

import (
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/neilsmahajan/watchlist-notify/internal/models"
)

// Availability is where a title can be watched in one region, from one
// user's point of view.
type Availability struct {
	Region    string    `json:"region"`
	CheckedAt time.Time `json:"checked_at"`
	// Link is TMDb's "where to watch" page for the title and region.
	Link string `json:"link,omitempty"`
	// Providers are the user's active services that stream the title.
	Providers []Provider `json:"providers"`
	// Elsewhere is everything else: services the user does not have, and
	// rent or buy offers.
	Elsewhere []Provider `json:"elsewhere"`
	// AdFree is true when at least one of Providers plays the title without
	// ads on the user's plan.
	AdFree bool `json:"ad_free"`
}

// Provider is one service or storefront offering a title.
type Provider struct {
	// Code is our service code; empty for providers we do not model.
	Code     string   `json:"code,omitempty"`
	Name     string   `json:"name"`
	LogoPath string   `json:"logo_path,omitempty"`
	Access   []string `json:"access"` // subscription | free | ads | rent | buy
	// AdFree is meaningful only in Availability.Providers: the user's plan
	// on this service plays the title without ads.
	AdFree bool `json:"ad_free"`
	// CanDownload is meaningful only in Availability.Providers: the service
	// lets the user's plan download titles to watch offline. Whether it does
	// for this very title is not something any source we have says.
	CanDownload bool `json:"can_download"`
}

// accessOrder ranks access types for display, cheapest for the viewer first.
var accessOrder = []string{
	models.AccessSubscription, models.AccessFree, models.AccessAds, models.AccessRent, models.AccessBuy,
}

// adFree reports whether a provider the user has plays a title without ads:
// the title is on its subscription tier, the service is a paid one, and the
// user has not said their plan has ads. Free, ad-supported services (Pluto TV,
// Tubi, ...) always play ads. A subscription that covers its provider's free
// catalog (YouTube Premium) plays free and ad-supported offers ad-free too.
func adFree(p Provider, adPlans map[string]bool) bool {
	if p.Code == "" || adPlans[p.Code] || models.ServiceAccessFor(p.Code) != models.ServiceAccessSubscription {
		return false
	}
	coversFreeTier := models.FreeTierAdFree(p.Code)
	for _, access := range p.Access {
		if access == models.AccessSubscription {
			return true
		}
		if coversFreeTier && (access == models.AccessFree || access == models.AccessAds) {
			return true
		}
	}
	return false
}

// canDownload reports whether a provider the user has offers downloads for the
// title's tier on their plan. Only the subscription catalog counts: free,
// ad-supported offers cannot be downloaded, YouTube's free movies included.
func canDownload(p Provider, adPlans map[string]bool) bool {
	return slices.Contains(p.Access, models.AccessSubscription) && models.AllowsDownloads(p.Code, adPlans[p.Code])
}

// BuildAvailability turns a stored snapshot into a user's view of it. active
// holds the service codes the user has, and adPlans the subset whose plan the
// user marked as having ads (nil means none).
//
// Offers are grouped by service code, so "Paramount Plus Premium" and
// "Paramount Plus Essential" show up once, as Paramount+. Providers without a
// code are grouped by TMDb provider ID. A service counts as one of the user's
// only if it streams the title; a service the user has that merely rents it
// out is listed under Elsewhere.
func BuildAvailability(snap models.RegionSnapshot, region string, active, adPlans map[string]bool) *Availability {
	type group struct {
		provider Provider
		access   map[string]bool
	}
	var order []string
	groups := make(map[string]*group)
	for _, offer := range snap.Offers {
		code, mapped := offer.ServiceCode()
		key, name := "id:"+strconv.Itoa(offer.ProviderID), offer.ProviderName
		if mapped {
			key, name = code, models.ServiceName(code)
		} else {
			code = ""
		}
		g, ok := groups[key]
		if !ok {
			g = &group{
				provider: Provider{Code: code, Name: name, LogoPath: offer.LogoPath},
				access:   make(map[string]bool),
			}
			groups[key] = g
			order = append(order, key)
		}
		if g.provider.LogoPath == "" {
			g.provider.LogoPath = offer.LogoPath
		}
		g.access[offer.Access] = true
	}

	out := &Availability{
		Region:    region,
		CheckedAt: snap.FetchedAt,
		Link:      snap.Link,
		Providers: []Provider{},
		Elsewhere: []Provider{},
	}
	for _, key := range order {
		g := groups[key]
		streams := false
		for _, access := range models.StreamingAccessOrder {
			streams = streams || g.access[access]
		}
		mine := g.provider.Code != "" && active[g.provider.Code] && streams
		for _, access := range accessOrder {
			if !g.access[access] {
				continue
			}
			if mine && !models.IsStreamingAccess(access) {
				continue
			}
			g.provider.Access = append(g.provider.Access, access)
		}
		if mine {
			g.provider.AdFree = adFree(g.provider, adPlans)
			g.provider.CanDownload = canDownload(g.provider, adPlans)
			out.AdFree = out.AdFree || g.provider.AdFree
			out.Providers = append(out.Providers, g.provider)
		} else {
			out.Elsewhere = append(out.Elsewhere, g.provider)
		}
	}

	sort.SliceStable(out.Providers, func(i, j int) bool { return out.Providers[i].Name < out.Providers[j].Name })
	sort.SliceStable(out.Elsewhere, func(i, j int) bool {
		a, b := out.Elsewhere[i], out.Elsewhere[j]
		if sa, sb := streamable(a), streamable(b); sa != sb {
			return sa // streaming offers before rent and buy
		}
		return a.Name < b.Name
	})
	return out
}

func streamable(p Provider) bool {
	for _, access := range p.Access {
		if models.IsStreamingAccess(access) {
			return true
		}
	}
	return false
}

// Unmatched returns the user's active service codes that do not stream the
// title, sorted.
func (a *Availability) Unmatched(active map[string]bool) []string {
	matched := make(map[string]bool)
	if a != nil {
		for _, p := range a.Providers {
			matched[p.Code] = true
		}
	}
	unmatched := []string{}
	for code, on := range active {
		if on && !matched[code] {
			unmatched = append(unmatched, code)
		}
	}
	sort.Strings(unmatched)
	return unmatched
}
