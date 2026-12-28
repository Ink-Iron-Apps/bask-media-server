// A name for a server that answers the internet itself.
//
// A client will only sign in over an encrypted connection, that takes a
// certificate, and a certificate takes a name. So each server that asks gets
// one, pointed at the address it asked from and nowhere else, and may put up
// the record a certificate authority looks for. The certificate and its key
// are made on the server and never pass through here. Nor does anything that
// is played.
//
// Two settings: DIRECT_DOMAIN, which the names are under, with the DNS_ZONE it
// is in, and the secret DNS_TOKEN, which may edit that zone's DNS and nothing
// else.

import { hash } from "./crypto.js";
import { clientAddress, fail, json, limit, readJSON, tooMany } from "./http.js";

const API = "https://api.cloudflare.com/client/v4/zones/";
// Short, so a household whose address changes is found again soon.
const TTL = 60;
const PROOF = /^[A-Za-z0-9_-]{43}$/;

/** directRoute answers for a server that has already shown its secret. */
export async function directRoute(request, env, serverID, method, rest) {
  if (!env.DNS_TOKEN || !env.DNS_ZONE || !env.DIRECT_DOMAIN) {
    return fail(501, "this account service does not give servers a name");
  }
  if (!(await limit(env, "direct:" + serverID))) return tooMany();
  const host = await hostFor(env, serverID);

  if (method === "PUT" && rest === "") return point(request, env, host);
  if (method === "DELETE" && rest === "") {
    await records(env, host, "A", []);
    await records(env, "_acme-challenge." + host, "TXT", []);
    return json({ ok: true });
  }
  if (method === "PUT" && rest === "/proof") return prove(request, env, host);
  if (method === "POST" && rest === "/check") return check(request, host);
  return fail(404, "no such endpoint");
}

/**
 * hostFor is always the same name for the same server, and says nothing about
 * which: certificates are published for anybody to read.
 */
async function hostFor(env, serverID) {
  const digest = await hash("direct:" + serverID);
  const label = [...atob(digest.replace(/-/g, "+").replace(/_/g, "/"))]
    .slice(0, 10)
    .map((byte) => byte.charCodeAt(0).toString(16).padStart(2, "0"))
    .join("");
  return `${label}.${env.DIRECT_DOMAIN}`;
}

async function point(request, env, host) {
  const address = clientAddress(request);
  if (!/^\d{1,3}(\.\d{1,3}){3}$/.test(address)) return fail(400, "that did not come from an IPv4 address");
  await records(env, host, "A", [address]);
  return json({ host, address });
}

async function prove(request, env, host) {
  const { value: body, error } = await readJSON(request);
  if (error) return error;
  const given = Array.isArray(body.records) ? body.records : [];
  if (given.length > 2 || !given.every((one) => typeof one === "string" && PROOF.test(one))) {
    return fail(400, "that is not a proof a certificate authority asks for");
  }
  await records(env, "_acme-challenge." + host, "TXT", given.map((one) => `"${one}"`));
  return json({ ok: true });
}

/**
 * check tries the door from outside.
 *
 * Only ever this server's own name, which only ever points at where it asked
 * from. An answer over a connection whose certificate checks out can only have
 * come from the server that holds the key.
 */
async function check(request, host) {
  const { value: body, error } = await readJSON(request);
  if (error) return error;
  const port = Number(body.port);
  if (!Number.isInteger(port) || port < 1024 || port > 65535) return fail(400, "that is not a port");
  let reachable = false;
  try {
    const answer = await fetch(`https://${host}:${port}/identity`, {
      redirect: "manual",
      signal: AbortSignal.timeout(10000),
    });
    reachable = answer.status === 200;
    await answer.body?.cancel();
  } catch (err) {
    console.log("no answer", String(err));
  }
  return json({ reachable });
}

/** records makes these the only records of a kind at a name. */
async function records(env, name, type, contents) {
  const query = new URLSearchParams({ "name.exact": name, type });
  const existing = await dns(env, "GET", "/dns_records?" + query);
  const deletes = existing.filter((one) => !contents.includes(one.content)).map(({ id }) => ({ id }));
  const posts = contents
    .filter((content) => !existing.some((one) => one.content === content))
    .map((content) => ({ name, type, content, ttl: TTL, proxied: false }));
  if (deletes.length || posts.length) await dns(env, "POST", "/dns_records/batch", { deletes, posts });
}

async function dns(env, method, path, body) {
  const response = await fetch(API + env.DNS_ZONE + path, {
    method,
    headers: { authorization: "Bearer " + env.DNS_TOKEN, "content-type": "application/json" },
    body: body && JSON.stringify(body),
    signal: AbortSignal.timeout(10000),
  });
  const answer = await response.json();
  if (!response.ok || !answer.success) {
    throw new Error(`DNS ${method} answered ${response.status}: ${JSON.stringify(answer.errors)}`);
  }
  return answer.result;
}
