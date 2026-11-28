package watchlist

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/neilsmahajan/watchlist-notify/internal/models"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

// RatingsStore is the persistence the Rewatch shelf needs: two queries,
// whatever the number of ratings.
type RatingsStore interface {
	ListIMDbRatings(ctx context.Context, userID, generation primitive.ObjectID) ([]*models.IMDbRating, error)
	GetTitles(ctx context.Context, keys []string, regions []string) (map[string]*models.Title, error)
}

// RatedSorts are the sort keys RatedOptions.Sort accepts.
var RatedSorts = map[string]bool{
	"-score": true, "score": true,
	"-rating": true, "rating": true,
	"-rated_at": true, "rated_at": true,
	"title": true,
}

// RatedOptions selects, orders and pages the shelf.
type RatedOptions struct {
	// Services keeps titles streaming on at least one of these service codes.
	Services []string
	// Available keeps only titles streaming on one of the user's active
	// services.
	Available bool
	// AdFree keeps only titles one of the user's services plays without ads
	// on their plan.
	AdFree bool
	// Sort is one of RatedSorts; anything else means "-score".
	Sort   string
	Limit  int // 0 means no limit
	Offset int
}

// RatedItem is one title the user rated on IMDb, with the user's score and
// TMDb's metadata and availability.
type RatedItem struct {
	IMDbID    string    `json:"imdb_id" example:"tt0133093"`
	MediaType string    `json:"media_type" example:"movie"`
	TMDbID    int       `json:"tmdb_id" example:"603"`
	Score     int       `json:"score" example:"9"`
	RatedAt   time.Time `json:"rated_at"`
	// Title and the rest come from TMDb; they are empty until the title's
	// metadata has been fetched.
	Title      string   `json:"title,omitempty" example:"The Matrix"`
	Year       int      `json:"year,omitempty" example:"1999"`
	PosterPath string   `json:"poster_path,omitempty"`
	Runtime    int      `json:"runtime,omitempty"`
	Genres     []string `json:"genres,omitempty"`
	// Rating is TMDb's audience rating, not the user's score.
	Rating   float64 `json:"rating,omitempty" example:"8.2"`
	Overview string  `json:"overview,omitempty"`
	// Availability is null while the title has no stored snapshot.
	Availability *Availability `json:"availability"`

	services map[string]bool
}

func (it *RatedItem) available() bool {
	return it.Availability != nil && len(it.Availability.Providers) > 0
}

func (it *RatedItem) adFree() bool {
	return it.Availability != nil && it.Availability.AdFree
}

// RatedFacets count the shelf behind each filter value. They ignore the
// service and availability filters, like the watchlist's.
type RatedFacets struct {
	Services    map[string]int `json:"services"`
	Available   int            `json:"available"`
	Unavailable int            `json:"unavailable"`
	// AdFree counts the titles one of the user's services plays without ads.
	AdFree int `json:"ad_free"`
}

// RatedView is the shelf.
type RatedView struct {
	Items []RatedItem
	// Total is the number of titles matching the filters, before paging.
	Total  int
	Facets RatedFacets
	Region string
	// Unmatched counts ratings of titles TMDb does not know, and Pending
	// ratings not matched yet. Neither is on the shelf.
	Unmatched int
	Pending   int
	Timings   Timings
}

