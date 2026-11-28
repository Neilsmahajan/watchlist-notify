"use client";

import TitleDialog from "@/components/watchlist/TitleDialog";
import { formatDate } from "@/lib/format";
import type { RatedTitle } from "@/lib/ratings/types";
import { ratedToItem } from "@/lib/ratings/types";
import type { ServiceNames } from "@/lib/services";

// The watchlist's detail view for a rated title: where it streams, plus the
// user's own score. There is nothing to edit here; ratings live on IMDb.
export default function RatedDialog({
  rated,
  names,
  onClose,
}: {
  rated: RatedTitle | null;
  names: ServiceNames;
  onClose: () => void;
}) {
  const date = formatDate(rated?.rated_at);
  return (
    <TitleDialog
      item={rated ? ratedToItem(rated) : null}
      names={names}
      onClose={onClose}
      highlight={
        rated && (
          <p className="mt-4 inline-flex items-baseline gap-2 rounded-2xl bg-accent-soft px-4 py-2.5 text-accent-text">
            <span className="text-sm">Your score</span>
            <span className="display text-3xl">{rated.score}</span>
            <span className="text-sm">/10</span>
          </p>
        )
      }
      readOnlyNote={
        rated && (
          <p className="text-xs text-faint">
            {date ? `You rated this on ${date}` : "From your IMDb ratings"}. Change a score on
            IMDb and it follows here at the next daily sync.
          </p>
        )
      }
    />
  );
}
