// The Bask metadata service.
//
// A media server with no key of its own asks here, and this asks The Movie
// Database once and remembers. It answers the same paths with the same JSON,
// so a server uses one client for both and only the address differs.
//
// TMDB allows an answer to be kept for six months. Everything here is asked
// for again before that, and what nobody has wanted in the meantime is thrown
// away instead.
//
// It is not an open door to TMDB: only a server linked to a Bask account may
// ask, and only the questions a media server has.

import { hash } from "../../src/crypto.js";
import { bearer, clientAddress, fail, json, now, tooMany } from "../../src/http.js";

const DAY = 24 * 60 * 60;

// An answer older than this is still given, and asked for again behind it.
const STALE_AFTER = 30 * DAY;
// Nothing found, which is likely to be news: a film released next week.
const EMPTY_STALE_AFTER = DAY;
// When the nightly pass asks again, a month inside the limit.
const REFRESH_AFTER = 150 * DAY;
// Six months at its shortest. Never answered with and never kept past this.
const KEEP_FOR = 180 * DAY;
// Something nobody has asked for in this long is not worth asking again.
const WANTED_WITHIN = 120 * DAY;

// How many are asked for again in one run, and how many at once. The run is
// hourly, so this is room for far more than there will be.
const REFRESH_BATCH = 400;
const REFRESH_AT_ONCE = 8;

// D1 refuses a row near two megabytes. Nothing a server asks for comes close.
const MAX_BODY = 1_500_000;

// How long a server that was let in is let in without asking again.
const TRUST_FOR = 10 * 60;

/** What may be asked, and which parameters change the answer. */
const QUESTIONS = [
  [/^\/search\/movie$/, ["query", "include_adult", "primary_release_year"]],
  [/^\/search\/tv$/, ["query", "include_adult", "first_air_date_year"]],
  [/^\/movie\/\d{1,10}$/, ["append_to_response"]],
  [/^\/tv\/\d{1,10}$/, ["append_to_response"]],
  [/^\/movie\/\d{1,10}\/release_dates$/, []],
  [/^\/tv\/\d{1,10}\/content_ratings$/, []],
  [/^\/(movie|tv)\/\d{1,10}\/images$/, ["include_image_language"]],
  [/^\/tv\/\d{1,10}\/season\/\d{1,5}\/episode\/\d{1,5}$/, []],
  [/^\/genre\/(movie|tv)\/list$/, []],
];

/** The values a parameter may take, where it is not free text. */
const ALLOWED = {
  include_adult: /^false$/,
  primary_release_year: /^\d{4}$/,
  first_air_date_year: /^\d{4}$/,
  append_to_response: /^(credits|aggregate_credits)$/,
  include_image_language: /^en,null$/,
};

export default {
  async fetch(request, env, ctx) {
    const url = new URL(request.url);
    try {
      return await route(request, env, ctx, url);
    } catch (err) {
      console.error("unhandled", err && err.stack ? err.stack : err);
      return fail(500, "something went wrong");
    }
  },

  async scheduled(_event, env, ctx) {
    ctx.waitUntil(refresh(env));
  },
};

async function route(request, env, ctx, url) {
  if (request.method !== "GET") return fail(405, "this service only answers questions");
  if (url.pathname === "/health") return json({ ok: true, commit: env.COMMIT || "unknown" });
  if (!url.pathname.startsWith("/3/")) return fail(404, "no such endpoint");

  const question = questionOf(url);
  if (!question) return fail(404, "that is not something this service answers");

  const server = await serverFor(request, env);
  if (!server) return fail(401, "only a server linked to a Bask account may ask");
  if (!(await allowed(env, server))) return tooMany();

  const kept = await env.DB.prepare(`SELECT status, body, fetched_at, used_at FROM answers WHERE question = ?`)
    .bind(question)
    .first();
  const age = kept ? now() - kept.fetched_at : Infinity;
  if (kept && age < KEEP_FOR) {
    if (now() - kept.used_at > DAY) {
      ctx.waitUntil(
        env.DB.prepare(`UPDATE answers SET used_at = ? WHERE question = ?`).bind(now(), question).run(),
      );
    }
    if (age > (isEmpty(kept) ? EMPTY_STALE_AFTER : STALE_AFTER)) ctx.waitUntil(ask(env, question));
    return answer(kept);
  }

  const fresh = await ask(env, question);
  if (!fresh) return fail(503, "The Movie Database is not answering", { "retry-after": "60" });
  return answer(fresh);
}

function answer({ status, body }) {
  return new Response(body, {
    status,
    headers: { "content-type": "application/json; charset=utf-8", "cache-control": "private, max-age=3600" },
  });
}

/** isEmpty is an answer that says there is nothing, which may change. */
function isEmpty({ status, body }) {
  return status !== 200 || body.includes('"results":[]');
}

/**
 * questionOf is the question in one fixed spelling, or nothing for one that
 * is not answered here.
 */
