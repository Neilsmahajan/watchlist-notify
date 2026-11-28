// The Rewatch page's filters live in the address bar, like the watchlist's.
// "Streaming now" is on unless the address says otherwise (available=0),
// because the point of the page is picking something to watch tonight.

export const PAGE_SIZE = 48;

export type RatedSortKey = "-score" | "-rating" | "-rated_at" | "title";

export const RATED_SORTS: { value: RatedSortKey; label: string }[] = [
  { value: "-score", label: "Your score" },
  { value: "-rating", label: "Rating" },
  { value: "-rated_at", label: "Date rated" },
  { value: "title", label: "Title A–Z" },
];

export const DEFAULT_RATED_SORT: RatedSortKey = "-score";

export type RatedFilters = {
  services: string[];
  available: boolean;
  noAds: boolean;
  sort: RatedSortKey;
};

type ParamSource =
  | URLSearchParams
  | { get(name: string): string | null }
  | Record<string, string | string[] | undefined>;

function read(source: ParamSource, name: string): string {
  if (typeof (source as URLSearchParams).get === "function") {
    return (source as URLSearchParams).get(name) ?? "";
  }
  const value = (source as Record<string, string | string[] | undefined>)[name];
  return (Array.isArray(value) ? value[0] : value) ?? "";
}

export function parseRatedFilters(source: ParamSource): RatedFilters {
  const sort = read(source, "sort");
  const services = read(source, "service")
    .split(",")
    .map((code) => code.trim().toLowerCase())
    .filter((code, index, all) => /^[a-z0-9_]{2,32}$/.test(code) && all.indexOf(code) === index)
    .slice(0, 18);
  return {
    services,
    available: !["0", "false"].includes(read(source, "available")),
    noAds: ["1", "true"].includes(read(source, "no_ads")),
    sort: RATED_SORTS.some((s) => s.value === sort) ? (sort as RatedSortKey) : DEFAULT_RATED_SORT,
  };
}

// The address-bar form: defaults left out, stable order.
export function ratedFiltersToSearch(filters: RatedFilters): string {
  const params = new URLSearchParams();
  if (!filters.available) params.set("available", "0");
  if (filters.noAds) params.set("no_ads", "1");
  if (filters.services.length) params.set("service", filters.services.join(","));
  if (filters.sort !== DEFAULT_RATED_SORT) params.set("sort", filters.sort);
  return params.toString();
}

// The API form of the same filters, for one page of results.
export function ratedFiltersToApiQuery(
  filters: RatedFilters,
  offset = 0,
  limit = PAGE_SIZE,
): string {
  const params = new URLSearchParams();
  if (filters.available) params.set("available", "true");
  if (filters.noAds) params.set("no_ads", "true");
  if (filters.services.length) params.set("services", filters.services.join(","));
  params.set("sort", filters.sort);
  params.set("limit", String(limit));
  if (offset > 0) params.set("offset", String(offset));
  return params.toString();
}

// Filters that narrow the shelf beyond how it opens: streaming now is the
// default, so only turning it off or adding another counts.
export function narrowed(filters: RatedFilters): boolean {
  return filters.noAds || filters.services.length > 0 || !filters.available;
}
