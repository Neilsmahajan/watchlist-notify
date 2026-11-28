package server

import (
	"context"
	"errors"
	"log"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/neilsmahajan/watchlist-notify/internal/models"
	"github.com/neilsmahajan/watchlist-notify/internal/providers/imdb"
	"github.com/neilsmahajan/watchlist-notify/internal/ratingsync"
	"github.com/neilsmahajan/watchlist-notify/internal/watchlist"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

// Linking IMDb ratings follows the time plan of linking a list (see
// imdbLinkDeadline): claim, read, store and match under one 20 s deadline,
// then the status on its own clock. Every write to the rows also has to land
// within the read's lease (ratingsync.Lease, 45 s), which the deadline
// keeps well inside.
const (
	// ratingsLinkFetchBudget bounds reading the ratings: the rated titles
	// and the scores, 4 requests for a few hundred ratings.
	ratingsLinkFetchBudget = 8 * time.Second
	// ratingsLinkPrepareTimeout bounds clearing what an earlier link left:
	// the missing marks of the same IMDb user before the link is stored, or
	// another IMDb user's rows after it is.
	ratingsLinkPrepareTimeout = 3 * time.Second
	// ratingsUnlinkDeleteTimeout bounds deleting the ratings after an unlink.
	// The unlink holds the lockout (imdbLinkMinGap) while it deletes, so no
	// new link can write rows meanwhile; the delete must end well within it.
	ratingsUnlinkDeleteTimeout = 20 * time.Second
)

// msgRatingsLockedOut is the 429 of a ratings link or unlink inside the
// lockout of a read.
const msgRatingsLockedOut = "Your IMDb ratings were read or unlinked a moment ago. Try again in a minute."

// msgRatingsNotPublic is the 404 of a link to ratings IMDb will not show.
const msgRatingsNotPublic = "IMDb does not show the ratings of that user publicly. Make your ratings public on IMDb (Account settings, then Privacy), then try again."

// IMDbRatingsLinkRequest is the body of PUT /api/me/imdb/ratings.
type IMDbRatingsLinkRequest struct {
	// Source is an IMDb user ID (ur…) or an IMDb URL containing one.
	Source string `json:"source" example:"https://www.imdb.com/user/ur12345678/ratings"`
}

// IMDbRatingsLinkResponse is the body of a successful PUT /api/me/imdb/ratings.
type IMDbRatingsLinkResponse struct {
	IMDbRatings models.IMDbRatingsLink `json:"imdb_ratings"`
	Result      IMDbRatingsLinkResult  `json:"result"`
}

// IMDbRatingsLinkResult says what the first read of newly linked ratings did.
type IMDbRatingsLinkResult struct {
	// Total is the number of ratings IMDb reported.
	Total int `json:"total" example:"344"`
	// Skipped counts ratings of episodes, games and other titles that are
	// not films or series; they are not stored.
	Skipped int `json:"skipped" example:"3"`
	// Stored counts the user's stored ratings now; Matched of them are on
	// the shelf, Unmatched are titles TMDb does not know, and Pending are
	// still to be matched (the daily sync continues).
	Stored    int `json:"stored" example:"341"`
	Matched   int `json:"matched" example:"330"`
	Unmatched int `json:"unmatched" example:"1"`
	Pending   int `json:"pending" example:"10"`
	// Complete is true when every rating was read and every title matched
	// or found unknown.
	Complete bool `json:"complete" example:"false"`
}

// linkIMDbRatingsHandler godoc
// @Summary Link public IMDb ratings
// @Description Links the user's public IMDb ratings (by user ID, ur…, or a URL containing one) for the Rewatch shelf. The ratings are read now: the titles the user rated and their own score (1-10) and date for each. Films and series are stored, in a collection of their own (the watchlist is never touched); episodes, games and other kinds of title are counted as skipped. Titles are matched to TMDb, highest score first, within the time the request has; the daily sync matches the rest and keeps the ratings in step once a day from then on. A rating is removed only after two complete daily reads at least 12 hours apart no longer had it. IMDb does not permit public or commercial use of its data, so this is strictly opt-in and stores only the user's own scores and dates against IMDb title IDs; everything else comes from TMDb. A link request within 60 seconds of a read of the user's ratings (by an earlier request or by the daily sync) is refused with 429. Linking another IMDb user replaces the ratings stored for the previous one: they stay in place until the new link is stored, and are deleted after.
// @Tags Users
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param body body IMDbRatingsLinkRequest true "The IMDb user ID or URL"
// @Success 200 {object} IMDbRatingsLinkResponse "The stored link and what the first read did"
// @Failure 400 {object} ErrorResponse "Not an IMDb user ID or URL; or more than 5000 ratings"
// @Failure 401 {object} ErrorResponse "Unauthorized"
// @Failure 404 {object} ErrorResponse "The user's ratings are not public on IMDb"
// @Failure 429 {object} ErrorResponse "The ratings were read less than 60 seconds ago"
// @Header 429 {integer} Retry-After "Seconds to wait before trying again"
// @Failure 500 {object} ErrorResponse "The link could not be stored"
// @Failure 502 {object} ErrorResponse "IMDb could not be reached"
// @Failure 503 {object} ErrorResponse "IMDb ratings are not configured on this server"
// @Router /api/me/imdb/ratings [put]
func (s *Server) linkIMDbRatingsHandler(c *gin.Context) {
	start := time.Now()
	deadline := imdbLinkDeadline
	if s.reconcileDeadline > 0 {
		deadline = s.reconcileDeadline
	}
	ctx, cancel := context.WithDeadline(c.Request.Context(), start.Add(deadline))
	defer cancel()

	user, ok := s.getUserWithin(ctx, c)
	if !ok {
		return
	}
	var body IMDbRatingsLinkRequest
	if err := c.ShouldBindJSON(&body); err != nil {
		jsonError(c, http.StatusBadRequest, "invalid body")
		return
	}
	imdbUserID, err := imdb.ParseUserID(body.Source)
	if err != nil {
		jsonError(c, http.StatusBadRequest, "Enter an IMDb user ID (ur…) or the link to your IMDb ratings or profile.")
		return
	}
	if s.imdbRatings == nil || !s.reconciler.CanResolve() {
		jsonError(c, http.StatusServiceUnavailable, "IMDb ratings are unavailable")
		return
	}

	// Atomic: two requests cannot both read, and this read is the user's
	// read of the day. It also starts the lease under which the rows are
	// written, and the lockout that keeps an unlink out meanwhile.
	claimed, err := s.db.ClaimIMDbRatingsAttempt(ctx, user.ID, start, imdbLinkMinGap)
	if err != nil {
		log.Printf("imdb ratings link: claim failed: %v", err)
		jsonError(c, http.StatusInternalServerError, "failed to link IMDb ratings")
		return
	}
	if !claimed {
		c.Header("Retry-After", strconv.Itoa(int(imdbLinkMinGap.Seconds())))
		jsonError(c, http.StatusTooManyRequests, msgRatingsLockedOut)
		return
	}
	// The link as it is now, not as it was when the user was loaded: from
	// the claim on, the lockout keeps any other request and the worker from
	// changing it, so this is the link the new one replaces.
	prev, err := s.db.GetIMDbRatingsLink(ctx, user.ID)
	if err != nil {
		log.Printf("imdb ratings link: reading the link failed: %v", err)
		jsonError(c, http.StatusInternalServerError, "failed to link IMDb ratings")
		return
	}

	syncer := ratingsync.New(s.db, s.imdbRatings, s.reconciler)
	fetchCtx, cancelFetch := context.WithTimeout(ctx, ratingsLinkFetchBudget)
	read := syncer.Read(fetchCtx, imdbUserID)
	cancelFetch()
	switch {
	case errors.Is(read.ListErr, imdb.ErrTooLarge):
		jsonError(c, http.StatusBadRequest, "That user has too many ratings to read (more than "+strconv.Itoa(imdb.MaxRatings)+").")
		return
	case errors.Is(read.ListErr, imdb.ErrNotFound) && len(read.List.Entries) == 0,
		errors.Is(read.ScoreErr, imdb.ErrNotFound) && len(read.Scores) == 0:
		jsonError(c, http.StatusNotFound, msgRatingsNotPublic)
		return
	case read.ListErr != nil && len(read.List.Entries) == 0,
		read.ScoreErr != nil && len(read.Scores) == 0:
		// The client's errors carry a status or an error code, never a URL.
		log.Printf("imdb ratings link: read failed: list %v, scores %v", read.ListErr, read.ScoreErr)
		jsonError(c, http.StatusBadGateway, "IMDb could not be reached. Try again in a few minutes.")
		return
	}

	// Linking the same IMDb user again keeps the link's generation, and so
	// its rows, and clears every missing mark first (both strikes against a
	// row must come from reads for the link in force). Linking another IMDb
	// user, or linking for the first time, starts a new generation: the new
	// link starts with no rows, and the earlier link's rows are deleted only
	// once it is stored. Until then they stay the shelf; if storing the link
	// fails, the earlier link and its shelf are as they were.
	at := start.UTC().Truncate(time.Millisecond)
	link := models.IMDbRatingsLink{IMDbUserID: imdbUserID, LinkedAt: at}
	replacing := prev == nil || prev.IMDbUserID != imdbUserID || prev.Generation.IsZero()
	if replacing {
		link.Generation = primitive.NewObjectID()
	} else {
		link.Generation, link.LastSyncedAt = prev.Generation, prev.LastSyncedAt
		prepCtx, cancelPrep := context.WithTimeout(ctx, ratingsLinkPrepareTimeout)
		_, err = s.db.ClearIMDbRatingMissingMarks(prepCtx, user.ID, link.Generation)
		cancelPrep()
		if err != nil {
			log.Printf("imdb ratings link: clearing the missing marks failed: %v", err)
			jsonError(c, http.StatusInternalServerError, "failed to link IMDb ratings")
			return
		}
	}
	if err := s.db.LinkIMDbRatings(ctx, user.ID, link); err != nil {
		log.Printf("imdb ratings link: storing the link failed: %v", err)
		jsonError(c, http.StatusInternalServerError, "failed to link IMDb ratings")
		return
	}
	if replacing && prev != nil {
		// The delete names the replaced link's generation, so even if it
		// reaches the database late, after this lockout and another relink,
		// it cannot take a newer link's rows. The rows it misses are never
		// shown (they are not of the link's generation) and the daily sync
		// deletes them.
		prepCtx, cancelPrep := context.WithTimeout(ctx, ratingsLinkPrepareTimeout)
		if _, err := s.db.DeleteIMDbRatingGenerations(prepCtx, user.ID, []primitive.ObjectID{prev.Generation}); err != nil {
			log.Printf("imdb ratings link: deleting the previous link's rows failed: %v", err)
		}
		cancelPrep()
	}

	lookupBudget := s.resolveBudget
	if lookupBudget <= 0 {
		lookupBudget = max(deadline-imdbLinkWriteReserve-time.Since(start), time.Second)
	}
	res := syncer.Sync(ctx, ratingsync.Request{
		UserID:       user.ID,
		Link:         link,
		Mode:         ratingsync.ModeLink, // stores and updates; never removes
		Read:         read,
		At:           start,
		LookupBudget: lookupBudget,
	})
	if res.Err != nil {
		log.Printf("imdb ratings link: sync stopped early: %v", res.Err)
	}

	// The link is stored; its outcome goes on it even when the deadline was
	// hit, on its own clock.
	storeCtx, cancelStore := context.WithTimeout(context.WithoutCancel(c.Request.Context()), imdbLinkStoreTimeout)
	if _, err := s.db.UpdateIMDbRatingsLink(storeCtx, user.ID, res.State); err != nil {
		log.Printf("imdb ratings link: storing the status failed: %v", err)
	}
	cancelStore()

	s.ensureTitles(ctx, user, res.NewTitles, min(imdbLinkEnsureBudget, deadline-time.Since(start)))

	c.JSON(http.StatusOK, IMDbRatingsLinkResponse{
		IMDbRatings: res.State,
		Result: IMDbRatingsLinkResult{
			Total:     res.State.Total,
			Skipped:   res.State.Skipped,
			Stored:    res.State.Stored,
			Matched:   res.State.Matched,
			Unmatched: res.State.Unmatched,
			Pending:   res.State.Pending,
			Complete:  res.State.LastStatus == models.IMDbStatusOK,
		},
	})
}

// unlinkIMDbRatingsHandler godoc
// @Summary Unlink IMDb ratings
// @Description Stops reading the user's IMDb ratings and deletes every rating stored for them. Unlinking when nothing is linked also succeeds, and deletes any rating left behind. Within 60 seconds of a read of the user's ratings (by a link request or the daily sync), or of an earlier unlink, the answer is 429 with Retry-After and nothing is changed; likewise linking is refused for 60 seconds after an unlink, while its ratings are deleted. On a 500 send the request again after the Retry-After of the 429 it may get: the link may already be gone, but the stored ratings are not.
// @Tags Users
// @Security BearerAuth
// @Success 204 "Unlinked, and the stored ratings deleted"
// @Failure 401 {object} ErrorResponse "Unauthorized"
// @Failure 429 {object} ErrorResponse "The ratings were read less than a minute ago; still linked"
// @Header 429 {integer} Retry-After "Seconds to wait before trying again"
// @Failure 500 {object} ErrorResponse "The link or the ratings could not be removed; try again"
// @Router /api/me/imdb/ratings [delete]
func (s *Server) unlinkIMDbRatingsHandler(c *gin.Context) {
	start := time.Now()
	user, ok := s.getUser(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	locked := func(wait time.Duration) {
		c.Header("Retry-After", strconv.Itoa(max(1, int(math.Ceil(wait.Seconds())))))
		jsonError(c, http.StatusTooManyRequests, msgRatingsLockedOut)
	}
	if at := user.IMDbRatingsAttemptAt; at != nil && start.Sub(*at) < imdbLinkMinGap {
		locked(imdbLinkMinGap - max(0, start.Sub(*at)))
		return
	}
	// The write makes the lockout check itself, atomically: a read claimed
	// since the check above may be writing rows, under a lease that rests on
	// the link staying as it is. It also takes the lockout, so no link can be
	// claimed, stored and written while the rows are deleted below.
	unlinked, err := s.db.UnlinkIMDbRatings(ctx, user.ID, start, imdbLinkMinGap)
	if err != nil {
		log.Printf("imdb ratings unlink failed: %v", err)
		jsonError(c, http.StatusInternalServerError, "failed to unlink IMDb ratings")
		return
	}
	if !unlinked {
		locked(imdbLinkMinGap)
		return
	}
	// The link is gone and the lockout is this unlink's: the rows go now, all
	// of them, on a clock of their own that ends well within the lockout (a
	// client that hangs up must not stop the opt-out halfway). If this fails
	// the request is repeated: an unlinked user's rows are never shown, and
	// the next unlink deletes them.
	//
	// The delete names the generations listed here, within the lockout,
	// rather than every row of the user: a Go deadline does not stop a
	// delete the database already has, and one that ran after the lockout
	// and a relink would otherwise take the new link's rows. The new link's
	// generation is never among those listed.
	delCtx, cancelDel := context.WithTimeout(context.WithoutCancel(ctx), min(ratingsUnlinkDeleteTimeout, imdbLinkMinGap-time.Since(start)))
	defer cancelDel()
	gens, err := s.db.ListIMDbRatingGenerations(delCtx, user.ID)
	if err == nil {
		_, err = s.db.DeleteIMDbRatingGenerations(delCtx, user.ID, gens)
	}
	if err != nil {
		log.Printf("imdb ratings unlink: deleting the ratings failed: %v", err)
		jsonError(c, http.StatusInternalServerError, "unlinked, but the stored ratings could not be deleted; try again")
		return
	}
	c.Status(http.StatusNoContent)
}

// RatingsListResponse is the body of GET /api/ratings.
type RatingsListResponse struct {
	Items []watchlist.RatedItem `json:"items"`
	Meta  RatingsListMeta       `json:"meta"`
}

// RatingsListMeta describes the page and the shelf around it.
type RatingsListMeta struct {
	// Linked is false when the user has not linked IMDb ratings; the list is
	// then empty.
	Linked     bool   `json:"linked"`
	Limit      int    `json:"limit"`
	Offset     int    `json:"offset"`
	Returned   int    `json:"returned"`
	Total      int    `json:"total"`
	NextOffset *int   `json:"next_offset,omitempty"`
	Region     string `json:"region"`
	// Unmatched counts stored ratings of titles TMDb does not know, and
	// Pending ratings not matched to TMDb yet. Neither is listed.
	Unmatched int                   `json:"unmatched"`
	Pending   int                   `json:"pending"`
	Facets    watchlist.RatedFacets `json:"facets"`
}

// listRatingsHandler godoc
// @Summary List rated titles (Rewatch shelf)
// @Description The titles the user rated on IMDb (see PUT /api/me/imdb/ratings), with their own score and when they gave it, TMDb's metadata and streaming availability in the user's region. Ratings not matched to a TMDb title are not listed; meta counts them. Empty, with linked false, when no ratings are linked. Facets count the shelf per service, by availability and ad-free, ignoring the service, availability and no_ads filters.
// @Tags Ratings
// @Security BearerAuth
// @Produce json
// @Param limit query int false "Number of titles to return (0 for all, max 1000)" default(20)
// @Param offset query int false "Number of titles to skip" default(0)
// @Param services query string false "Keep titles streaming on any of these service codes, comma-separated (service is accepted too)"
// @Param available query boolean false "true keeps only titles streaming on one of the user's active services"
// @Param no_ads query boolean false "true keeps only titles that one of the user's services plays without ads, given the plans the user declared (see PATCH /api/me/services)"
// @Param sort query string false "-score (the user's score, default), score, -rating, rating (TMDb's), -rated_at, rated_at, title" default(-score)
// @Success 200 {object} RatingsListResponse "Rated titles with pagination metadata and facets"
// @Header 200 {string} Server-Timing "db, tmdb and total durations in milliseconds"
// @Failure 400 {object} ErrorResponse "Invalid query parameters"
// @Failure 401 {object} ErrorResponse "Unauthorized"
// @Failure 500 {object} ErrorResponse "Failed to fetch ratings"
// @Router /api/ratings [get]
func (s *Server) listRatingsHandler(c *gin.Context) {
	start := time.Now()
	user, ok := s.getUser(c)
	if !ok {
		return
	}
	q := c.Request.URL.Query()
	limit, offset, ok := parseLimitOffset(c)
	if !ok {
		return
	}
	opts := watchlist.RatedOptions{Sort: q.Get("sort"), Limit: limit, Offset: offset}
	if opts.Sort == "" {
		opts.Sort = "-score"
	}
	if !watchlist.RatedSorts[opts.Sort] {
		jsonError(c, http.StatusBadRequest, "invalid sort")
		return
	}
	if opts.Services, ok = parseServiceFilter(append(q["services"], q["service"]...)); !ok {
		jsonError(c, http.StatusBadRequest, "invalid services filter")
		return
	}
	available, ok := parseOptionalBool(q.Get("available"))
	if !ok {
		jsonError(c, http.StatusBadRequest, "invalid available filter")
		return
	}
	opts.Available = available != nil && *available
	if noAds, ok := parseOptionalBool(q.Get("no_ads")); !ok {
		jsonError(c, http.StatusBadRequest, "invalid no_ads filter")
		return
	} else if noAds != nil {
		opts.AdFree = *noAds
	}

	meta := RatingsListMeta{Limit: limit, Offset: offset, Region: user.RegionOr(s.defaultRegion), Facets: watchlist.RatedFacets{Services: map[string]int{}}}
	if user.IMDbRatings == nil {
		// Rows an unlink failed to delete are never shown.
		c.JSON(http.StatusOK, RatingsListResponse{Items: []watchlist.RatedItem{}, Meta: meta})
		return
	}
	view, err := s.lister.Ratings(c.Request.Context(), s.db, user, opts)
	if err != nil {
		log.Printf("ratings: list failed: %v", err)
		jsonError(c, http.StatusInternalServerError, "failed to fetch ratings")
		return
	}
	meta.Linked = true
	meta.Returned, meta.Total, meta.Region = len(view.Items), view.Total, view.Region
	meta.Unmatched, meta.Pending, meta.Facets = view.Unmatched, view.Pending, view.Facets
	if next := offset + len(view.Items); next < view.Total {
		meta.NextOffset = &next
	}
	c.Header("Server-Timing", serverTiming(view.Timings, time.Since(start)))
	c.JSON(http.StatusOK, RatingsListResponse{Items: view.Items, Meta: meta})
}
