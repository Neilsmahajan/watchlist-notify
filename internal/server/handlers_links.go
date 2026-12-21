package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/neilsmahajan/watchlist-notify/internal/models"
	"github.com/neilsmahajan/watchlist-notify/internal/providers/justwatch"
	"github.com/neilsmahajan/watchlist-notify/internal/watchlist"
)

// offerSource knows a title's page on each provider's own site;
// *justwatch.Client is one. found is false when it does not know the title.
type offerSource interface {
	Offers(ctx context.Context, mediaType string, tmdbID int, title, region string) (offers []justwatch.Offer, found bool, err error)
}

// AvailabilityLinksResponse is where to open one title on its providers.
type AvailabilityLinksResponse struct {
	Region string                   `json:"region"`
	Links  []watchlist.ProviderLink `json:"links"`
}

// availabilityLinksHandler godoc
// @Summary Get links to a title on its providers
// @Description The title's page on the site of each provider in its stored availability. Read live from JustWatch; providers without a known page are left out.
// @Tags Availability
// @Security BearerAuth
// @Produce json
// @Param id path int true "TMDb content ID"
// @Param type query string true "Content type" Enums(movie, tv)
// @Param region query string false "ISO 3166-1 region code (defaults to user's region or US)"
// @Success 200 {object} AvailabilityLinksResponse "Links by provider"
// @Failure 400 {object} ErrorResponse "Invalid ID or type"
// @Failure 401 {object} ErrorResponse "Unauthorized"
// @Failure 500 {object} ErrorResponse "Failed to load availability"
// @Failure 502 {object} ErrorResponse "Upstream JustWatch error"
// @Failure 504 {object} ErrorResponse "Link lookup timed out"
// @Router /api/availability/{id}/links [get]
func (s *Server) availabilityLinksHandler(c *gin.Context) {
	user, ok := s.getUser(c)
	if !ok {
		return
	}
	typ := strings.ToLower(strings.TrimSpace(c.Query("type")))
	if typ != models.MediaTypeMovie && typ != models.MediaTypeTV {
		jsonError(c, http.StatusBadRequest, "invalid type; must be movie or tv")
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		jsonError(c, http.StatusBadRequest, "invalid id")
		return
	}
	region := s.resolveRegion(c, user)
	ref := models.TitleRef{MediaType: typ, TMDbID: id}

	ctx, cancel := s.lookupContext(c.Request.Context())
	defer cancel()

	fail := func(status int, message string) {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			status, message = http.StatusGatewayTimeout, "link lookup timed out"
		}
		jsonError(c, status, message)
	}

	titles, err := s.db.GetTitles(ctx, []string{ref.Key()}, []string{region})
	if err != nil {
		fail(http.StatusInternalServerError, "failed to load availability")
		return
	}
	title := titles[ref.Key()]
	snap, stored := title.Snapshot(region)

	links := []watchlist.ProviderLink{}
	if s.offers != nil && stored && len(snap.Offers) > 0 && title.Title != "" {
		offers, _, err := s.offers.Offers(ctx, typ, id, title.Title, region)
		if err != nil {
			log.Printf("availability: link lookup failed for %s: %v", ref.Key(), err)
			fail(http.StatusBadGateway, "upstream providers failed")
			return
		}
		links = watchlist.BuildLinks(snap, offers)
	}
	c.JSON(http.StatusOK, AvailabilityLinksResponse{Region: region, Links: links})
}