export function questionOf(url) {
  const path = url.pathname.slice(2);
  const known = QUESTIONS.find(([pattern]) => pattern.test(path));
  if (!known) return "";
  const params = new URLSearchParams();
  for (const name of known[1]) {
    const value = (url.searchParams.get(name) || "").trim().replace(/\s+/g, " ");
    if (!value) continue;
    if (name === "query") {
      if (value.length > 200) return "";
      params.set(name, value.toLowerCase());
    } else if (ALLOWED[name].test(value)) {
      params.set(name, value);
    } else {
      return "";
    }
  }
  if (known[1].includes("query") && !params.has("query")) return "";
  const asked = params.toString();
  return asked ? path + "?" + asked : path;
}

/** ask puts a question to TMDB and keeps the answer. Null when there is none. */
async function ask(env, question) {
  const target = new URL("https://api.themoviedb.org/3" + question);
  const headers = { accept: "application/json" };
  // A v4 token is a JWT and goes in a header; a v3 key is a parameter.
  if (env.TMDB_KEY.split(".").length === 3) headers.authorization = "Bearer " + env.TMDB_KEY;
  else target.searchParams.set("api_key", env.TMDB_KEY);

  let response;
  try {
    response = await (env.UPSTREAM || globalThis).fetch(target.toString(), {
      headers,
      signal: AbortSignal.timeout(10_000),
    });
  } catch (err) {
    // The name only: the message can hold the address, and that the key.
    console.error("tmdb did not answer", err && err.name);
    return null;
  }
  // Anything else is a fault at one end or the other, and not an answer.
  if (response.status !== 200 && response.status !== 404) {
    console.error("tmdb answered", response.status);
    return null;
  }
  const found = { status: response.status, body: await response.text() };
  if (found.body.length <= MAX_BODY) {
    await env.DB.prepare(
      `INSERT INTO answers (question, status, body, fetched_at, used_at) VALUES (?, ?, ?, ?, ?)
       ON CONFLICT(question) DO UPDATE SET
         status = excluded.status, body = excluded.body, fetched_at = excluded.fetched_at`,
    )
      .bind(question, found.status, found.body, now(), now())
      .run();
  }
  return found;
}

/**
 * refresh keeps everything inside the six months.
 *
 * What is still wanted is asked for again, oldest first. The rest goes, and
 * so does anything that could not be asked for again before the limit.
 */
export async function refresh(env) {
  const at = now();
  await env.DB.batch([
    env.DB.prepare(`DELETE FROM answers WHERE fetched_at < ?`).bind(at - KEEP_FOR),
    env.DB.prepare(`DELETE FROM answers WHERE fetched_at < ? AND used_at < ?`).bind(
      at - REFRESH_AFTER,
      at - WANTED_WITHIN,
    ),
    // A title nobody could find is somebody's file name, and not worth
    // holding on to.
    env.DB.prepare(
      `DELETE FROM answers WHERE fetched_at < ? AND (status <> 200 OR body LIKE '%"results":[]%')`,
    ).bind(at - 7 * DAY),
  ]);
  const { results } = await env.DB.prepare(
    `SELECT question FROM answers WHERE fetched_at < ? ORDER BY fetched_at LIMIT ?`,
  )
    .bind(at - REFRESH_AFTER, REFRESH_BATCH)
    .all();

  let failures = 0;
  for (let i = 0; i < results.length; i += REFRESH_AT_ONCE) {
    const batch = results.slice(i, i + REFRESH_AT_ONCE);
    const got = await Promise.all(batch.map((row) => ask(env, row.question)));
    failures += got.filter((one) => !one).length;
    // Not worth hammering a service that is down. The next hour tries again,
    // and there is a month of them.
    if (failures >= REFRESH_AT_ONCE) break;
  }
  if (results.length) console.log("refreshed", results.length, "failed", failures);
}

const trusted = new Map();

/**
 * serverFor asks the account service whether this is a server it knows.
 *
 * Remembered for a few minutes under a hash of the secret, because a scan
 * asks thousands of questions.
 */
async function serverFor(request, env) {
  const id = request.headers.get("x-bask-server") || "";
  const secret = bearer(request);
  if (!secret || !/^[A-Za-z0-9_-]{1,64}$/.test(id)) return "";
  // While the service is for a few, the ones it is for.
  if (env.SERVERS && !env.SERVERS.split(",").includes(id)) return "";

  const key = await hash(id + ":" + secret);
  if (trusted.get(key) > now()) return id;
  trusted.delete(key);
  if (env.RATE_LIMIT && !(await env.RATE_LIMIT.limit({ key: "who:" + clientAddress(request) })).success) return "";

  const known = await env.ACCOUNTS.fetch("https://account.internal/servers/" + id, {
    headers: { authorization: "Bearer " + secret },
  });
  await known.body?.cancel();
  if (known.status !== 200) return "";
  if (trusted.size > 1000) trusted.clear();
  trusted.set(key, now() + TRUST_FOR);
  return id;
}

async function allowed(env, server) {
  if (!env.RATE_LIMIT) return true;
  return (await env.RATE_LIMIT.limit({ key: "ask:" + server })).success;
}
