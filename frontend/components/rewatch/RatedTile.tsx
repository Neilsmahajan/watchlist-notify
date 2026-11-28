import TitleTile from "@/components/watchlist/TitleTile";
import { IconStar } from "@/components/icons";
import { formatDate, formatRating } from "@/lib/format";
import { ratedToItem, type RatedTitle } from "@/lib/ratings/types";
import type { ServiceNames } from "@/lib/services";
import type { WatchlistItem } from "@/lib/watchlist/types";

// The user's own score, as a pill on the poster.
function ScoreBadge({ score }: { score: number }) {
  return (
    <span
      className="slate absolute left-1.5 top-1.5 inline-flex items-center gap-1 rounded-full bg-accent px-2 py-[3px] text-[11px] font-semibold text-accent-ink shadow-sm"
      aria-hidden="true"
    >
      <IconStar className="size-3" />
      {score}
    </span>
  );
}

// The user's score and how it compares, under the title.
export function ScoreCaption({ rated }: { rated: RatedTitle }) {
  const tmdb = formatRating(rated.rating);
  const date = formatDate(rated.rated_at);
  return (
    <>
      <span className="mt-1.5 block text-[13px] font-semibold text-accent-text">
        Your score {rated.score}/10
      </span>
      {(tmdb || date) && (
        <span className="slate mt-1 block text-faint [overflow-wrap:anywhere]">
          {[tmdb ? `TMDb ${tmdb}` : "", date ? `Rated ${date}` : ""].filter(Boolean).join(" · ")}
        </span>
      )}
    </>
  );
}

// A rated title as a poster tile: the watchlist's tile with the score on it.
export default function RatedTile({
  rated,
  names,
  onOpen,
  eager,
}: {
  rated: RatedTitle;
  names: ServiceNames;
  onOpen: (item: WatchlistItem) => void;
  eager?: boolean;
}) {
  return (
    <TitleTile
      item={ratedToItem(rated)}
      names={names}
      onOpen={onOpen}
      eager={eager}
      badge={<ScoreBadge score={rated.score} />}
      caption={<ScoreCaption rated={rated} />}
    />
  );
}
