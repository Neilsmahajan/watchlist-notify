"use client";

import { useSearchParams } from "next/navigation";
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import RatedDialog from "@/components/rewatch/RatedDialog";
import RatedTile from "@/components/rewatch/RatedTile";
import RewatchFilterBar from "@/components/rewatch/RewatchFilterBar";
import { Button, EmptyState, Notice, Spinner, cx } from "@/components/ui";
import { redirectToLogin } from "@/lib/auth/client";
import {
  PAGE_SIZE,
  narrowed,
  parseRatedFilters,
  ratedFiltersToApiQuery,
  ratedFiltersToSearch,
  type RatedFilters,
} from "@/lib/ratings/query";
import type { RatedTitle, RatingsMeta, RatingsPage } from "@/lib/ratings/types";
import type { ServiceNames } from "@/lib/services";
import { readError } from "@/lib/watchlist/client";
import type { Service } from "@/lib/watchlist/types";

type Props = {
  // The first page, rendered on the server for the filters in the address.
  initialPage: RatingsPage | null;
  initialError?: string | null;
  services: Service[];
  // What to show when no ratings are linked, and when they are linked but no
  // title has come through yet.
  notLinked: ReactNode;
  waiting: ReactNode;
};

type Loaded = {
  key: string; // the filters these items belong to, as a query string
  items: RatedTitle[];
  meta: RatingsMeta;
  offset: number;
  // Set when a page came back empty, so "load more" cannot loop.
  exhausted: boolean;
};

class HttpError extends Error {
  constructor(
    message: string,
    public status: number,
  ) {
    super(message);
  }
}

function mergeItems(current: RatedTitle[], more: RatedTitle[]): RatedTitle[] {
  const seen = new Set(current.map((item) => item.imdb_id));
  return [...current, ...more.filter((item) => !seen.has(item.imdb_id))];
}

