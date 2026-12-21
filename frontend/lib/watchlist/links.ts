import type { Provider, WatchlistType } from "./types";

// A title's page on each service's own site, by providerKey.
export type WatchLinks = Record<string, string>;

// Stores that only rent or sell have no service code.
export function providerKey(provider: Pick<Provider, "code" | "name">): string {
  return provider.code || provider.name;
}

// Kept until the page is reloaded, so reopening a title does not ask again.
const cache = new Map<string, WatchLinks>();

export async function fetchWatchLinks(
  tmdbId: number,
  type: WatchlistType,
  region: string,
): Promise<WatchLinks> {
  const query = new URLSearchParams({ type: type === "movie" ? "movie" : "tv", region });
  const url = `/api/availability/${tmdbId}/links?${query}`;
  const known = cache.get(url);
  if (known) return known;

  const response = await fetch(url, { headers: { Accept: "application/json" } });
  if (!response.ok) throw new Error(`links: status ${response.status}`);
  const body = (await response.json()) as {
    links?: (Pick<Provider, "code" | "name"> & { url: string })[];
  };
  const links: WatchLinks = {};
  for (const link of body.links ?? []) links[providerKey(link)] = link.url;
  cache.set(url, links);
  return links;
}
