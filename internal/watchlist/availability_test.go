package watchlist

import (
	"testing"

	"github.com/neilsmahajan/watchlist-notify/internal/models"
)

func TestYouTubePremiumPlaysFreeMoviesAdFree(t *testing.T) {
	snap := models.RegionSnapshot{Offers: []models.ProviderOffer{
		{ProviderID: 235, ProviderName: "YouTube Free", Access: models.AccessAds},
		{ProviderID: 73, ProviderName: "Tubi TV", Access: models.AccessAds},
	}}
	active := map[string]bool{models.ServiceYouTubePremium: true, models.ServiceTubi: true}

	got := BuildAvailability(snap, "US", active, nil)
	if !got.AdFree {
		t.Fatalf("AdFree = false, want true: YouTube Premium plays YouTube's free movies without ads")
	}
	for _, p := range got.Providers {
		want := p.Code == models.ServiceYouTubePremium
		if p.AdFree != want {
			t.Errorf("%s AdFree = %v, want %v", p.Code, p.AdFree, want)
		}
	}

	// Without Premium, the same title only has ad-supported options.
	got = BuildAvailability(snap, "US", map[string]bool{models.ServiceTubi: true}, nil)
	if got.AdFree {
		t.Errorf("AdFree = true with only Tubi, want false")
	}
}

func TestFreeTierRuleIsOnlyForYouTubePremium(t *testing.T) {
	// A plan marked as having ads still plays ads on its own catalog, and the
	// free-tier rule does not leak to other paid services.
	snap := models.RegionSnapshot{Offers: []models.ProviderOffer{
		{ProviderID: 15, ProviderName: "Hulu", Access: models.AccessAds},
	}}
	got := BuildAvailability(snap, "US", map[string]bool{models.ServiceHulu: true}, nil)
	if got.AdFree {
		t.Errorf("Hulu ads offer counted as ad-free")
	}
}

func TestCanDownloadDependsOnServicePlanAndTier(t *testing.T) {
	snap := models.RegionSnapshot{Offers: []models.ProviderOffer{
		{ProviderID: 9, ProviderName: "Amazon Prime Video", Access: models.AccessSubscription},
		{ProviderID: 15, ProviderName: "Hulu", Access: models.AccessSubscription},
		{ProviderID: 538, ProviderName: "Plex", Access: models.AccessAds},
		{ProviderID: 73, ProviderName: "Tubi TV", Access: models.AccessFree},
		{ProviderID: 235, ProviderName: "YouTube Free", Access: models.AccessAds},
	}}
	active := map[string]bool{
		models.ServicePrimeVideo: true, models.ServiceHulu: true, models.ServicePlex: true,
		models.ServiceTubi: true, models.ServiceYouTubePremium: true,
	}
	check := func(name string, adPlans, want map[string]bool) {
		t.Helper()
		got := BuildAvailability(snap, "US", active, adPlans)
		if len(got.Providers) != len(active) {
			t.Fatalf("%s: providers = %+v, want all %d", name, got.Providers, len(active))
		}
		for _, p := range got.Providers {
			if p.CanDownload != want[p.Code] {
				t.Errorf("%s: %s CanDownload = %v, want %v", name, p.Code, p.CanDownload, want[p.Code])
			}
		}
	}
	check("ad-free plans", nil, map[string]bool{models.ServicePrimeVideo: true, models.ServiceHulu: true})
	// Prime Video allows downloads with ads; Hulu does not.
	check("plans with ads", map[string]bool{models.ServicePrimeVideo: true, models.ServiceHulu: true},
		map[string]bool{models.ServicePrimeVideo: true})
}
