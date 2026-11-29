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
}

// ServiceCatalog is the single source of truth for supported services and
// their display names. Names follow what the services call themselves today
// (TMDb renamed Max back to "HBO Max" and Apple TV+ to "Apple TV").
var ServiceCatalog = []ServiceInfo{
	{Code: ServiceNetflix, Name: "Netflix", Access: ServiceAccessSubscription},
	{Code: ServicePrimeVideo, Name: "Prime Video", Access: ServiceAccessSubscription},
	{Code: ServiceHulu, Name: "Hulu", Access: ServiceAccessSubscription},
	{Code: ServiceDisneyPlus, Name: "Disney+", Access: ServiceAccessSubscription},
	{Code: ServiceMax, Name: "HBO Max", Access: ServiceAccessSubscription},
	{Code: ServiceParamountPlus, Name: "Paramount+", Access: ServiceAccessSubscription},
	{Code: ServicePeacock, Name: "Peacock", Access: ServiceAccessSubscription},
	{Code: ServiceAppleTVPlus, Name: "Apple TV", Access: ServiceAccessSubscription},
	{Code: ServicePlutoTV, Name: "Pluto TV", Access: ServiceAccessAds},
	{Code: ServiceTubi, Name: "Tubi", Access: ServiceAccessAds},
	{Code: ServiceRokuChannel, Name: "The Roku Channel", Access: ServiceAccessAds},
	{Code: ServicePlex, Name: "Plex", Access: ServiceAccessAds},
	{Code: ServiceMGMPlus, Name: "MGM+", Access: ServiceAccessSubscription},
	{Code: ServiceCrunchyroll, Name: "Crunchyroll", Access: ServiceAccessSubscription},
	{Code: ServiceStarz, Name: "Starz", Access: ServiceAccessSubscription},
	{Code: ServiceAMCPlus, Name: "AMC+", Access: ServiceAccessSubscription},
	{Code: ServiceESPNPlus, Name: "ESPN+", Access: ServiceAccessSubscription},
	{Code: ServiceDiscoveryPlus, Name: "Discovery+", Access: ServiceAccessSubscription},
	{Code: ServiceYouTubePremium, Name: "YouTube Premium", Access: ServiceAccessSubscription, FreeTierAdFree: true},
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
