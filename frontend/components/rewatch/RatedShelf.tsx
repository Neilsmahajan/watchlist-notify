"use client";

import { useState } from "react";
import RatedDialog from "@/components/rewatch/RatedDialog";
import RatedTile from "@/components/rewatch/RatedTile";
import type { RatedTitle } from "@/lib/ratings/types";
import type { ServiceNames } from "@/lib/services";

// One row of the user's top-scored rated titles on the home page, in the
// same sideways-scrolling row as the watchlist's shelves.
export default function RatedShelf({
  items,
  names,
  label,
}: {
  items: RatedTitle[];
  names: ServiceNames;
  label: string;
}) {
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const selected = items.find((item) => item.imdb_id === selectedId) ?? null;

  return (
    <>
      <ul
        aria-label={label}
        className="scroll-row -mx-4 scroll-px-4 gap-3 px-4 pb-2 sm:-mx-6 sm:scroll-px-6 sm:gap-4 sm:px-6 lg:-mx-8 lg:scroll-px-8 lg:px-8 [&>li]:w-[29%] [&>li]:shrink-0 [&>li]:snap-start sm:[&>li]:w-[150px] lg:[&>li]:w-[168px]"
      >
        {items.map((rated, index) => (
          <RatedTile
            key={rated.imdb_id}
            rated={rated}
            names={names}
            onOpen={(opened) => setSelectedId(opened.id)}
            eager={index < 4}
          />
        ))}
      </ul>
      <RatedDialog rated={selected} names={names} onClose={() => setSelectedId(null)} />
    </>
  );
}
