import { authed, forward } from "@/lib/api/proxy";

export const GET = authed((req) => {
  const { search } = new URL(req.url);
  return forward(`/api/ratings${search}`);
});
