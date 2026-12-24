# Watchlist Notify API Documentation

Complete API reference for the Watchlist Notify backend service.

## Table of Contents

1. [Overview](#overview)
2. [Authentication](#authentication)
3. [Base URL & Endpoints](#base-url--endpoints)
4. [Interactive Documentation](#interactive-documentation)
5. [Rate Limiting](#rate-limiting)
6. [Error Handling](#error-handling)
7. [Pagination](#pagination)
8. [Endpoint Reference](#endpoint-reference)
9. [Request Examples](#request-examples)
10. [WebSocket Support](#websocket-support)

> **Using the API from an AI client?** The same service is also an MCP server
> at `POST /mcp`, with its own OAuth audience and scopes. See
> [MCP.md](MCP.md).

## Overview

The Watchlist Notify API provides RESTful endpoints for managing personal movie and TV show watchlists with streaming availability notifications.

**Current Version:** v0.9.0  
**Protocol:** HTTPS (production), HTTP (local development)  
**Format:** JSON

### Key Features

- **User Management** - Profile, preferences, and notification settings
- **Watchlist Operations** - CRUD operations for movies and TV shows
- **Service Management** - Track streaming service subscriptions
- **Content Discovery** - Search via TMDb integration
- **Availability** - Stored streaming availability, refreshed daily and embedded in the watchlist
- **Email Notifications** - Customizable digest emails

## Authentication

All protected endpoints require **Auth0 JWT Bearer token** authentication.

### How to Authenticate

1. **Obtain a Token**: Complete the Auth0 login flow (Google OAuth or username/password)
2. **Include in Requests**: Add the token to the `Authorization` header:

```http
Authorization: Bearer YOUR_JWT_TOKEN_HERE
```

### Token Format

```
Bearer eyJhbGciOiJSUzI1NiIsInR5cCI6IkpXVCIsImtpZCI6IjEyMzQ1In0...
```

### Token Expiration

Tokens expire after 24 hours. When you receive a `401 Unauthorized` response, obtain a new token through the Auth0 login flow.

### Public Endpoints

The following endpoints do **not** require authentication:

- `GET /health` - Service health check
- `GET /api/demo/watchlist` and `GET /api/demo/services` - the read-only
  public demo (see [Demo Endpoints](#demo-endpoints))

A token for the REST API is not accepted by the MCP endpoint, and a token for
the MCP endpoint is not accepted here: each has its own audience. See
[MCP.md](MCP.md#how-authorization-works).

## Base URL & Endpoints

### Production

```
https://api.watchlistnotify.com
```

### Local Development

```
http://localhost:8080
```

### Endpoint Groups

| Group         | Base Path               | Description                     |
| ------------- | ----------------------- | ------------------------------- |
| System        | `/`                     | Health and status               |
| Demo          | `/api/demo`             | Public read-only demo watchlist |
| Users         | `/api/me`               | User profile and preferences    |
| IMDb sync     | `/api/me/imdb`          | Link a public IMDb list         |
| IMDb ratings  | `/api/me/imdb/ratings`  | Link public IMDb ratings (Rewatch shelf) |
| Ratings       | `/api/ratings`          | The Rewatch shelf: rated titles and where they stream |
| Services      | `/api/me/services`      | Streaming service subscriptions |
| Watchlist     | `/api/watchlist`        | Watchlist CRUD operations       |
| Search        | `/api/search`           | Content discovery               |
| Availability  | `/api/availability`     | Streaming availability checks   |
| Notifications | `/api/me/notifications` | Email notification testing      |
| Recommendations | `/api/recommendations` | "What should I watch tonight?" picks |
| MCP           | `/mcp`                  | MCP server for AI clients ([MCP.md](MCP.md)) |

## Interactive Documentation

### Swagger UI

Access the interactive API documentation at:

**Production:**

```
https://api.watchlistnotify.com/swagger/index.html
```

**Local:**

```
http://localhost:8080/swagger/index.html
```

### Features

- ✅ Try out endpoints directly in the browser
- ✅ View request/response schemas
- ✅ Copy cURL commands
- ✅ Authenticate with your JWT token

### OpenAPI Specification

Download the OpenAPI 3.0 spec:

- **JSON**: `https://api.watchlistnotify.com/swagger/doc.json`
- **YAML**: Available at `/docs/swagger.yaml` in the repository

## Rate Limiting

**Current Status:** No rate limiting enforced (v0.9.0)

**Planned for v1.0:**

- 100 requests per minute per user
- 1000 requests per hour per user
- Headers: `X-RateLimit-Limit`, `X-RateLimit-Remaining`, `X-RateLimit-Reset`

One endpoint is limited today because each call to it can cost money:
[`POST /api/recommendations/tonight`](#pick-what-to-watch-tonight) has a
per-user and a shared daily limit and answers `429` with a `Retry-After`
header when either is used up.

## Error Handling

### Standard Error Response

All errors return a consistent JSON structure:

```json
{
  "error": "Descriptive error message"
}
```

### HTTP Status Codes

| Code  | Meaning               | Common Causes                             |
| ----- | --------------------- | ----------------------------------------- |
| `200` | OK                    | Request successful                        |
| `201` | Created               | Resource created successfully             |
| `400` | Bad Request           | Invalid parameters, malformed JSON        |
| `401` | Unauthorized          | Missing or invalid JWT token              |
| `404` | Not Found             | Resource does not exist                   |
| `409` | Conflict              | Duplicate resource (e.g., watchlist item) |
| `429` | Too Many Requests     | A daily limit on recommendations is used up |
| `500` | Internal Server Error | Server-side error                         |
| `502` | Bad Gateway           | Upstream service (TMDb, Claude) error     |
| `503` | Service Unavailable   | Service temporarily unavailable, or a feature that is not enabled |
| `504` | Gateway Timeout       | TMDb did not answer within 8 seconds, or Claude within 20 |

### Error Examples

**Invalid Request Body:**

```json
{
  "error": "invalid body"
}
```

**Unauthorized:**

```json
{
  "error": "unauthorized"
}
```

**Resource Not Found:**

```json
{
  "error": "not found"
}
```

## Pagination

List endpoints support pagination via query parameters.

### Parameters

| Parameter | Type    | Default | Max  | Description              |
| --------- | ------- | ------- | ---- | ------------------------ |
| `limit`   | integer | 20      | 1000 | Items per page (0 = all) |
| `offset`  | integer | 0       | -    | Items to skip            |

### Response Format

```json
{
  "items": [...],
  "meta": {
    "limit": 20,
    "offset": 0,
    "returned": 20,
    "next_offset": 20,
    "total": 42
  }
}
```

`total` is the number of items matching the filters. `next_offset` is present
only when there is a further page.

### Example

Request 10 items starting from item 20:

```
GET /api/watchlist?limit=10&offset=20
```

## Endpoint Reference

### System Endpoints

#### Health Check

```http
GET /health
```

Pings the database.

**Response:** `200 OK`

```json
{
  "status": "ok",
  "message": "It's healthy"
}
```

**Response when the database is unreachable:** `503 Service Unavailable`

```json
{
  "status": "unavailable",
  "message": "database unreachable"
}
```

---

### Demo Endpoints

The public demo on the website reads one seeded account
(`demo@watchlistnotify.com`, created by `cmd/seed-demo`). These endpoints need
no token and are read-only. Nobody can sign in as the demo account: an
authenticated request carrying its address is answered with `403`.

Limits, because anyone can call them:

- `GET` only. There is no route that writes.
- `limit` is capped at 60 (`0` or anything larger means 60; the default is 20).
- `search` may be at most 64 characters (`400` otherwise).
- They never call TMDb. A title without a stored snapshot is returned with
  `"availability": null`.
- The demo account, its items and its titles are read from the database at
  most once every five minutes and kept in memory, whatever the query mix.
  Responses carry `Cache-Control: public, max-age=300`.

#### Demo Watchlist

```http
GET /api/demo/watchlist
```

Takes the same query parameters as [`GET /api/watchlist`](#list-watchlist-items)
(`status`, `type`, `service`, `available`, `search`, `sort`, `limit`,
`offset`) and returns the same body: `items` and `meta` with `total`,
`region` and `facets`.

**Response when the demo account has not been seeded:** `404 Not Found`

```json
{
  "error": "demo not available"
}
```

#### Demo Services

```http
GET /api/demo/services
```

The service catalogue with the demo account's services marked active.

**Response:** `200 OK`

```json
{
  "services": [
    { "code": "netflix", "name": "Netflix", "access": "subscription", "active": true },
    { "code": "tubi", "name": "Tubi", "access": "free", "active": false }
  ]
}
```

---

### User Endpoints

#### Get Current User

```http
GET /api/me
```

Returns authenticated user's complete profile.

**Response:**

```json
{
  "id": "507f1f77bcf86cd799439011",
  "email": "user@example.com",
  "name": "John Doe",
  "picture": "https://...",
  "region": "US",
  "services": [
    {
      "code": "netflix",
      "active": true,
      "added_at": "2025-01-15T10:00:00Z"
    }
  ],
  "preferences": {
    "notify_email": "",
    "use_account_email": true,
    "marketing_consent": false,
    "digest_consent": true,
    "digest": {
      "enabled": true,
      "interval": 7,
      "interval_unit": "days",
      "last_sent_at": "2025-01-15T10:00:00Z",
      "next_scheduled_at": "2025-01-22T10:00:00Z"
    }
  },
  "imdb_sync": {
    "source_id": "ur12345678",
    "linked_at": "2026-03-01T09:00:00Z",
    "last_attempt_at": "2026-03-15T06:00:04Z",
    "last_synced_at": "2026-03-15T06:00:04Z",
    "last_status": "ok",
    "total": 242,
    "added": 1,
    "removed": 0,
    "unmatched": 2
  },
  "features": {
    "recommendations": true
  },
  "created_at": "2025-01-01T10:00:00Z",
  "updated_at": "2025-01-15T10:00:00Z"
}
```

`features` says which optional features this server has switched on, so a
client can leave out what would not work. `recommendations` is `true` when
[Pick What to Watch Tonight](#pick-what-to-watch-tonight) is available. Only
`GET /api/me` carries it; the `PATCH` endpoints below answer with the profile
alone.

`imdb_sync` is present only while the user has an IMDb list linked (see
[Link an IMDb List](#link-an-imdb-list)):

- `source_id` - the linked IMDb user ID (`ur…`, that user's Watchlist) or
  list ID (`ls…`)
- `last_attempt_at` - when the list was last fetched, successfully or not
- `last_synced_at` - when the whole list was last read; absent until then
- `linked_at` - when the list was linked. Every successful link request sets
  it, also one for the list that is linked already
- `last_status` - `ok`; `partial` (only part of the list was read or applied
  so far; the next daily sync continues); `failed` (IMDb could not be
  reached); `not_found` (the list is gone or no longer public)
- `last_error` - a short explanation, present unless the status is `ok`
- `total` - titles on the IMDb list
- `added`, `removed`, `unmatched` - counts from the last run. `unmatched` are
  IMDb titles TMDb has no movie or show for (episodes, video games), which
  cannot be tracked.

`imdb_ratings` is present only while the user has linked their IMDb ratings
(see [Link IMDb Ratings](#link-imdb-ratings)): `imdb_user_id`, `linked_at`,
`last_attempt_at`, `last_synced_at`, `last_status` and `last_error` as above
(`last_error` is a fixed code: `not_public`, `imdb_unreachable`,
`too_many_ratings`, `score_query_outdated`, `partial_read`, `not_applied`,
`out_of_time` or `lookups_pending`), and the counts `total`, `skipped`,
`stored`, `matched`, `unmatched` and `pending` described there.

#### Link an IMDb List

```http
PUT /api/me/imdb
```

Links the user's **public** IMDb Watchlist, or any public IMDb list, to their
watchlist. The list's titles are added before the request answers (it may
take up to about 25 seconds), and a daily job keeps the watchlist in step with
the list from then on. The request itself only adds: every item the user
already has is left exactly as it is. Linking again replaces the link, also
when it is the same list: `linked_at` is the time of the latest successful
link request, and every `imdb_missing_since` mark on the user's items is
cleared first, so an item is only ever removed on the evidence of the link
that is in force now.

**Request Body:**

```json
{ "source": "https://www.imdb.com/user/ur12345678/watchlist" }
```

`source` is an IMDb user ID (`ur12345678`), a list ID (`ls012345678`), or an
`imdb.com` URL containing one.

**Response:** `200 OK`

```json
{
  "imdb_sync": {
    "source_id": "ur12345678",
    "linked_at": "2026-03-15T10:00:00Z",
    "last_attempt_at": "2026-03-15T10:00:00Z",
    "last_synced_at": "2026-03-15T10:00:00Z",
    "last_status": "ok",
    "total": 242,
    "added": 230,
    "removed": 0,
    "unmatched": 2
  },
  "result": {
    "total": 242,
    "added": 230,
    "existing": 10,
    "unmatched": 2,
    "complete": true
  }
}
```

- `result.added` - titles that became new watchlist items; `existing` - titles
  the user already had. The link request leaves those as they are; the daily
  sync may adopt some of them later (see **Adopts** below)
- `result.complete` - `false` when the list was only partly read, when it
  holds the same title twice, or when the request ran out of time (20 seconds
  for reading the list, looking titles up and writing them, whichever of
  IMDb, TMDb or the database was slow). What was written is reported and
  stays, `imdb_sync.last_status` is `partial`, and the daily sync finishes
  the job.

**Errors** (`{"error": "..."}`; the 4xx messages are written to be shown to
the user):

| Status | When                                                                                    |
| ------ | --------------------------------------------------------------------------------------- |
| `400`  | `source` is not an IMDb user ID, list ID or IMDb URL; or the list has over 10,000 titles |
| `404`  | IMDb has no such list, or it is not public. The message says to make it public          |
| `429`  | The user's list was fetched less than 60 seconds ago, by a link request or by the daily sync. `Retry-After` gives the seconds to wait |
| `500`  | The watchlist could not be read or prepared, or the link could not be stored            |
| `502`  | IMDb could not be reached                                                               |
| `503`  | The server has no TMDb key, so IMDb titles cannot be resolved                           |

A failed attempt leaves an existing link as it was.

**What the sync does**

- **Adds** each title on the list the user does not have yet, as a `planned`
  item with `"source": "imdb"`. Metadata comes from TMDb.
- **Adopts** what the user imported from IMDb before linking. An existing
  item gets `"source": "imdb"`, and from then on is treated like one the sync
  added, when all of these hold: the item's own stored `imdb_id` is on the
  list; its `source` is `csv` or absent; its status is still `planned`; and it
  has no tags. Only the daily sync does this, never the link request: the
  first sync after linking, the next day, adopts. (An import the user takes
  off the IMDb list before that sync is therefore not adopted, and stays.)
  Without adoption, someone who imported their list by CSV and later linked
  the same list would never see a title leave here after taking it off IMDb.
  An item added by hand has
  no `imdb_id` (the create request's `imdb_id` is not stored and an edit
  cannot set one), so it is never adopted, even when its title is on the
  list, and the sync never writes an `imdb_id` onto it. An imported item that
  is not on the list, or that the user has started, finished or tagged, is
  not adopted either. Adopting changes nothing but `source` and does not move
  `updated_at`.
- **Removes** an item only when all of these hold: the sync added or adopted
  it (`source` is `imdb`); the user has not changed its status from `planned`,
  tagged it, or edited it in any way since the sync last looked; and it was
  missing from two fetches of the **whole** list at least 12 hours apart,
  both made while the list that is linked now was linked. The first such
  fetch only sets `imdb_missing_since` on the item. Items added by hand are
  never removed, nor are imported items the sync has not adopted, and a list
  that is private, unreachable, partly read, empty, or that holds the same
  title twice removes nothing.
- Linking never adopts or removes anything; only the daily sync does, and
  only during the first 45 seconds after it starts on a user's list. For 60
  seconds from that same moment, link and unlink requests answer `429`, so
  the link cannot change while a sync may still act on it. A sync that needs
  longer than the 45 seconds (IMDb is slow, or many titles are new) still
  adds what is new; it reports `partial` with the `last_error` "the sync ran
  out of time; it continues at the next sync", and adopts, marks and removes
  at the next daily sync.

**IMDb's terms.** IMDb does not license its data for public or commercial
use. This feature is therefore strictly opt-in, reads only a list its owner
made public and linked themselves, stores nothing from IMDb but title IDs
(titles, posters and everything else come from TMDb), and fetches a linked
list at most once a day, one list at a time. Linking is that day's fetch.
There is deliberately no "sync now" endpoint.

#### Unlink the IMDb List

```http
DELETE /api/me/imdb
```

Stops the sync. Nothing is removed from the watchlist: the items the sync
added or adopted stay (still marked `"source": "imdb"`), and nothing removes them
automatically afterwards. Every `imdb_missing_since` mark on the user's items
is cleared. Succeeds when nothing is linked.

**Response:** `204 No Content`

**Errors:**

- `429` when the user's list was fetched less than 60 seconds ago, by their
  own link request or by the daily sync. Nothing is changed and the list is
  **still linked**; `Retry-After` gives the seconds to wait. So a list
  cannot be unlinked in the first minute after it was linked. The body is
  `{"error": "..."}` with a message written to be shown to the user.
- `500` when the marks or the link could not be cleared. The list is then
  **still linked**; send the request again.

#### Link IMDb Ratings

```http
PUT /api/me/imdb/ratings
Content-Type: application/json

{"source": "https://www.imdb.com/user/ur12345678/ratings"}
```

Links the user's own public IMDb ratings for the Rewatch shelf. `source` is an
IMDb user ID (`ur…`) or any IMDb URL containing one. The ratings are read
now: every title the user rated, with their score (1-10) and the date they
gave it. Films and series are stored, in their own `imdb_ratings` collection
(the watchlist is never touched, and the weekly digest never mentions rated
titles); episodes, games and other kinds of title are counted as `skipped`.
Titles are matched to TMDb highest score first, within the request's time;
the daily sync matches the rest.

From then on the worker reads the ratings once a day, after the IMDb list
sync. A rating is removed only after two complete daily reads, at least 12
hours apart, no longer had it. Linking another IMDb user replaces the
ratings stored for the previous one: they stay the shelf until the new link
is stored, and are deleted after it. If the new link cannot be stored, the
previous link and its shelf are unchanged.

**Response:**

```json
{
  "imdb_ratings": {
    "imdb_user_id": "ur12345678",
    "linked_at": "2026-11-28T15:13:25.089Z",
    "last_attempt_at": "2026-11-28T15:13:25.089Z",
    "last_synced_at": "2026-11-28T15:13:25.089Z",
    "last_status": "ok",
    "total": 344, "skipped": 0, "stored": 344,
    "matched": 343, "unmatched": 1, "pending": 0
  },
  "result": {
    "total": 344, "skipped": 0, "stored": 344,
    "matched": 343, "unmatched": 1, "pending": 0,
    "complete": true
  }
}
```

`stored` = `matched` + `unmatched` + `pending`. `unmatched` are titles TMDb
has no film or show for (asked again weekly); `pending` are still to be
looked up. `complete` is `true` when every rating was read and every title
matched or found unknown; otherwise `last_status` is `partial` and the daily
sync continues.

**Errors:**

- `400` not an IMDb user ID or URL, or more than 5000 ratings
- `404` the user's ratings are not public on IMDb (Account settings, then
  Privacy). Nothing is linked.
- `429` the ratings were read less than 60 seconds ago (`Retry-After`)
- `502` IMDb could not be reached. Nothing is linked.
- `503` IMDb ratings are not configured on this server (no TMDb key)

The same IMDb terms as for lists apply: opt-in, only the user's own scores
and dates are stored against IMDb title IDs, everything else comes from TMDb,
and the ratings are read at most once a day (linking is that day's read).

#### Unlink IMDb Ratings

```http
DELETE /api/me/imdb/ratings
```

Stops reading the ratings and deletes every rating stored for the user.
Succeeds when nothing is linked.

**Response:** `204 No Content`

**Errors:**

- `429` the ratings were read, or unlinked, less than 60 seconds ago; still
  linked (`Retry-After`)
- `500` the link or the ratings could not be removed; send the request again
  (after the minute an unlink holds, see below). Ratings of a user who is no
  longer linked are never listed.

An unlink holds the same 60-second lockout as a read: while it deletes the
ratings, linking them again is refused with `429`. The delete names the
ratings stored when it started, so a new link's ratings can never be deleted
by the unlink before it, even if that delete is slow to complete.

#### Update User Preferences

```http
PATCH /api/me/preferences
```

**Request Body:**

```json
{
  "notify_email": "custom@example.com",
  "use_account_email": false,
  "digest_consent": true,
  "digest_enabled": true,
  "digest_interval": 7,
  "digest_interval_unit": "days"
}
```

**Digest Interval Units:**

- `"days"` - 1 to 31
- `"weeks"` - 1 to 12
- `"months"` - 1 to 12

---

### Ratings Endpoints

#### List Rated Titles

```http
GET /api/ratings?sort=-score&available=true&limit=20&offset=0
```

The Rewatch shelf: the titles the user rated on IMDb that are matched to TMDb,
with their score, when they rated it, TMDb's metadata and streaming
availability in the user's region (the same `availability` object as
watchlist items).

**Query parameters:**

| Parameter   | Description |
| ----------- | ----------- |
| `sort`      | `-score` (default), `score`, `-rating`, `rating` (TMDb's rating), `-rated_at`, `rated_at`, `title`. Ties go to the higher score, then the more recent rating |
| `services`  | Comma-separated service codes; keeps titles streaming on any of them (`service` is accepted too) |
| `available` | `true` keeps only titles streaming on one of the user's active services |
| `no_ads`    | `true` keeps only titles one of the user's services plays without ads, given the plans the user marked as having ads (see `PATCH /api/me/services`). `false` or empty means no filter; anything else is `400` |
| `limit`, `offset` | As in [Pagination](#pagination) |

**Response:**

```json
{
  "items": [
    {
      "imdb_id": "tt0133093",
      "media_type": "movie",
      "tmdb_id": 603,
      "score": 9,
      "rated_at": "2024-02-14T00:00:00Z",
      "title": "The Matrix",
      "year": 1999,
      "poster_path": "/f89U3ADr1oiB1s9GkdPOEpXUk5H.jpg",
      "runtime": 136,
      "genres": ["Action", "Science Fiction"],
      "rating": 8.2,
      "overview": "...",
      "availability": {
        "region": "US",
        "checked_at": "2026-11-28T06:00:00Z",
        "link": "https://www.themoviedb.org/movie/603-the-matrix/watch?locale=US",
        "providers": [{"code": "netflix", "name": "Netflix", "access": ["subscription"], "ad_free": true}],
        "elsewhere": [],
        "ad_free": true
      }
    }
  ],
  "meta": {
    "linked": true,
    "limit": 20, "offset": 0, "returned": 1, "total": 1, "next_offset": 20,
    "region": "US",
    "unmatched": 1,
    "pending": 0,
    "facets": {
      "services": {"netflix": 41, "max": 22, "hulu": 17},
      "available": 58,
      "unavailable": 285,
      "ad_free": 37
    }
  }
}
```

`unmatched` and `pending` count stored ratings that are not listed (see
[Link IMDb Ratings](#link-imdb-ratings)). `facets` count the whole shelf per
service, by availability and ad-free (`ad_free`), ignoring the `services`,
`available` and `no_ads` filters. When no ratings are linked the answer is `200` with no items and
`"linked": false`. Invalid `sort`, `services`, `available` or `no_ads` values
are `400`.

### Service Endpoints

#### List Streaming Services

```http
GET /api/me/services
```

Returns all available services with user's subscription status.

**Response:**

```json
{
  "services": [
    {
      "code": "netflix",
      "name": "Netflix",
      "access": "subscription",
      "active": true,
      "added_at": "2025-01-15T10:00:00Z"
    },
    {
      "code": "prime-video",
      "name": "Prime Video",
      "access": "subscription",
      "active": false
    }
  ]
}
```

#### Update Service Subscriptions

```http
PATCH /api/me/services
```

**Request Body (Option 1 - Add/Remove):**

```json
{
  "add": ["netflix", "max"],
  "remove": ["hulu"]
}
```

**Request Body (Option 2 - Toggle):**

```json
{
  "toggle": [
    { "code": "netflix", "active": true },
    { "code": "hulu", "active": false }
  ]
}
```

**Supported Service Codes:**

- `netflix`, `max`, `prime_video`, `apple_tv_plus`, `disney_plus`
- `hulu`, `paramount_plus`, `peacock`, `crunchyroll`, `tubi`, `youtube_premium`
- See `/api/me/services` for complete list

---

### Watchlist Endpoints

#### Create Watchlist Item

```http
POST /api/watchlist
```

**Request Body:**

```json
{
  "title": "Inception",
  "type": "movie",
  "year": 2010,
  "tmdb_id": 27205,
  "status": "planned",
  "tags": ["sci-fi", "thriller"]
}
```

**Fields:**

- `title` _(required)_ - Title of the movie/show
- `type` - `"movie"` or `"show"` (default: `"movie"`)
- `year` - Release year
- `tmdb_id` - TMDb content ID (recommended for accurate matching)
- `imdb_id` - IMDb ID (alternative to tmdb_id)
- `status` - `"planned"`, `"watching"`, or `"finished"` (default: `"planned"`)
- `tags` - Custom tags for organization

**Response:** `201 Created`

#### List Watchlist Items

```http
GET /api/watchlist
```

**Query Parameters:**

- `limit` - Items per page (default: 20, max: 1000, 0 = all)
- `offset` - Pagination offset (default: 0)
- `status` - Filter by status: `planned`, `watching`, `finished`
- `type` - Filter by type: `movie`, `show`
- `search` - Case-insensitive match anywhere in the title
- `service` - Only items streaming on one of these services. Repeat the
  parameter or separate codes with commas: `service=netflix&service=hulu`,
  `service=netflix,hulu`
- `available` - `true`: only items streaming on a service the user has;
  `false`: only items that are not
- `sort` - `added_at`, `title`, `year`, `status`, `rating`, `runtime`,
  `available`; prefix `-` for descending (default `-added_at`). Items without
  a year, rating or runtime sort last in either direction.

**Examples:**

```
GET /api/watchlist?status=planned&type=movie&limit=10
GET /api/watchlist?search=inception&sort=-year
GET /api/watchlist?available=true&sort=-rating
GET /api/watchlist?service=netflix,hulu&limit=0
```

**Response:**

Each item carries its title metadata and its availability in the user's
region, read from stored data: the whole list costs two database queries
however long it is, and no upstream calls.

```json
{
  "items": [
    {
      "id": "665f1c2e8b3e4a0012345678",
      "user_id": "665f1b9a8b3e4a0012345600",
      "title": "Inception",
      "type": "movie",
      "year": 2010,
      "tmdb_id": 27205,
      "status": "planned",
      "added_at": "2026-01-04T18:22:10Z",
      "updated_at": "2026-01-04T18:22:10Z",
      "poster_path": "/poster.jpg",
      "runtime": 148,
      "genres": ["Action", "Science Fiction"],
      "rating": 8.4,
      "overview": "A thief who steals corporate secrets...",
      "availability": {
        "region": "US",
        "checked_at": "2026-03-15T06:00:12Z",
        "link": "https://www.themoviedb.org/movie/27205/watch?locale=US",
        "providers": [
          { "code": "netflix", "name": "Netflix", "logo_path": "/logo.jpg", "access": ["subscription"] }
        ],
        "elsewhere": [
          { "code": "max", "name": "HBO Max", "logo_path": "/logo.jpg", "access": ["subscription"] },
          { "name": "Apple TV Store", "logo_path": "/logo.jpg", "access": ["rent", "buy"] }
        ]
      }
    }
  ],
  "meta": {
    "limit": 20,
    "offset": 0,
    "returned": 1,
    "total": 1,
    "region": "US",
    "facets": {
      "services": { "netflix": 1, "max": 1 },
      "available": 1,
      "unavailable": 0,
      "status": { "planned": 1 }
    }
  }
}
```

- `source` - who looks after the item: `"imdb"` (the IMDb sync added it, or
  adopted it from an earlier import because it is on the linked list),
  `"csv"` (a CSV import), or absent for items added by hand or before this
  field existed.
- `imdb_missing_since` - present on an IMDb-synced item that was missing from
  the last complete fetch of the linked list. If it is still missing at a
  later sync, at least 12 hours on, and the user has not changed its status or
  tagged it, the item is removed.
- `availability.providers` - the user's active services streaming the title
  (`subscription`, `free` or `ads` access).
- `availability.elsewhere` - every other offer: services the user does not
  have, and rent or buy. Providers that are not one of the supported services
  have no `code`.
- `availability` is `null` for an item without a TMDb ID, and for a title that
  could not be resolved yet. A title added moments ago is fetched on demand
  (bounded to about two seconds); otherwise the daily refresh fills it in.
- `meta.facets` counts items for building filter controls. `type` and `search`
  narrow every count. `status` counts ignore the `status` filter, so tabs keep
  their totals; `services`, `available` and `unavailable` respect `status` but
  ignore the `service` and `available` filters.
- The `Server-Timing` response header reports `db`, `tmdb` and `total` in
  milliseconds.

#### Update Watchlist Item

```http
PATCH /api/watchlist/{id}
```

**Path Parameters:**

- `id` - MongoDB ObjectID (hex string)

**Request Body:**

```json
{
  "status": "watching",
  "tags": ["favorite", "rewatch"]
}
```

**Updatable Fields:**

- `title`, `status`, `tags`, `year`, `tmdb_id`

#### Delete Watchlist Item

```http
DELETE /api/watchlist/{id}
```

**Response:**

```json
{
  "message": "watchlist item deleted"
}
```

#### Import Watchlist from CSV

```http
POST /api/watchlist/import
Content-Type: multipart/form-data
```

**Form Data:**

- `file` - CSV file (max 10MB, IMDb export format)

**CSV Format:**
Must include `Const` column with IMDb IDs (e.g., `tt0468569`)

An import only adds. Rows the user already has, and rows repeating an earlier
row, count as `duplicates` and are left as they are (an import never hands an
item to the IMDb sync); new titles become `planned` items with
`"source": "csv"`. A file brings in at most 10,000 titles. If the same list is
linked afterwards, the untouched imported items that are on it are adopted by
the first daily sync (see [Link an IMDb List](#link-an-imdb-list)).

**Response:**

```json
{
  "imported": 42,
  "duplicates": 3,
  "errors": [
    {
      "row": 15,
      "reason": "no tmdb match for imdb id tt1234567"
    }
  ]
}
```

- `errors` is always an array, in file order; `row` counts the header as
  row 1.
- An import has about 22 seconds for reading the watchlist, looking titles up
  and writing the rows. When TMDb or the database is too slow for that, the
  rows that did not make it are reported in `errors` (one entry per row up to
  20, otherwise a single entry giving the number left). Rows that made it are
  stored; uploading the same file again continues where it stopped, at no
  cost for the rows already in.
- `400` with `"no rows imported"` when the file has rows and none could be
  imported.

---

### Search Endpoints

#### Search Movies and TV Shows

```http
GET /api/search
```

**Query Parameters:**

- `query` _(required)_ - Search query string
- `type` - `"movie"` or `"tv"` (default: `"movie"`)
- `page` - Page number (1-1000, default: 1)
- `include_adult` - Include adult content: `1` or `true` (default: false)
- `language` - ISO 639-1 code (default: `en-US`)
- `region` - ISO 3166-1 code (default: user's region or `US`)

**Example:**

```
GET /api/search?query=inception&type=movie&page=1
```

**Response:**

```json
{
  "results": [
    {
      "id": 27205,
      "title": "Inception",
      "type": "movie",
      "year": 2010,
      "overview": "A thief who steals corporate secrets...",
      "poster_path": "/path/to/poster.jpg",
      "vote_average": 8.4
    }
  ],
  "page": 1,
  "total_pages": 5,
  "query": "inception",
  "type": "movie",
  "include_adult": false,
  "language": "en-US",
  "region": "US"
}
```

---

### Availability Endpoints

#### Get Streaming Availability

```http
GET /api/availability/{id}
```

**Path Parameters:**

- `id` - TMDb content ID

Availability is stored and refreshed daily by the worker, so this endpoint
reads from the database. TMDb is called only for a title that is not stored
yet. `GET /api/watchlist` already embeds the same data for every item; use
this endpoint for a title that is not on the list, or to re-check one.

**Query Parameters:**

- `type` _(required)_ - `"movie"` or `"tv"`
- `region` - ISO 3166-1 code (default: user's region or `US`). A region other
  than the user's is looked up live and not stored.

**Example:**

```
GET /api/availability/27205?type=movie&region=US
```

**Response:**

```json
{
  "region": "US",
  "providers": [
    {
      "code": "netflix",
      "name": "Netflix",
      "logo_path": "/path/to/logo.jpg",
      "link": "https://www.themoviedb.org/movie/27205/watch",
      "access": ["subscription"]
    }
  ],
  "unmatched_user_services": ["hulu", "prime_video"]
}
```

`providers` lists only the user's active services; it is `[]` when none of
them has the title, or when TMDb does not know the title.

**Access Types:**

- `"subscription"` - Included with subscription
- `"free"` - Free with ads or registration
- `"ads"` - Free with ads

#### Get Links to a Title on Its Providers

```http
GET /api/availability/{id}/links?type=movie&region=US
```

The title's page on each provider's own site, for the providers in its stored
availability. Takes the same parameters as the endpoint above. Links are read
live from JustWatch and not stored; a provider without a page is left out, and
so is everything when the title is not stored or JustWatch does not know it.

**Response:**

```json
{
  "region": "US",
  "links": [
    { "code": "netflix", "name": "Netflix", "url": "https://www.netflix.com/title/70131314" },
    { "name": "Apple TV Store", "url": "https://tv.apple.com/us/movie/..." }
  ]
}
```

`code` and `name` match the entries of `availability` in `GET /api/watchlist`.
Answers `502` when JustWatch fails and `504` when it takes too long.

#### Batch Availability Check

```http
POST /api/availability/batch
```

Check availability for multiple items (max 500), from stored data. Prefer
`GET /api/watchlist`, which embeds availability for every item on the list.
Titles that cannot be resolved come back with empty `providers`.

**Request Body:**

```json
{
  "items": [
    { "id": 27205, "type": "movie" },
    { "id": 1399, "type": "tv" }
  ],
  "region": "US"
}
```

**Response:**

```json
{
  "region": "US",
  "results": {
    "movie_27205": {
      "providers": [...],
      "unmatched_user_services": [...]
    },
    "tv_1399": {
      "providers": [...],
      "unmatched_user_services": [...]
    }
  }
}
```

---

### Notification Endpoints

#### Send Test Email

```http
POST /api/me/notifications/test
```

**Request Body (Optional):**

```json
{
  "type": "digest",
  "override_email": "test@example.com"
}
```

**Fields:**

- `type` - Notification type (currently only `"digest"`)
- `override_email` - Send to specific email (must be user's account or configured notify email)

**Response:**

```json
{
  "message": "test notification sent successfully",
  "sent_to": "user@example.com",
  "type": "digest",
  "sent_at": "2025-01-15T10:00:00Z"
}
```

---

### Recommendation Endpoints

#### Pick What to Watch Tonight

```http
POST /api/recommendations/tonight
```

Suggests up to three titles from the user's own watchlist that are streaming
now on their services, each with a one-sentence reason. Anthropic's Claude
makes the choice.

The feature is optional. A server without `ANTHROPIC_API_KEY` answers `503`
and reports `"features": {"recommendations": false}` on
[`GET /api/me`](#get-current-user). The reserved demo account cannot sign in,
so it never reaches this endpoint, and there is no public demo version of it.

**Request Body (optional; every field is optional):**

```json
{
  "mood": "something light",
  "max_minutes": 120,
  "type": "movie",
  "exclude": ["665f1c2e8b3e4a0012345678"]
}
```

**Fields:**

- `mood` - what the user feels like, in their own words. At most 200
  characters after whitespace is collapsed. A mood that asks for downloads
  ("download", "offline", "no wifi") also filters: see below
- `max_minutes` - keep titles that run no longer than this (1 to 600). For a
  show the runtime is one episode's. Titles with no known runtime are left out
  when this is set
- `type` - `movie` or `show`
- `exclude` - IDs of watchlist items to leave out, at most 30. Sending the IDs
  already shown is how "pick again" gets three different titles

**Response:**

```json
{
  "picks": [
    {
      "item": {
        "id": "665f1c2e8b3e4a0012345678",
        "title": "Palm Springs",
        "type": "movie",
        "year": 2020,
        "status": "planned",
        "poster_path": "/yf5IuMW6GHghu39kxA0oFx7Bxmj.jpg",
        "runtime": 90,
        "availability": {
          "region": "US",
          "providers": [
            { "code": "hulu", "name": "Hulu", "logo_path": "/logo.jpg", "access": ["subscription"] }
          ],
          "elsewhere": []
        }
      },
      "reason": "A quick, funny time-loop romance that never drags."
    }
  ],
  "remaining_today": 9,
  "model": "claude-haiku-5-5",
  "download": false
}
```

- `picks[].item` - the item exactly as
  [List Watchlist Items](#list-watchlist-items) returns it, abbreviated here
- `picks[].reason` - one sentence, at most 200 characters
- `remaining_today` - how many more model calls this user can make today: the
  smaller of what is left of their own limit and of the shared one
- `model` - the model that chose, or `""` when none was asked
- `download` - the mood asked for titles to download, so the picks were limited
  to those with a provider whose `can_download` is `true`
- `message` and `empty_reason` - present only when `picks` is empty

**How the picks are made:**

1. Candidates are the user's items with status `planned` or `watching` that
   are streaming now on at least one of their active services, minus
   `exclude`, filtered by `type` and `max_minutes`. When the mood asks for
   downloads, titles are kept only if one of the user's services allows them
   on their plan: free services and most plans with ads do not. The table is
   `ServiceCatalog` in `internal/models/constants.go`. It is about the service,
   not the title: no data source says which titles can be downloaded.
2. With no candidates the response is `200` with `"picks": []`, a `message`
   to show and an `empty_reason`: `no_services` (the user has chosen no
   services), `nothing_streaming` (nothing on the list is on them),
   `no_match` (the filters removed everything) or `exhausted` (`exclude`
   removed everything). No model call is made and nothing is counted.
3. With three candidates or fewer they are all returned, with a reason that
   names the services. No model call is made and nothing is counted.
4. Otherwise both daily limits are checked and the model is asked. At most 120
   titles are sent; a longer list is sampled at random, so every title has
   the same chance of being considered rather than the newest always winning.

**What is sent to Anthropic:** for each candidate its title, year, type,
runtime, genres, rating, the user's services it is on (and which of those play
it without ads or allow downloads) and the first 200 characters of its overview; and the mood text. Nothing that identifies the
user is sent: no name, email address or account ID.

**Untrusted text:** the mood and the overviews are data, not instructions.
They go in the user message, JSON-encoded, and never in the system prompt.
The model answers through structured outputs with the *numbers* of the titles
it chose and a reason for each, so nothing it writes can name a title that was
not offered. The server drops numbers it did not send and repeats, strips
control characters from the reasons and caps their length. Only the reason
text reaches the client, as plain text.

**Limits:** per UTC day, at most `AI_DAILY_LIMIT_PER_USER` model calls for one
user (default 10) and `AI_DAILY_LIMIT_TOTAL` across all users (default 200).
Each limit is a counter in MongoDB (`usage_counters`) that is incremented only
if it is still below the limit, in one atomic operation, *before* the call is
made, so concurrent requests cannot exceed it. A call that fails, times out
or returns an unusable answer still counts: the request was sent and may have
been billed, and counting it means a failing upstream cannot be retried
without bound. A request refused by the shared limit gives the user's own
place back.

**Cost:** one call is one request to the Claude API with the SDK's retries
switched off. With the default model, `claude-haiku-5-5`, at $0.10 per million
input tokens and $0.50 per million output tokens:

- Worst case: 120 titles with every field at its cap is about 68,000
  characters of prompt. At a pessimistic 2.5 characters per token that is
  about 27,200 input tokens ($0.0027). Output is capped at 1,024 tokens
  ($0.0005). Together about **$0.003 a call**.
- Typical: 40 titles, about 4,800 input and 300 output tokens, about
  **$0.0006 a call**.
- At the default shared limit of 200 calls a day the most the feature can
  spend is about **$0.60 a day**.

Token counts are estimated from character counts; the server logs the real
ones for every call (and nothing else about it).

**Error Responses:**

- `400` - the body is not valid JSON, `mood` is too long, `type` is unknown,
  `max_minutes` is out of range, or `exclude` holds too many IDs or something
  that is not an ID
- `403` - the account is reserved
- `429` - a daily limit is used up. No model call was made. The body adds
  which limit (`user` for the user's own, `total` for the shared one) and
  when it resets; `Retry-After` gives the same in seconds:

  ```json
  {
    "error": "you have used all 10 of today's picks; the limit resets at 2026-11-23T00:00:00Z",
    "scope": "user",
    "resets_at": "2026-11-23T00:00:00Z"
  }
  ```

- `500` - the database could not be read, which includes the limit counters:
  when a limit cannot be checked no call is made
- `502` - Claude returned an error, declined, or gave an answer with no usable
  pick. The call counted
- `503` - recommendations are not enabled on this server
- `504` - Claude did not answer within 20 seconds, and the call counted. Or
  the request had under 5 seconds left of the 27 it may take, counted from
  its arrival, so Claude was not asked and nothing counted

## Request Examples

### cURL Examples

#### Get User Profile

```bash
curl -X GET "https://api.watchlistnotify.com/api/me" \
  -H "Authorization: Bearer YOUR_TOKEN"
```

#### Add Watchlist Item

```bash
curl -X POST "https://api.watchlistnotify.com/api/watchlist" \
  -H "Authorization: Bearer YOUR_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "title": "The Matrix",
    "type": "movie",
    "year": 1999,
    "tmdb_id": 603,
    "status": "planned"
  }'
```

#### Search Content

```bash
curl -X GET "https://api.watchlistnotify.com/api/search?query=matrix&type=movie" \
  -H "Authorization: Bearer YOUR_TOKEN"
```

#### Update Services

```bash
curl -X PATCH "https://api.watchlistnotify.com/api/me/services" \
  -H "Authorization: Bearer YOUR_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "add": ["netflix", "max"],
    "remove": ["hulu"]
  }'
```

### JavaScript Examples

#### Using Fetch API

```javascript
// Get user profile
const response = await fetch("https://api.watchlistnotify.com/api/me", {
  headers: {
    Authorization: `Bearer ${token}`,
  },
});
const user = await response.json();

// Add watchlist item
const response = await fetch("https://api.watchlistnotify.com/api/watchlist", {
  method: "POST",
  headers: {
    Authorization: `Bearer ${token}`,
    "Content-Type": "application/json",
  },
  body: JSON.stringify({
    title: "Inception",
    type: "movie",
    year: 2010,
    tmdb_id: 27205,
  }),
});
```

#### Using Axios

```javascript
import axios from "axios";

const api = axios.create({
  baseURL: "https://api.watchlistnotify.com",
  headers: {
    Authorization: `Bearer ${token}`,
  },
});

// Get watchlist
const { data } = await api.get("/api/watchlist", {
  params: { status: "planned", limit: 20 },
});

// Update preferences
await api.patch("/api/me/preferences", {
  digest_enabled: true,
  digest_interval: 7,
  digest_interval_unit: "days",
});
```

## WebSocket Support

**Status:** Not implemented in v0.9.0

**Planned for v1.1:**

- Real-time availability updates
- Live notification delivery
- Watchlist sync across devices

## Additional Resources

- **Swagger UI**: https://api.watchlistnotify.com/swagger/index.html
- **GitHub Repository**: https://github.com/neilsmahajan/watchlist-notify
- **Bruno API Collection**: See `docs/bruno/` for importable API requests
- **Support**: contact@watchlistnotify.com

## Changelog

### v0.9.0 (Current)

- Complete API implementation
- OpenAPI 3.0 specification
- Swagger UI documentation
- Batch availability endpoint
- CSV import functionality
- Digest email notifications

### Unreleased

- `GET /api/watchlist` embeds title metadata and availability, and adds the
  `service` and `available` filters, more sort keys, `meta.total`,
  `meta.region`, `meta.facets` and a `Server-Timing` header
- Availability is stored and refreshed daily instead of fetched per request
- IMDb sync: `PUT` and `DELETE /api/me/imdb` link and unlink a public IMDb
  list, `GET /api/me` reports it as `imdb_sync`, and watchlist items carry
  `source` and `imdb_missing_since`
- The CSV import skips rows the user already has without a TMDb lookup and
  reports rows it ran out of time for
- `GET /health` returns `503` when the database is unreachable
- CORS is limited to the frontend's origin
- Public read-only demo: `GET /api/demo/watchlist` and `GET /api/demo/services`
- Responses are gzip-compressed when the client accepts it
- The address `demo@watchlistnotify.com` is reserved: signing in with it is
  refused with `403`
- `POST /api/recommendations/tonight` picks up to three titles to watch
  tonight with Claude, behind per-user and shared daily limits; it is off
  unless the server has an Anthropic API key, and `GET /api/me` reports that
  as `features.recommendations`

### Upcoming

- v1.0: Rate limiting, API versioning
- v1.1: WebSocket support, webhooks
- v1.2: Advanced filtering, sorting options
