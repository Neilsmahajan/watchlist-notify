"use client";

import Link from "next/link";
import { cx } from "@/components/ui";

const BASE =
  "inline-flex h-[38px] shrink-0 snap-start items-center gap-2 rounded-full border px-3.5 text-[13px] font-medium transition-colors";

// The "No ads" filter: keeps titles that one of your services plays without
// ads, given the plans you marked in settings. It is the same pill wherever it
// appears (the watchlist's filter bar, the home page's shelf), so give it
// either onChange, for a filter held in client state, or href, for one held in
// the address that a server page reads.
export default function NoAdsToggle({
  pressed,
  onChange,
  href,
  count,
  className,
}: {
  pressed: boolean;
  // Called with the new value.
  onChange?: (next: boolean) => void;
  // Where pressing the toggle goes: the address with the filter flipped.
  href?: string;
  // How many titles qualify, when known.
  count?: number;
  className?: string;
}) {
  const classes = cx(
    BASE,
    pressed
      ? "border-accent bg-accent text-accent-ink"
      : "border-line bg-surface text-fg hover:border-line-strong",
    className,
  );
  const content = (
    <>
      <span
        className={cx("size-2 rounded-full", pressed ? "bg-accent-ink" : "bg-accent")}
        aria-hidden="true"
      />
      No ads
      {count !== undefined && <span className="slate opacity-70">{count}</span>}
    </>
  );

  if (href !== undefined) {
    return (
      <Link href={href} aria-pressed={pressed} replace scroll={false} className={classes}>
        {content}
      </Link>
    );
  }
  return (
    <button type="button" aria-pressed={pressed} onClick={() => onChange?.(!pressed)} className={classes}>
      {content}
    </button>
  );
}
