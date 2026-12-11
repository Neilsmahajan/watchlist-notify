"use client";

import ServiceLogo from "@/components/ServiceLogo";
import { cx } from "@/components/ui";
import NoAdsToggle from "@/components/watchlist/NoAdsToggle";
import { IconChevronDown } from "@/components/icons";
import { RATED_SORTS, type RatedFilters, type RatedSortKey } from "@/lib/ratings/query";
import { serviceName, type ServiceNames } from "@/lib/services";
import type { Facets } from "@/lib/watchlist/types";

type Props = {
  filters: RatedFilters;
  facets?: Facets;
  names: ServiceNames;
  // Codes of the services the user has.
  mine: Set<string>;
  onChange: (next: RatedFilters) => void;
};

// Sort, "Streaming now", No ads and one chip per service, with counts.
export default function RewatchFilterBar({ filters, facets, names, mine, onChange }: Props) {
  const serviceCounts = facets?.services ?? {};
  const chips = Array.from(new Set([...Object.keys(serviceCounts), ...filters.services]))
    .map((code) => ({ code, count: serviceCounts[code] ?? 0, mine: mine.has(code) }))
    .sort(
      (a, b) =>
        Number(b.mine) - Number(a.mine) || b.count - a.count || a.code.localeCompare(b.code),
    );

  const toggleService = (code: string) => {
    const services = filters.services.includes(code)
      ? filters.services.filter((c) => c !== code)
      : [...filters.services, code];
    onChange({ ...filters, services });
  };

  return (
    <div className="space-y-3">
      <div className="scroll-row -mx-4 gap-2 px-4 sm:mx-0 sm:flex-wrap sm:px-0">
        {/* First on a phone, where the row scrolls sideways; last on a wide screen. */}
        <label className="relative inline-flex shrink-0 snap-start items-center sm:order-last sm:ml-auto">
          <span className="sr-only">Sort by</span>
          <select
            value={filters.sort}
            onChange={(event) => onChange({ ...filters, sort: event.target.value as RatedSortKey })}
            className="h-[38px] appearance-none rounded-full border border-line bg-surface pl-3.5 pr-9 text-[13px] text-fg hover:border-line-strong focus:border-accent focus:outline-none"
          >
            {RATED_SORTS.map((sort) => (
              <option key={sort.value} value={sort.value}>
                {sort.label}
              </option>
            ))}
          </select>
          <IconChevronDown className="pointer-events-none absolute right-3 size-4 text-faint" />
        </label>

        <button
          type="button"
          aria-pressed={filters.available}
          onClick={() => onChange({ ...filters, available: !filters.available })}
          className={cx(
            "inline-flex h-[38px] shrink-0 snap-start items-center gap-2 rounded-full border px-3.5 text-[13px] font-medium transition-colors",
            filters.available
              ? "border-accent bg-accent text-accent-ink"
              : "border-line bg-surface text-fg hover:border-line-strong",
          )}
        >
          <span
            className={cx("size-2 rounded-full", filters.available ? "bg-accent-ink" : "bg-accent")}
            aria-hidden="true"
          />
          Streaming now
          {facets?.available !== undefined && (
            <span className="slate opacity-70">{facets.available}</span>
          )}
        </button>

        <NoAdsToggle
          pressed={filters.noAds}
          onChange={(noAds) => onChange({ ...filters, noAds })}
          count={facets?.ad_free}
        />

      </div>

      {chips.length > 0 && (
        <div
          role="group"
          aria-label="Filter by service"
          className="scroll-row -mx-4 gap-2 px-4 sm:mx-0 sm:flex-wrap sm:px-0"
        >
          {chips.map((chip) => {
            const selected = filters.services.includes(chip.code);
            const name = serviceName(chip.code, names);
            return (
              <button
                key={chip.code}
                type="button"
                aria-pressed={selected}
                onClick={() => toggleService(chip.code)}
                title={chip.mine ? `${name} (one of your services)` : name}
                className={cx(
                  "inline-flex h-9 shrink-0 snap-start items-center gap-2 rounded-full border py-1 pl-1 pr-3 text-[13px] transition-colors",
                  selected
                    ? "border-fg bg-fg text-bg"
                    : "border-line bg-surface text-fg hover:border-line-strong",
                  !chip.mine && !selected && "text-muted",
                )}
              >
                <ServiceLogo code={chip.code} name={name} labelled className="size-7 rounded-full" />
                <span className="whitespace-nowrap">{name}</span>
                <span className="slate opacity-60">{chip.count}</span>
              </button>
            );
          })}
        </div>
      )}
    </div>
  );
}
