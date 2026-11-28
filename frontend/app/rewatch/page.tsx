import type { Metadata } from "next";
import RewatchBrowser from "@/components/rewatch/RewatchBrowser";
import { Button, EmptyState, PageHeading, PageShell } from "@/components/ui";
import { getRatings, getServices } from "@/lib/api/backend";
import { requireSession } from "@/lib/auth/session";
import {
  parseRatedFilters,
  ratedFiltersToApiQuery,
  ratedFiltersToSearch,
} from "@/lib/ratings/query";

export const metadata: Metadata = {
  title: "Rewatch",
  robots: { index: false },
};

type PageProps = {
  searchParams: Promise<Record<string, string | string[] | undefined>>;
};

export default async function RewatchPage({ searchParams }: PageProps) {
  const filters = parseRatedFilters(await searchParams);
  const query = ratedFiltersToSearch(filters);
  const { token } = await requireSession(query ? `/rewatch?${query}` : "/rewatch");

  const [list, services] = await Promise.all([
    getRatings(token, ratedFiltersToApiQuery(filters)),
    getServices(token),
  ]);
  const catalogue = services.ok ? (services.data.services ?? []) : [];

  return (
    <PageShell>
      <PageHeading title="Rewatch">
        The films and series you rated on IMDb, best first, and which of them you can
        put on tonight.
      </PageHeading>

      <RewatchBrowser
        initialPage={list.ok ? list.data : null}
        initialError={list.ok ? null : list.error}
        services={catalogue}
        notLinked={
          <EmptyState
            title="Link your IMDb ratings"
            action={<Button href="/settings#ratings">Link your ratings</Button>}
          >
            Paste your IMDb user ID in settings and your favourites show up here, with the
            ones your services are streaming right now at the top. Your ratings must be
            public on IMDb.
          </EmptyState>
        }
        waiting={
          <EmptyState
            title="Your ratings are on their way"
            action={
              <Button href="/settings#ratings" variant="secondary">
                See the link status
              </Button>
            }
          >
            Your IMDb ratings are linked, but none has been matched to a title yet. They
            arrive as they are matched, and at the latest after the next daily sync.
          </EmptyState>
        }
      />
    </PageShell>
  );
}
