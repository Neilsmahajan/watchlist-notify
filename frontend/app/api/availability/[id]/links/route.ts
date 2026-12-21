import { NextResponse } from "next/server";
import { authed, forward } from "@/lib/api/proxy";

export const GET = authed(async (req) => {
  const { pathname, searchParams } = new URL(req.url);
  const id = pathname.match(/\/availability\/(\d+)\/links\/?$/)?.[1];
  if (!id) {
    return NextResponse.json({ error: "id required" }, { status: 400 });
  }
  const params = new URLSearchParams({ type: searchParams.get("type") ?? "" });
  const region = searchParams.get("region");
  if (region) params.set("region", region);
  return forward(`/api/availability/${id}/links?${params}`);
});
