package watchlist

import (
	"github.com/neilsmahajan/watchlist-notify/internal/models"
	"github.com/neilsmahajan/watchlist-notify/internal/providers/justwatch"
)

// ProviderLink is a title's page on one provider's own site. Code and Name
// are those of the Provider it belongs to in an Availability.
type ProviderLink struct {
	Code string `json:"code,omitempty"`
	Name string `json:"name"`
	URL  string `json:"url"`
}

// BuildLinks finds the page behind each provider of a stored snapshot.
// Providers are grouped as in BuildAvailability, so a service gets one link
// whichever of its plans JustWatch lists. A streaming offer's page wins over
// the same provider's rent or buy page. Providers without a page are left out.
func BuildLinks(snap models.RegionSnapshot, offers []justwatch.Offer) []ProviderLink {
	byCode, byID := make(map[string]string), make(map[int]string)
	for _, streaming := range []bool{true, false} {
		for _, offer := range offers {
			if offer.URL == "" || offer.Streaming != streaming {
				continue
			}
			if code, ok := models.MapProvider(offer.ProviderID, ""); ok && byCode[code] == "" {
				byCode[code] = offer.URL
			}
			if byID[offer.ProviderID] == "" {
				byID[offer.ProviderID] = offer.URL
			}
		}
	}

	links := []ProviderLink{}
	seenCode, seenID := make(map[string]bool), make(map[int]bool)
	for _, offer := range snap.Offers {
		if code, ok := offer.ServiceCode(); ok {
			link := byCode[code]
			if link == "" {
				// A provider mapped by name only: its ID is not in the table.
				link = byID[offer.ProviderID]
			}
			if link != "" && !seenCode[code] {
				seenCode[code] = true
				links = append(links, ProviderLink{Code: code, Name: models.ServiceName(code), URL: link})
			}
			continue
		}
		if link := byID[offer.ProviderID]; link != "" && !seenID[offer.ProviderID] {
			seenID[offer.ProviderID] = true
			links = append(links, ProviderLink{Name: offer.ProviderName, URL: link})
		}
	}
	return links
}
