import { env, createExecutionContext, waitOnExecutionContext } from "cloudflare:test";
import { beforeEach, describe, expect, it } from "vitest";
import worker, { questionOf, refresh } from "../src/index.js";
import schema from "../schema.sql?raw";

const DAY = 24 * 60 * 60;
const seconds = () => Math.floor(Date.now() / 1000);

let asked;
let upstream;
let checks;

function configured(extra = {}) {
  return {
    DB: env.DB,
    TMDB_KEY: "the-key",
    ACCOUNTS: {
      fetch: async (url, init) => {
        checks += 1;
        const good = url.endsWith("/servers/s1") && init.headers.authorization === "Bearer secret";
        return new Response("{}", { status: good ? 200 : 401 });
      },
    },
    UPSTREAM: {
      fetch: async (url) => {
        asked.push(url);
        return upstream(url);
      },
    },
    ...extra,
  };
}

async function get(path, { server = "s1", secret = "secret", extra } = {}) {
  const ctx = createExecutionContext();
  const request = new Request("https://metadata.example" + path, {
    headers: { "x-bask-server": server, authorization: "Bearer " + secret },
  });
  const response = await worker.fetch(request, configured(extra), ctx);
  await waitOnExecutionContext(ctx);
  return { status: response.status, body: await response.json() };
}

const age = (question, days, used = days) =>
  env.DB.prepare(`UPDATE answers SET fetched_at = ?, used_at = ? WHERE question = ?`)
    .bind(seconds() - days * DAY, seconds() - used * DAY, question)
    .run();
const kept = async () =>
  (await env.DB.prepare(`SELECT question FROM answers ORDER BY question`).all()).results.map((r) => r.question);

beforeEach(async () => {
  asked = [];
  checks = 0;
  upstream = () => Response.json({ results: [{ id: 1 }] });
  await env.DB.exec("DROP TABLE IF EXISTS answers");
  for (const statement of schema.replace(/--.*$/gm, "").split(";")) {
    if (statement.trim()) await env.DB.prepare(statement).run();
  }
});

describe("answering", () => {
  it("asks TMDB once however the question is spelt", async () => {
    expect((await get("/3/search/movie?query=Arrival&include_adult=false")).body.results[0].id).toBe(1);
    expect((await get("/3/search/movie?include_adult=false&query=%20arrival%20&junk=1")).status).toBe(200);
    expect(asked).toHaveLength(1);
    expect(asked[0]).toContain("api_key=the-key");
    expect(asked[0]).not.toContain("junk");
  });

  it("remembers that there is nothing, for a while", async () => {
    upstream = () => Response.json({}, { status: 404 });
    expect((await get("/3/movie/9")).status).toBe(404);
    expect((await get("/3/movie/9")).status).toBe(404);
    expect(asked).toHaveLength(1);
    await age("/movie/9", 2);
    upstream = () => Response.json({ id: 9 });
    await get("/3/movie/9");
    expect((await get("/3/movie/9")).body.id).toBe(9);
  });

  it("gives an old answer and asks again behind it", async () => {
    await get("/3/movie/1");
    await age("/movie/1", 40);
    upstream = () => Response.json({ id: 2 });
    expect((await get("/3/movie/1")).body.results).toBeDefined();
    expect((await get("/3/movie/1")).body.id).toBe(2);
  });

  it("never gives one past six months", async () => {
    await get("/3/movie/1");
    await age("/movie/1", 181);
    upstream = () => new Response("no", { status: 500 });
    expect((await get("/3/movie/1")).status).toBe(503);
  });

  it("does not keep a fault, or repeat the key", async () => {
    upstream = () => {
      throw new Error("https://api.themoviedb.org/3/movie/1?api_key=the-key");
    };
    const got = await get("/3/movie/1");
    expect(got.status).toBe(503);
    expect(JSON.stringify(got.body)).not.toContain("the-key");
    expect(await kept()).toEqual([]);
  });
});

describe("who may ask, and what", () => {
  it("answers only a server the account service knows", async () => {
    expect((await get("/3/movie/1", { secret: "wrong" })).status).toBe(401);
    expect((await get("/3/movie/1", { server: "s2" })).status).toBe(401);
    expect((await get("/3/movie/1", { server: "../me" })).status).toBe(401);
    expect(asked).toHaveLength(0);
  });

  it("asks who a server is once", async () => {
    await get("/3/movie/1", { extra: {} });
    const before = checks;
    await get("/3/movie/2");
    expect(checks).toBe(before);
  });

  it("can be for named servers only", async () => {
    expect((await get("/3/movie/1", { extra: { SERVERS: "s8,s9" } })).status).toBe(401);
    expect((await get("/3/movie/1", { extra: { SERVERS: "s8,s1" } })).status).toBe(200);
  });

  it("is not a way to everything TMDB has", () => {
    const question = (path) => questionOf(new URL("https://m.example" + path));
    for (const path of [
      "/3/account", "/3/movie/1/changes", "/3/search/movie", "/3/movie/1/../../account",
      "/3/movie/1?append_to_response=credits,videos", "/3/search/movie?query=" + "x".repeat(201),
    ]) {
      expect(question(path), path).toBe("");
    }
    expect(question("/3/tv/5/season/1/episode/2")).toBe("/tv/5/season/1/episode/2");
    expect(question("/3/movie/1?append_to_response=credits")).toBe("/movie/1?append_to_response=credits");
  });
});

describe("keeping inside six months", () => {
  it("asks again for what is wanted and drops the rest", async () => {
    for (const id of [1, 2, 3, 4]) await get("/3/movie/" + id);
    await age("/movie/1", 160, 10);
    await age("/movie/2", 160, 159);
    await age("/movie/3", 185, 1);
    asked = [];
    await refresh(configured());
    expect(asked.map((url) => new URL(url).pathname)).toEqual(["/3/movie/1"]);
    expect(await kept()).toEqual(["/movie/1", "/movie/4"]);
    asked = [];
    await refresh(configured());
    expect(asked).toHaveLength(0);
  });

  it("forgets names nothing was found for", async () => {
    upstream = () => Response.json({ results: [] });
    await get("/3/search/movie?query=our+holiday");
    await age("/search/movie?query=our+holiday", 8, 0);
    await refresh(configured());
    expect(await kept()).toEqual([]);
  });

  it("stops when TMDB is down and keeps what it has", async () => {
    for (let id = 1; id <= 20; id++) await get("/3/movie/" + id);
    for (let id = 1; id <= 20; id++) await age("/movie/" + id, 160, 1);
    asked = [];
    upstream = () => new Response("", { status: 500 });
    await refresh(configured());
    expect(asked.length).toBe(8);
    expect(await kept()).toHaveLength(20);
  });
});
