// A server's own name, with the DNS service stood in for.

import { env } from "cloudflare:test";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import worker from "../src/index.js";
import schema from "../schema.sql?raw";
import { hash } from "../src/crypto.js";

let zone, asked, answers;

beforeEach(async () => {
  for (const statement of schema.replace(/--.*$/gm, "").split(";")) {
    if (statement.trim()) await env.DB.prepare(statement).run();
  }
  await env.DB.batch([
    env.DB.prepare(`DELETE FROM accounts`),
    env.DB.prepare(
      `INSERT INTO accounts (id, email, email_folded, password_hash, password_salt, created_at)
       VALUES ('a', 'a@example.com', 'a@example.com', '', '', 0)`,
    ),
  ]);
  for (const id of ["one", "two"]) {
    await env.DB.prepare(
      `INSERT INTO servers (id, owner_id, name, secret_hash, created_at) VALUES (?, 'a', 'House', ?, 0)`,
    )
      .bind(id, await hash("secret-" + id))
      .run();
  }

  zone = [];
  asked = [];
  answers = () => new Response("{}");
  let next = 0;
  vi.stubGlobal("fetch", async (address, init = {}) => {
    const url = new URL(address);
    asked.push(`${init.method || "GET"} ${url.host}${url.pathname}`);
    if (url.host !== "api.cloudflare.com") return answers(url);
    expect(init.headers.authorization).toBe("Bearer dns");
    if (init.method === "GET") {
      const result = zone.filter(
        (one) => one.name === url.searchParams.get("name.exact") && one.type === url.searchParams.get("type"),
      );
      return Response.json({ success: true, result });
    }
    const { deletes, posts } = JSON.parse(init.body);
    zone = zone.filter((one) => !deletes.some(({ id }) => id === one.id));
    for (const one of posts) zone.push({ id: String(++next), ...one });
    return Response.json({ success: true, result: {} });
  });
});
afterEach(() => vi.unstubAllGlobals());

async function call(method, path, { body, secret = "secret-one", from = "203.0.113.7", extra = {} } = {}) {
  const response = await worker.fetch(
    new Request("https://account.example/servers/one/direct" + path, {
      method,
      headers: { authorization: "Bearer " + secret, "cf-connecting-ip": from },
      body: body && JSON.stringify(body),
    }),
    { ...env, DNS_TOKEN: "dns", DNS_ZONE: "zone", DIRECT_DOMAIN: "direct.example", ...extra },
  );
  return { status: response.status, body: await response.json() };
}

describe("a server's own name", () => {
  it("points where the server asked from, and follows it", async () => {
    const first = await call("PUT", "");
    expect(first.status).toBe(200);
    expect(first.body.address).toBe("203.0.113.7");
    expect(first.body.host).toMatch(/^[0-9a-f]{20}\.direct\.example$/);
    expect(zone).toMatchObject([{ name: first.body.host, type: "A", content: "203.0.113.7", proxied: false }]);

    asked = [];
    await call("PUT", "");
    expect(asked).toEqual(["GET api.cloudflare.com/client/v4/zones/zone/dns_records"]);

    const moved = await call("PUT", "", { from: "198.51.100.2" });
    expect(moved.body.host).toBe(first.body.host);
    expect(zone.map((one) => one.content)).toEqual(["198.51.100.2"]);
  });

  it("is only for the server whose secret it is", async () => {
    expect((await call("PUT", "", { secret: "secret-two" })).status).toBe(401);
    expect((await call("DELETE", "", { secret: "" })).status).toBe(401);
    expect(asked).toEqual([]);
  });

  it("needs an IPv4 address to point at", async () => {
    expect((await call("PUT", "", { from: "2001:db8::1" })).status).toBe(400);
    expect(zone).toEqual([]);
  });

  it("puts up a proof, and nothing that is not one", async () => {
    const { host } = (await call("PUT", "")).body;
    const proof = "a".repeat(43);
    expect((await call("PUT", "/proof", { body: { records: [proof] } })).status).toBe(200);
    expect(zone[1]).toMatchObject({ name: "_acme-challenge." + host, type: "TXT", content: `"${proof}"` });
    for (const records of [["v=spf1 -all"], [proof, proof, proof], [7]]) {
      expect((await call("PUT", "/proof", { body: { records } })).status).toBe(400);
    }
    expect((await call("DELETE", "")).status).toBe(200);
    expect(zone).toEqual([]);
  });

  it("tries the server's own door and no other", async () => {
    const { host } = (await call("PUT", "")).body;
    asked = [];
    expect((await call("POST", "/check", { body: { port: 23456, host: "example.com" } })).body.reachable).toBe(true);
    expect(asked).toEqual([`GET ${host}:23456/identity`]);
    answers = () => {
      throw new Error("refused");
    };
    expect((await call("POST", "/check", { body: { port: 23456 } })).body.reachable).toBe(false);
    expect((await call("POST", "/check", { body: { port: 22 } })).status).toBe(400);
  });

  it("says so where names are not given out", async () => {
    expect((await call("PUT", "", { extra: { DNS_TOKEN: undefined } })).status).toBe(501);
  });
});
