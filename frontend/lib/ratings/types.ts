import type { Availability, Facets, WatchlistItem } from "@/lib/watchlist/types";

// One title the user rated on IMDb, with TMDb's details and where it streams.
// `score` is the user's own 1-10; `rating` is TMDb's community rating (IMDb's
// is deliberately not stored).
export type RatedTitle = {
  imdb_id: string;
  media_type: "movie" | "tv";
  tmdb_id: number;
  score: number;
  rated_at?: string;
  title?: string;
  year?: number;
  poster_path?: string;
  runtime?: number;
  genres?: string[];
  rating?: number;
  overview?: string;
  availability?: Availability | null;
};

export type RatingsMeta = {
  linked: boolean;
  limit: number;
  offset: number;
  returned: number;
  total: number;
  next_offset?: number;
  region?: string;
  // Ratings of titles TMDb does not know, and ratings not matched yet. Neither
  // is on the shelf.
  unmatched?: number;
  pending?: number;
  facets?: Facets;
};

export type RatingsPage = {
  items: RatedTitle[];
  meta: RatingsMeta;
};

// The user's link to their IMDb ratings, as GET /api/me reports it.
export type ImdbRatingsLink = {
  imdb_user_id: string;
  linked_at?: string;
  last_attempt_at?: string;
  last_synced_at?: string;
  last_status?: "ok" | "partial" | "failed" | "not_found";
  last_error?: string;
  total?: number;
  skipped?: number;
  stored?: number;
  matched?: number;
  unmatched?: number;
  pending?: number;
};

// A rated title in the watchlist's shape, so the poster tile and the detail
// dialog can draw it. The IMDb ID stands in for the item ID, and no title is
// ever "watching" or "finished" here.
export function ratedToItem(rated: RatedTitle): WatchlistItem {
  return {
    id: rated.imdb_id,
    title: rated.title || "Untitled",
    type: rated.media_type === "tv" ? "show" : "movie",
    status: "planned",
    year: rated.year,
    tmdb_id: rated.tmdb_id,
    imdb_id: rated.imdb_id,
    poster_path: rated.poster_path,
    runtime: rated.runtime,
    genres: rated.genres,
    rating: rated.rating,
    overview: rated.overview,
    availability: rated.availability,
  };
}