// The Rewatch page: rated titles as a poster grid. Filters are the address
// bar's query string, as on the watchlist; the server renders the first page
// and this component fetches the rest, 48 at a time.
export default function RewatchBrowser({
  initialPage,
  initialError = null,
  services,
  notLinked,
  waiting,
}: Props) {
  const searchParams = useSearchParams();
  const filters = useMemo(() => parseRatedFilters(searchParams), [searchParams]);
  const key = ratedFiltersToSearch(filters);

  const [data, setData] = useState<Loaded | null>(() =>
    initialPage
      ? {
          key,
          items: initialPage.items ?? [],
          meta: initialPage.meta,
          offset: initialPage.items?.length ?? 0,
          exhausted: false,
        }
      : null,
  );
  const [error, setError] = useState<string | null>(initialError);
  const [loading, setLoading] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [moreError, setMoreError] = useState<string | null>(null);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [retry, setRetry] = useState(0);

  const names = useMemo<ServiceNames>(
    () => Object.fromEntries(services.map((s) => [s.code, s.name])),
    [services],
  );
  const mine = useMemo(
    () => new Set(services.filter((s) => s.active).map((s) => s.code)),
    [services],
  );

  const fetchPage = useCallback(
    async (
      forFilters: RatedFilters,
      offset: number,
      limit: number = PAGE_SIZE,
      signal?: AbortSignal,
    ): Promise<RatingsPage> => {
      const response = await fetch(`/api/ratings?${ratedFiltersToApiQuery(forFilters, offset, limit)}`, {
        headers: { Accept: "application/json" },
        signal,
      });
      if (response.status === 401) {
        redirectToLogin();
        throw new HttpError("Your session has expired. Signing you in again.", 401);
      }
      if (!response.ok) {
        throw new HttpError(
          await readError(response, "Your ratings could not be loaded."),
          response.status,
        );
      }
      const page = (await response.json()) as RatingsPage;
      return { items: page.items ?? [], meta: page.meta };
    },
    [],
  );

  // Load the first page whenever the filters are not the ones on screen.
  const shownKey = data?.key;
  useEffect(() => {
    if (shownKey === key && retry === 0) return;
    const controller = new AbortController();
    setLoading(true);
    setError(null);
    setMoreError(null);
    fetchPage(filters, 0, PAGE_SIZE, controller.signal)
      .then((page) => {
        setData({ key, items: page.items, meta: page.meta, offset: page.items.length, exhausted: false });
        setLoading(false);
      })
      .catch((cause: unknown) => {
        if (controller.signal.aborted) return;
        setError(cause instanceof Error ? cause.message : "Your ratings could not be loaded.");
        setLoading(false);
      });
    return () => controller.abort();
    // `filters` is derived from `key`; `shownKey` only gates the first run.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, retry, fetchPage]);

  const setFilters = useCallback((next: RatedFilters) => {
    const query = ratedFiltersToSearch(next);
    window.history.pushState(null, "", query ? `/rewatch?${query}` : "/rewatch");
  }, []);

  const current = data && data.key === key ? data : null;
  const canLoadMore = Boolean(current && !current.exhausted && current.offset < current.meta.total);

  const loadMore = useCallback(async () => {
    if (!current || loading || loadingMore || !canLoadMore) return;
    setLoadingMore(true);
    setMoreError(null);
    try {
      const page = await fetchPage(filters, current.offset);
      setData((latest) =>
        latest && latest.key === current.key
          ? {
              ...latest,
              items: mergeItems(latest.items, page.items),
              meta: page.meta,
              offset: latest.offset + page.items.length,
              exhausted: page.items.length === 0,
            }
          : latest,
      );
    } catch (cause) {
      setMoreError(cause instanceof Error ? cause.message : "More titles could not be loaded.");
    } finally {
      setLoadingMore(false);
    }
  }, [current, loading, loadingMore, canLoadMore, fetchPage, filters]);

  const sentinel = useRef<HTMLDivElement>(null);
  const loadMoreRef = useRef(loadMore);
  loadMoreRef.current = loadMore;
  useEffect(() => {
    const node = sentinel.current;
    if (!node || !canLoadMore || moreError) return;
    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((entry) => entry.isIntersecting)) void loadMoreRef.current();
      },
      { rootMargin: "800px 0px" },
    );
    observer.observe(node);
    return () => observer.disconnect();
  }, [canLoadMore, moreError, current?.items.length]);

  const items = data?.items ?? [];
  const selected = selectedId ? (items.find((item) => item.imdb_id === selectedId) ?? null) : null;
  const meta = (current ?? data)?.meta;
  const total = meta?.total ?? 0;
  const facets = meta?.facets;
  const isNarrowed = narrowed(filters);
  // The facets ignore the service, availability and ad-free filters, so they
  // count the whole shelf.
  const shelfSize = facets ? (facets.available ?? 0) + (facets.unavailable ?? 0) : total;

  if (!data && error) {
    return (
      <Notice
        tone="error"
        action={
          <Button size="sm" variant="secondary" onClick={() => setRetry((n) => n + 1)} loading={loading}>
            Try again
          </Button>
        }
      >
        {error}
      </Notice>
    );
  }

  if (meta && !meta.linked) return <>{notLinked}</>;
  if (current && meta?.linked && shelfSize === 0) return <>{waiting}</>;

  const pending = meta?.pending ?? 0;
  const unmatched = meta?.unmatched ?? 0;
  const widen = () => setFilters({ ...filters, available: false, noAds: false, services: [] });

  return (
    <div>
      <RewatchFilterBar filters={filters} facets={facets} names={names} mine={mine} onChange={setFilters} />

      <div className="mb-4 mt-6 flex min-h-6 items-center justify-between gap-4">
        <p className="slate text-muted" aria-live="polite">
          {loading ? (
            <span className="inline-flex items-center gap-2">
              <Spinner className="size-3.5" /> Loading
            </span>
          ) : (
            <>
              {total.toLocaleString("en-US")} {total === 1 ? "title" : "titles"}
              {filters.available ? " streaming now" : ""}
            </>
          )}
        </p>
        {isNarrowed && (
          <button
            type="button"
            onClick={() => setFilters({ ...filters, available: true, noAds: false, services: [] })}
            className="text-[13px] text-accent-text underline-offset-4 hover:underline"
          >
            Reset filters
          </button>
        )}
      </div>

      {error && (
        <Notice
          tone="error"
          className="mb-6"
          action={
            <Button size="sm" variant="secondary" onClick={() => setRetry((n) => n + 1)}>
              Try again
            </Button>
          }
        >
          {error}
        </Notice>
      )}

      {items.length === 0 && !loading && !error ? (
        <EmptyState
          title={filters.available ? "Nothing you rated is streaming right now" : "Nothing matches"}
          action={
            <Button variant="secondary" onClick={widen}>
              {filters.available ? "Show everything you rated" : "Clear filters"}
            </Button>
          }
        >
          {filters.noAds
            ? "None of your rated titles plays without ads on your services. Loosen the filter, or check your plans in settings."
            : filters.available
              ? "Titles you rated show up here when one of your services has them. Turn off Streaming now to see them all."
              : "No rated title fits those filters. Loosen one, or clear them all."}
        </EmptyState>
      ) : (
        <ul
          className={cx("poster-grid transition-opacity duration-200", loading && "opacity-45")}
          aria-busy={loading}
        >
          {items.map((rated, index) => (
            <RatedTile
              key={rated.imdb_id}
              rated={rated}
              names={names}
              onOpen={(opened) => setSelectedId(opened.id)}
              eager={index < 6}
            />
          ))}
        </ul>
      )}

      <div ref={sentinel} aria-hidden="true" />

      {(canLoadMore || moreError) && !loading && (
        <div className="mt-10 flex flex-col items-center gap-3">
          {moreError && <Notice tone="error">{moreError}</Notice>}
          <Button variant="secondary" onClick={() => void loadMore()} loading={loadingMore}>
            {loadingMore
              ? "Loading"
              : `Show more (${Math.max(0, total - (current?.offset ?? 0)).toLocaleString("en-US")} left)`}
          </Button>
        </div>
      )}

      {(pending > 0 || unmatched > 0) && (
        <p className="mt-10 text-sm leading-relaxed text-muted">
          {pending > 0 &&
            `${pending.toLocaleString("en-US")} more ${pending === 1 ? "rating is" : "ratings are"} still being matched and will appear after the next daily sync. `}
          {unmatched > 0 &&
            `${unmatched.toLocaleString("en-US")} ${unmatched === 1 ? "title" : "titles"} could not be matched to a film or series and ${unmatched === 1 ? "is" : "are"} left out.`}
        </p>
      )}

      <RatedDialog rated={selected} names={names} onClose={() => setSelectedId(null)} />
    </div>
  );
}