// Ratings builds the user's Rewatch shelf: their matched IMDb ratings with
// availability in their region. Like List it loads everything and filters,
// counts and sorts in memory; titles without a stored snapshot are fetched
// within MissBudget.
func (l *Lister) Ratings(ctx context.Context, store RatingsStore, user *models.User, opts RatedOptions) (*RatedView, error) {
	region := user.RegionOr(l.defaultRegion)
	view := &RatedView{Region: region, Facets: RatedFacets{Services: map[string]int{}}}

	if user.IMDbRatings == nil {
		return view, nil
	}
	dbStart := time.Now()
	// Only the rows of the link in force: an earlier link's rows that are
	// not deleted yet never surface.
	rows, err := store.ListIMDbRatings(ctx, user.ID, user.IMDbRatings.Generation)
	if err != nil {
		return nil, err
	}
	var refs []models.TitleRef
	var keys []string
	seen := make(map[string]bool, len(rows))
	var matched []*models.IMDbRating
	for _, row := range rows {
		ref, ok := row.TitleRef()
		switch {
		case ok:
			matched = append(matched, row)
		case row.UnmatchedAt != nil:
			view.Unmatched++
			continue
		default:
			view.Pending++
			continue
		}
		if !seen[ref.Key()] {
			seen[ref.Key()] = true
			refs = append(refs, ref)
			keys = append(keys, ref.Key())
		}
	}
	titles := map[string]*models.Title{}
	if len(keys) > 0 {
		if titles, err = store.GetTitles(ctx, keys, []string{region}); err != nil {
			return nil, err
		}
		if titles == nil {
			titles = map[string]*models.Title{}
		}
	}
	view.Timings.DB = time.Since(dbStart)

	if missing := withoutSnapshot(refs, titles, region); len(missing) > 0 && l.ensurer != nil {
		tmdbStart := time.Now()
		fetchCtx, cancel := context.WithTimeout(ctx, l.missBudget)
		for key, title := range l.ensurer.Ensure(fetchCtx, missing, titles, region) {
			titles[key] = title
		}
		cancel()
		view.Timings.TMDb = time.Since(tmdbStart)
	}

	active, adPlans := user.ActiveServiceCodes(), user.AdPlanCodes()
	items := make([]RatedItem, 0, len(matched))
	for _, row := range matched {
		items = append(items, joinRating(row, titles, region, active, adPlans))
	}
	for i := range items {
		for code := range items[i].services {
			view.Facets.Services[code]++
		}
		if items[i].available() {
			view.Facets.Available++
		} else {
			view.Facets.Unavailable++
		}
		if items[i].adFree() {
			view.Facets.AdFree++
		}
	}

	kept := items[:0]
	for _, it := range items {
		if opts.Available && !it.available() {
			continue
		}
		if opts.AdFree && !it.adFree() {
			continue
		}
		if len(opts.Services) > 0 && !anyService(it.services, opts.Services) {
			continue
		}
		kept = append(kept, it)
	}
	items = kept

	sortRated(items, opts.Sort)
	view.Total = len(items)
	if opts.Offset > 0 {
		if opts.Offset >= len(items) {
			items = items[:0]
		} else {
			items = items[opts.Offset:]
		}
	}
	if opts.Limit > 0 && len(items) > opts.Limit {
		items = items[:opts.Limit]
	}
	view.Items = items
	return view, nil
}

func anyService(have map[string]bool, want []string) bool {
	for _, code := range want {
		if have[code] {
			return true
		}
	}
	return false
}

func joinRating(row *models.IMDbRating, titles map[string]*models.Title, region string, active, adPlans map[string]bool) RatedItem {
	it := RatedItem{
		IMDbID: row.IMDbID, MediaType: row.MediaType, TMDbID: row.TMDbID,
		Score: row.Score, RatedAt: row.RatedAt,
	}
	ref, _ := row.TitleRef()
	title := titles[ref.Key()]
	if title == nil {
		return it
	}
	it.Title, it.Year = title.Title, title.Year
	it.PosterPath, it.Runtime, it.Genres = title.PosterPath, title.Runtime, title.Genres
	it.Rating, it.Overview = title.Rating, title.Overview
	snap, ok := title.Snapshot(region)
	if !ok {
		return it
	}
	it.Availability = BuildAvailability(snap, region, active, adPlans)
	it.services = make(map[string]bool)
	for _, svc := range snap.Services() {
		it.services[svc.Code] = true
	}
	return it
}

// sortRated orders the shelf. Ties go to the higher score, then the more
// recent rating, then the IMDb ID, so the order is stable.
func sortRated(items []RatedItem, key string) {
	if !RatedSorts[key] {
		key = "-score"
	}
	field, desc := strings.TrimPrefix(key, "-"), strings.HasPrefix(key, "-")
	var cmp func(a, b *RatedItem) int
	var missing func(*RatedItem) bool
	switch field {
	case "rating":
		cmp = func(a, b *RatedItem) int { return compareFloat(a.Rating, b.Rating) }
		missing = func(it *RatedItem) bool { return it.Rating == 0 }
	case "rated_at":
		cmp = func(a, b *RatedItem) int { return a.RatedAt.Compare(b.RatedAt) }
	case "title":
		cmp = func(a, b *RatedItem) int { return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)) }
		missing = func(it *RatedItem) bool { return it.Title == "" }
	default: // score
		cmp = func(a, b *RatedItem) int { return a.Score - b.Score }
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := &items[i], &items[j]
		if missing != nil {
			if ma, mb := missing(a), missing(b); ma != mb {
				return mb
			}
		}
		c := cmp(a, b)
		if desc {
			c = -c
		}
		if c != 0 {
			return c < 0
		}
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if !a.RatedAt.Equal(b.RatedAt) {
			return a.RatedAt.After(b.RatedAt)
		}
		return a.IMDbID < b.IMDbID
	})
}
