import { redirect } from "next/navigation";
import Dashboard from "@/components/home/Dashboard";
import Landing, { type WallPoster } from "@/components/home/Landing";
import { getDemoWatchlist } from "@/lib/api/backend";
import { auth0 } from "@/lib/auth0";
import { getSessionUser } from "@/lib/auth/session";
import { SAMPLE_POSTERS } from "@/lib/sample-posters";

// The landing page's wall of posters is the demo list when the API has one
// (cached for five minutes, like the demo itself), and a fixed set of posters
// otherwise. The fixed set carries no service logos: nothing is made up.
async function wallPosters(): Promise<WallPoster[]> {
  const demo = await getDemoWatchlist("available=true&sort=-rating&limit=24");
  const fromDemo = demo.ok
    ? (demo.data.items ?? [])
        .filter((item) => item.poster_path)
        .map((item) => ({
          title: item.title,
          year: item.year,
          poster_path: item.poster_path,
          providers: item.availability?.providers ?? [],
        }))
    : [];
  return fromDemo.length >= 16 ? fromDemo : SAMPLE_POSTERS;
}

export default async function Home({
  searchParams,
}: {
  searchParams: Promise<Record<string, string | string[] | undefined>>;
}) {
  const user = await getSessionUser();
  if (!user) {
    return <Landing wall={await wallPosters()} />;
  }

  const { no_ads: noAdsParam, reauth } = await searchParams;

  // The session cookie outlives the API token inside it (there is no refresh
  // token), so a day-old session has a user but no usable token. Send it
  // through login once, which is silent while Auth0 still knows the browser.
  // ?reauth=1 marks that attempt: if the token is still missing afterwards,
  // show the landing page instead of redirecting forever.
  const access = await auth0.getAccessToken().catch((error: unknown) => {
    console.error("Access token lookup failed", error);
    return null;
  });
  if (!access?.token) {
    if (reauth === undefined) {
      redirect(`/auth/login?returnTo=${encodeURIComponent("/?reauth=1")}`);
    }
    return <Landing wall={await wallPosters()} />;
  }
  if (reauth !== undefined) redirect("/");

  // The "Ready to watch" shelf's No ads toggle lives in the address (?no_ads=1).
  const noAds = (Array.isArray(noAdsParam) ? noAdsParam[0] : noAdsParam) === "1";

  return <Dashboard user={user} token={access.token} noAds={noAds} />;
}
