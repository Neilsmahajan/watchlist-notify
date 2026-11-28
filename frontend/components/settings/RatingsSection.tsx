"use client";

import Link from "next/link";
import { useEffect, useId, useRef, useState } from "react";
import { Button, FIELD, Notice, cx } from "@/components/ui";
import { IconExternal } from "@/components/icons";
import { redirectToLogin } from "@/lib/auth/client";
import { formatDateTime } from "@/lib/format";
import type { ImdbRatingsLink } from "@/lib/ratings/types";
import { readError } from "@/lib/watchlist/client";

type LinkResult = {
  total?: number;
  skipped?: number;
  stored?: number;
  matched?: number;
  unmatched?: number;
  pending?: number;
  complete?: boolean;
};

type Message = { tone: "ok" | "error" | "info"; text: string };

const STATUS: Record<NonNullable<ImdbRatingsLink["last_status"]>, { label: string; tone: string }> = {
  ok: { label: "In sync", tone: "bg-ok-soft text-ok" },
  partial: { label: "Partly read", tone: "bg-accent-soft text-accent-text" },
  failed: { label: "Last read failed", tone: "bg-danger-soft text-danger" },
  not_found: { label: "Ratings are private", tone: "bg-danger-soft text-danger" },
};

// What the API's fixed error codes mean, in plain words.
const LAST_ERROR: Record<string, string> = {
  not_public: "IMDb does not show your ratings publicly. Make them public in your IMDb privacy settings.",
  imdb_unreachable: "IMDb could not be reached. The next daily read will try again.",
  too_many_ratings: "You have more ratings than we can read (the limit is 5,000).",
  partial_read: "Only part of your ratings was read. The rest comes with the next daily read.",
  out_of_time: "The read ran out of time. The rest comes with the next daily read.",
  lookups_pending: "Some titles are still being matched. They arrive with the next daily read.",
};

// Linking reads every rating on IMDb before it answers. What to say while
// that happens, by seconds waited.
const PROGRESS: [number, string][] = [
  [0, "Reading your ratings on IMDb"],
  [5, "Matching titles, best scores first"],
  [14, "Still going: long histories take a little longer"],
];

function Count({ label, value }: { label: string; value?: number }) {
  return (
    <div>
      <dt className="slate text-muted">{label}</dt>
      <dd className="display mt-1 text-3xl">{(value ?? 0).toLocaleString("en-US")}</dd>
    </div>
  );
}

