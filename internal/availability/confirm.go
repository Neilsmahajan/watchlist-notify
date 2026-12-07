package availability

import (
	"context"
	"os"
	"strings"

	"github.com/neilsmahajan/watchlist-notify/internal/models"
	"github.com/neilsmahajan/watchlist-notify/internal/providers/justwatch"
)

// Verifier is a second source for which providers stream a title;
// *justwatch.Client is one. found is false when the source does not know the
// title, which says nothing about its providers.
type Verifier interface {
	StreamingProviders(ctx context.Context, mediaType string, tmdbID int, title, region string) (ids map[int]bool, found bool, err error)
}

// WithVerifier makes the refresher confirm streaming offers from providers
// that TMDb over-reports (models.NeedsConfirmation) before storing them.
func WithVerifier(v Verifier) Option {
	return func(r *Refresher) { r.verifier = v }
}

// WithJustWatch is WithVerifier with the JustWatch client, unless the
// environment says JUSTWATCH_VERIFY=off.
func WithJustWatch() Option {
	return func(r *Refresher) {
		switch strings.ToLower(strings.TrimSpace(os.Getenv("JUSTWATCH_VERIFY"))) {
		case "off", "false", "0":
		default:
			r.verifier = justwatch.New()
		}
	}
}

// confirm removes from fresh the streaming offers the verifier contradicts.
// Only providers that need confirmation are questioned, and the verifier is
// asked only when fresh has such an offer, so most titles cost no request.
//
// When the verifier has no answer (it failed, or does not know the title) the
// offer keeps whatever state it had in prev: kept if it was stored, dropped if
// it was not. An outage therefore changes nothing, and can never be read as a
// title arriving on or leaving a service. A first snapshot (prev == nil) has
// no state to keep and trusts TMDb.
func (r *Refresher) confirm(ctx context.Context, ref models.TitleRef, title, region string, fresh models.RegionSnapshot, prev *models.RegionSnapshot) models.RegionSnapshot {
	if r.verifier == nil || !hasOfferToConfirm(fresh) {
		return fresh
	}
	ids, found, err := r.verifier.StreamingProviders(ctx, ref.MediaType, ref.TMDbID, title, region)
	known := err == nil && found
	if err != nil {
		r.logger.Warn("availability: offers not confirmed", "title", ref.Key(), "region", region, "error", err.Error())
	}

	var before map[int]bool
	if !known && prev != nil {
		before = make(map[int]bool)
		for _, offer := range prev.Offers {
			if models.IsStreamingAccess(offer.Access) {
				before[offer.ProviderID] = true
			}
		}
	}

	kept := make([]models.ProviderOffer, 0, len(fresh.Offers))
	for _, offer := range fresh.Offers {
		if needsConfirmation(offer) {
			switch {
			case known && !ids[offer.ProviderID]:
				continue
			case !known && prev != nil && !before[offer.ProviderID]:
				continue
			}
		}
		kept = append(kept, offer)
	}
	fresh.Offers = kept
	return fresh
}

func needsConfirmation(offer models.ProviderOffer) bool {
	return models.IsStreamingAccess(offer.Access) && models.NeedsConfirmation(offer.ProviderID)
}

func hasOfferToConfirm(snap models.RegionSnapshot) bool {
	for _, offer := range snap.Offers {
		if needsConfirmation(offer) {
			return true
		}
	}
	return false
}
