package models

// Supported service codes. These are stored on user documents, so they are a
// stable contract: display names and TMDb provider IDs may change, codes never do.
const (
	ServiceNetflix        = "netflix"
	ServicePrimeVideo     = "prime_video"
	ServiceHulu           = "hulu"
	ServiceDisneyPlus     = "disney_plus"
	ServiceMax            = "max"
	ServiceParamountPlus  = "paramount_plus"
	ServicePeacock        = "peacock"
	ServiceAppleTVPlus    = "apple_tv_plus"
	ServicePlutoTV        = "pluto_tv"
	ServiceTubi           = "tubi"
	ServiceRokuChannel    = "roku_channel"
	ServicePlex           = "plex"
	ServiceMGMPlus        = "mgm_plus"
	ServiceCrunchyroll    = "crunchyroll"
	ServiceStarz          = "starz"
	ServiceAMCPlus        = "amc_plus"
	ServiceESPNPlus       = "espn_plus"
	ServiceDiscoveryPlus  = "discovery_plus"
	ServiceYouTubePremium = "youtube_premium"
	ServiceXumoPlay       = "xumo_play"
	ServiceFandangoFree   = "fandango_free"
)

// ServiceAccess categorizes how a service is typically accessed by users.
const (
	ServiceAccessSubscription = "subscription"
	ServiceAccessFree         = "free"
	ServiceAccessAds          = "ads"
)

// ServiceInfo describes a streaming service with a stable code and display attributes.
type ServiceInfo struct {
	Code   string
	Name   string
	Access string
	// FreeTierAdFree marks a subscription that also plays its provider's
	// free, ad-supported catalog without ads: YouTube Premium plays YouTube's
	// free movies ad-free (https://support.google.com/youtube/answer/16618963).
	FreeTierAdFree bool
	// Downloads says which subscribers can save titles in the service's apps
	// to watch offline. Empty means nobody can, or that it is not documented.
	Downloads string
}

// Who can download titles for offline viewing, in ServiceInfo.Downloads. It
// is what the service allows at all: rights vary, and no service offers every
// title. Checked against the services' help pages in December 2026.
const (
	// DownloadsAnyPlan: every paid plan, with ads or without.
	DownloadsAnyPlan = "any_plan"
	// DownloadsAdFreePlan: only the plans without ads.
	DownloadsAdFreePlan = "ad_free_plan"
)

// ServiceCatalog is the single source of truth for supported services and
// their display names. Names follow what the services call themselves today
// (TMDb renamed Max back to "HBO Max" and Apple TV+ to "Apple TV").
var ServiceCatalog = []ServiceInfo{
	{Code: ServiceNetflix, Name: "Netflix", Access: ServiceAccessSubscription, Downloads: DownloadsAnyPlan},
	{Code: ServicePrimeVideo, Name: "Prime Video", Access: ServiceAccessSubscription, Downloads: DownloadsAnyPlan},
	{Code: ServiceHulu, Name: "Hulu", Access: ServiceAccessSubscription, Downloads: DownloadsAdFreePlan},
	{Code: ServiceDisneyPlus, Name: "Disney+", Access: ServiceAccessSubscription, Downloads: DownloadsAdFreePlan},
	{Code: ServiceMax, Name: "HBO Max", Access: ServiceAccessSubscription, Downloads: DownloadsAdFreePlan},
	{Code: ServiceParamountPlus, Name: "Paramount+", Access: ServiceAccessSubscription, Downloads: DownloadsAdFreePlan},
	{Code: ServicePeacock, Name: "Peacock", Access: ServiceAccessSubscription, Downloads: DownloadsAdFreePlan},
	{Code: ServiceAppleTVPlus, Name: "Apple TV", Access: ServiceAccessSubscription, Downloads: DownloadsAnyPlan},
	{Code: ServicePlutoTV, Name: "Pluto TV", Access: ServiceAccessAds},
	{Code: ServiceTubi, Name: "Tubi", Access: ServiceAccessAds},
	{Code: ServiceRokuChannel, Name: "The Roku Channel", Access: ServiceAccessAds},
	{Code: ServicePlex, Name: "Plex", Access: ServiceAccessAds},
	{Code: ServiceMGMPlus, Name: "MGM+", Access: ServiceAccessSubscription, Downloads: DownloadsAnyPlan},
	{Code: ServiceCrunchyroll, Name: "Crunchyroll", Access: ServiceAccessSubscription, Downloads: DownloadsAdFreePlan},
	{Code: ServiceStarz, Name: "Starz", Access: ServiceAccessSubscription, Downloads: DownloadsAnyPlan},
	{Code: ServiceAMCPlus, Name: "AMC+", Access: ServiceAccessSubscription, Downloads: DownloadsAdFreePlan},
	{Code: ServiceESPNPlus, Name: "ESPN+", Access: ServiceAccessSubscription},
	{Code: ServiceDiscoveryPlus, Name: "Discovery+", Access: ServiceAccessSubscription, Downloads: DownloadsAdFreePlan},
	{Code: ServiceYouTubePremium, Name: "YouTube Premium", Access: ServiceAccessSubscription, FreeTierAdFree: true, Downloads: DownloadsAnyPlan},
	{Code: ServiceXumoPlay, Name: "Xumo Play", Access: ServiceAccessAds},
	{Code: ServiceFandangoFree, Name: "Fandango at Home Free", Access: ServiceAccessAds},
}

// ServiceCodeSet provides quick validation for service codes (keys are lowercase codes).
var ServiceCodeSet = func() map[string]bool {
	set := make(map[string]bool, len(ServiceCatalog))
	for _, s := range ServiceCatalog {
		set[s.Code] = true
	}
	return set
}()

var serviceNames = func() map[string]string {
	names := make(map[string]string, len(ServiceCatalog))
	for _, s := range ServiceCatalog {
		names[s.Code] = s.Name
	}
	return names
}()

// ServiceAccessFor returns how a service is accessed, or "" when the code is
// not in the catalog.
func ServiceAccessFor(code string) string {
	return serviceAccess[code]
}

// FreeTierAdFree reports whether a service plays its provider's free,
// ad-supported offers without ads (see ServiceInfo.FreeTierAdFree).
func FreeTierAdFree(code string) bool {
	return freeTierAdFree[code]
}

var freeTierAdFree = func() map[string]bool {
	set := make(map[string]bool)
	for _, s := range ServiceCatalog {
		if s.FreeTierAdFree {
			set[s.Code] = true
		}
	}
	return set
}()

// AllowsDownloads reports whether a subscriber can download titles from a
// service's own catalog. adPlan says whether their plan there has ads.
func AllowsDownloads(code string, adPlan bool) bool {
	switch serviceDownloads[code] {
	case DownloadsAnyPlan:
		return true
	case DownloadsAdFreePlan:
		return !adPlan
	}
	return false
}

var serviceDownloads = func() map[string]string {
	downloads := make(map[string]string, len(ServiceCatalog))
	for _, s := range ServiceCatalog {
		downloads[s.Code] = s.Downloads
	}
	return downloads
}()

var serviceAccess = func() map[string]string {
	access := make(map[string]string, len(ServiceCatalog))
	for _, s := range ServiceCatalog {
		access[s.Code] = s.Access
	}
	return access
}()

// ServiceName returns the display name for a service code, or the code itself
// when it is not in the catalog.
func ServiceName(code string) string {
	if name, ok := serviceNames[code]; ok {
		return name
	}
	return code
}

// DefaultRegion is used when neither the user nor the environment names one.
const DefaultRegion = "US"