export default function RatingsSection({ imdbRatings }: { imdbRatings: ImdbRatingsLink | null }) {
  const [link, setLink] = useState(imdbRatings);
  const [source, setSource] = useState("");
  const [busy, setBusy] = useState<"link" | "unlink" | null>(null);
  const [seconds, setSeconds] = useState(0);
  const [message, setMessage] = useState<Message | null>(null);
  const [result, setResult] = useState<LinkResult | null>(null);
  const [unavailable, setUnavailable] = useState(false);
  const [confirmUnlink, setConfirmUnlink] = useState(false);
  // The API allows one attempt a minute. Seconds left.
  const [cooldown, setCooldown] = useState(0);
  const inFlight = useRef(false);
  const fieldId = useId();

  const waiting = cooldown > 0;
  useEffect(() => {
    if (!waiting) return;
    const timer = window.setInterval(() => setCooldown((n) => Math.max(0, n - 1)), 1000);
    return () => window.clearInterval(timer);
  }, [waiting]);

  useEffect(() => {
    if (busy !== "link") return;
    setSeconds(0);
    const timer = window.setInterval(() => setSeconds((n) => n + 1), 1000);
    return () => window.clearInterval(timer);
  }, [busy]);

  const submit = async (value: string) => {
    const wanted = value.trim();
    if (!wanted) {
      setMessage({ tone: "error", text: "Enter your IMDb user ID or the address of your ratings page." });
      return;
    }
    if (inFlight.current || cooldown > 0) return;
    inFlight.current = true;
    setBusy("link");
    setMessage(null);
    setResult(null);
    try {
      const response = await fetch("/api/me/imdb/ratings", {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ source: wanted }),
      });
      if (response.status === 401) return redirectToLogin();
      const body = (await response.json().catch(() => null)) as {
        error?: string;
        imdb_ratings?: ImdbRatingsLink;
        result?: LinkResult;
      } | null;

      if (!response.ok) {
        // A 404 or 405 without a message means this server has no ratings yet.
        if ((response.status === 404 || response.status === 405) && !body?.error) {
          setUnavailable(true);
          return;
        }
        const fallback: Record<number, string> = {
          400: "That does not look like an IMDb user ID (it starts with ur) or the address of an IMDb ratings page.",
          404: "IMDb does not show those ratings publicly. Make your ratings public on IMDb, then try again.",
          429: "Your ratings were read a moment ago. Try again in a minute.",
          500: "The ratings could not be saved. Try again in a minute.",
          502: "IMDb could not be reached. Try again in a minute.",
          503: "Linking ratings is not available right now. Try again later.",
        };
        if ([404, 429, 502].includes(response.status)) {
          const wait = Number.parseInt(response.headers.get("Retry-After") ?? "", 10);
          setCooldown(Number.isFinite(wait) && wait > 0 ? Math.min(wait, 600) : 60);
        }
        setMessage({
          tone: "error",
          text:
            (body?.error || fallback[response.status] || "The ratings could not be linked.") +
            (link ? " Your current link is unchanged." : ""),
        });
        return;
      }

      setLink(body?.imdb_ratings ?? null);
      setResult(body?.result ?? {});
      setSource("");
      setCooldown(60);
    } catch {
      setMessage({ tone: "error", text: "The ratings could not be linked. Check your connection and try again." });
    } finally {
      inFlight.current = false;
      setBusy(null);
    }
  };

  const unlink = async () => {
    if (inFlight.current) return;
    inFlight.current = true;
    setBusy("unlink");
    setMessage(null);
    try {
      const response = await fetch("/api/me/imdb/ratings", { method: "DELETE" });
      if (response.status === 401) return redirectToLogin();
      if (response.status === 429) {
        setMessage({ tone: "error", text: "Your ratings were read a moment ago. Try again in a minute." });
        return;
      }
      if (!response.ok) throw new Error(await readError(response, "The ratings could not be unlinked."));
      setLink(null);
      setResult(null);
      setConfirmUnlink(false);
      setMessage({ tone: "ok", text: "Unlinked, and the ratings stored for you are deleted. Your watchlist is untouched." });
    } catch (cause) {
      setMessage({
        tone: "error",
        text: cause instanceof Error ? cause.message : "The ratings could not be unlinked.",
      });
    } finally {
      inFlight.current = false;
      setBusy(null);
    }
  };

  const progress = [...PROGRESS].reverse().find(([from]) => seconds >= from)?.[1];
  const status = link?.last_status ? STATUS[link.last_status] : null;
  const lastSynced = formatDateTime(link?.last_synced_at);
  const lastAttempt = formatDateTime(link?.last_attempt_at);
  const problem = link?.last_error && link.last_status !== "ok" ? LAST_ERROR[link.last_error] : null;
  const pending = link?.pending ?? 0;

  return (
    <div>
      <h3 className="text-base font-semibold">Link your IMDb ratings</h3>
      <p className="mt-1.5 text-sm leading-relaxed text-muted">
        Your IMDb ratings must be public. We read them once a day. Your scores are only used
        to build your Rewatch page; they are never shown to anyone else.
      </p>

      {unavailable ? (
        <Notice tone="info" className="mt-4">
          Linking IMDb ratings is not available yet. It is on its way.
        </Notice>
      ) : (
        <>
          {link && (
            <div className="mt-4 rounded-2xl border border-line bg-surface p-4 sm:p-5">
              <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
                <a
                  href={`https://www.imdb.com/user/${encodeURIComponent(link.imdb_user_id)}/ratings`}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="inline-flex items-center gap-1.5 font-mono text-sm underline-offset-4 hover:underline"
                >
                  {link.imdb_user_id}
                  <IconExternal className="size-3.5 text-muted" />
                </a>
                {status && (
                  <span className={cx("slate rounded-full px-2.5 py-1 font-medium", status.tone)}>
                    {status.label}
                  </span>
                )}
              </div>
              <dl className="mt-5 grid grid-cols-2 gap-x-6 gap-y-4 sm:grid-cols-4">
                <Count label="On IMDb" value={link.total} />
                <Count label="On Rewatch" value={link.matched} />
                <Count label="Matching" value={link.pending} />
                <Count label="No match" value={link.unmatched} />
              </dl>
              {(link.skipped ?? 0) > 0 && (
                <p className="mt-4 text-sm text-muted">
                  {(link.skipped ?? 0).toLocaleString("en-US")} ratings of episodes, games and
                  other things that are not a film or series are left out.
                </p>
              )}
              <p className="slate mt-5 border-t border-line pt-4 text-muted">
                {lastSynced
                  ? `Last read ${lastSynced}`
                  : lastAttempt
                    ? `Last tried ${lastAttempt}`
                    : "Not read yet"}
              </p>
              {pending > 0 && (
                <p className="mt-2 text-sm text-muted">
                  {pending.toLocaleString("en-US")} {pending === 1 ? "title is" : "titles are"} still
                  being matched. They appear as the daily sync gets to them.
                </p>
              )}
              {problem && <p className="mt-2 text-sm text-danger">{problem}</p>}
              <div className="mt-4 flex flex-wrap items-center gap-2.5">
                {confirmUnlink ? (
                  <>
                    <p className="w-full text-sm text-muted">
                      Unlinking deletes the ratings we stored for you. Your watchlist is not
                      touched, and you can link again later.
                    </p>
                    <Button
                      size="sm"
                      variant="danger"
                      onClick={() => void unlink()}
                      loading={busy === "unlink"}
                      disabled={busy !== null}
                    >
                      Delete ratings and unlink
                    </Button>
                    <Button size="sm" variant="ghost" onClick={() => setConfirmUnlink(false)}>
                      Keep them
                    </Button>
                  </>
                ) : (
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() => setConfirmUnlink(true)}
                    disabled={busy !== null}
                  >
                    Unlink
                  </Button>
                )}
              </div>
            </div>
          )}

          <form
            className="mt-4"
            onSubmit={(event) => {
              event.preventDefault();
              void submit(source);
            }}
          >
            <label htmlFor={fieldId} className="text-sm font-medium">
              {link ? "Link a different IMDb user" : "Your IMDb user ID or ratings page address"}
            </label>
            <div className="mt-2 flex flex-col gap-2.5 sm:flex-row">
              <input
                id={fieldId}
                type="text"
                value={source}
                onChange={(event) => setSource(event.target.value)}
                placeholder="ur12345678 or imdb.com/user/ur12345678/ratings"
                autoCapitalize="none"
                autoCorrect="off"
                spellCheck={false}
                disabled={busy !== null}
                className={cx(FIELD, "font-mono sm:text-sm!")}
              />
              <Button
                type="submit"
                loading={busy === "link"}
                disabled={busy !== null || waiting}
                className="shrink-0"
              >
                {busy === "link"
                  ? "Linking"
                  : waiting
                    ? `${message?.tone === "error" ? "Try again" : "Ready"} in ${cooldown}s`
                    : link
                      ? "Replace"
                      : "Link ratings"}
              </Button>
            </div>
          </form>

          {busy === "link" && (
            <div className="mt-4" role="status" aria-live="polite">
              <div className="h-1 overflow-hidden rounded-full bg-surface-2">
                <div className="h-full w-1/3 animate-[slide_1.4s_ease-in-out_infinite] rounded-full bg-accent" />
              </div>
              <p className="mt-2 text-sm text-muted">
                {progress}. This can take about 20 seconds; keep this page open.
              </p>
            </div>
          )}

          {result && busy === null && (
            <Notice
              tone="ok"
              className="mt-4"
              action={
                <Link href="/rewatch" className="font-medium underline underline-offset-4">
                  Open Rewatch
                </Link>
              }
            >
              Linked. {(result.total ?? 0).toLocaleString("en-US")} ratings on IMDb:{" "}
              {(result.matched ?? 0).toLocaleString("en-US")} matched
              {result.pending ? `, ${result.pending.toLocaleString("en-US")} still being matched` : ""}
              {result.unmatched ? `, ${result.unmatched.toLocaleString("en-US")} with no match` : ""}.
              {result.complete === false &&
                " Not everything is matched yet; the rest follows with the next daily sync."}
            </Notice>
          )}
        </>
      )}

      {message && (
        <Notice tone={message.tone} className="mt-4">
          {message.text}
        </Notice>
      )}

      <ul className="mt-5 list-disc space-y-1.5 pl-5 text-sm leading-relaxed text-muted">
        <li>
          On IMDb, open Your ratings, then Account settings and Privacy, and set ratings to
          public.
        </li>
        <li>
          Only films and series are used. Rating one more title on IMDb adds it here after the
          next daily read.
        </li>
        <li>Linking another IMDb user replaces the ratings stored for the first one.</li>
      </ul>
    </div>
  );
}
