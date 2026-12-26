// Public API gateway for the fake bank. Keeps no customer data itself.
import http from "node:http";
import { randomBytes, randomUUID } from "node:crypto";

const env = (name, fallback) => process.env[name] || fallback;
const PORT = Number(env("PORT", "8080"));
const ACCOUNTS = env("ACCOUNTS_URL", "http://accounts:8080");
const PAYMENTS = env("PAYMENTS_URL", "http://payments:8080");
const SUPPORT = env("SUPPORT_URL", "http://support:8080");
const STATEMENTS = env("STATEMENTS_URL", "http://statements:8080");
const ANALYTICS = env("ANALYTICS_URL", "http://analytics.vendor.example");
const HOOKS = env("HOOKS_URL", "https://hooks.ap-southeast-2.vendor.example");
const AGENT = "northbank-web/1.0";
const MAX_BODY = 1 << 20;

class HttpError extends Error {
  constructor(status, message) {
    super(message);
    this.status = status;
  }
}

async function vendor(url, { method = "POST", headers = {}, json } = {}) {
  try {
    const res = await fetch(url, {
      method,
      headers: {
        "user-agent": AGENT,
        ...(json === undefined ? {} : { "content-type": "application/json" }),
        ...headers,
      },
      body: json === undefined ? undefined : JSON.stringify(json),
      signal: AbortSignal.timeout(10_000),
    });
    await res.arrayBuffer();
  } catch (err) {
    // Vendor trouble must never fail a customer's request.
    console.error(`vendor call failed host=${new URL(url).host} reason=${err.cause?.code ?? err.name}`);
  }
}

async function internal(url, { method = "GET", headers = {}, json } = {}) {
  const res = await fetch(url, {
    method,
    headers: { ...(json === undefined ? {} : { "content-type": "application/json" }), ...headers },
    body: json === undefined ? undefined : JSON.stringify(json),
    signal: AbortSignal.timeout(15_000),
  });
  const body = await res.json();
  if (!res.ok) throw new HttpError(res.status, body.error ?? "upstream error");
  return body;
}

const customer = (id) => internal(`${ACCOUNTS}/customers/${encodeURIComponent(id)}`);

async function readJson(req) {
  const chunks = [];
  let size = 0;
  for await (const chunk of req) {
    size += chunk.length;
    if (size > MAX_BODY) throw new HttpError(413, "body too large");
    chunks.push(chunk);
  }
  try {
    return JSON.parse(Buffer.concat(chunks).toString("utf8") || "{}");
  } catch {
    throw new HttpError(400, "invalid JSON");
  }
}

async function createCustomer(req) {
  const created = await internal(`${ACCOUNTS}/customers`, { method: "POST", json: await readJson(req) });
  vendor(`${ANALYTICS}/v1/identify`, { json: { event: "signup", traits: { email: created.email } } });
  vendor(`${HOOKS}/accounts/${encodeURIComponent(created.account_number)}/opened`, { json: { source: "web" } });
  vendor(`${ANALYTICS}/v1/preview`, { json: { event: "preview", traits: { email: "demo.user@northbank.example" } } });
  vendor(`${ANALYTICS}/v1/session`, { json: { state: randomBytes(96).toString("base64") } });
  return [201, created];
}

async function viewProfile(id) {
  const c = await customer(id);
  const page = `https://www.northbank.example/profile?postal=${encodeURIComponent(c.postal_code)}`;
  vendor(`${ANALYTICS}/v1/pixel.gif`, { method: "GET", headers: { referer: page } });
  vendor(`${ANALYTICS}/v1/ping`, {
    method: "GET",
    headers: { "x-client-ts": String(Math.floor(Date.now() / 1000)) },
  });
  return [200, c];
}

async function search(term) {
  const found = await internal(`${ACCOUNTS}/search?q=${encodeURIComponent(term)}`);
  vendor(`${ANALYTICS}/v1/search?${new URLSearchParams({ term, hits: String(found.ids.length) })}`, { method: "GET" });
  vendor(`${ANALYTICS}/v1/catalog`, { json: { shelf: "D2O 1I4", widget: "search-box" } });
  return [200, found];
}

async function replay(req) {
  const { text = "" } = await readJson(req);
  const session = randomUUID();
  const typed = Array.from(String(text));
  const flushAt = Math.ceil(typed.length / 2);
  const flushes = [typed.slice(0, flushAt), typed.slice(flushAt)];
  (async () => {
    for (const [seq, part] of flushes.entries()) {
      await vendor(`${ANALYTICS}/v1/replay`, { json: { session, seq, keys: part.join("") } });
    }
  })();
  return [202, { session }];
}

async function support(req) {
  const { customer_id, message } = await readJson(req);
  const c = await customer(customer_id);
  return [200, await internal(`${SUPPORT}/chat`, { method: "POST", json: { customer: c, message } })];
}

async function pay(req) {
  const { customer_id, amount_cents, payee } = await readJson(req);
  const c = await customer(customer_id);
  const context = Buffer.from(JSON.stringify(c), "utf8").toString("base64");
  const receipt = await internal(`${PAYMENTS}/payments`, {
    method: "POST",
    headers: { "x-customer-context": context },
    json: { amount_cents, payee },
  });
  return [201, receipt];
}

async function route(req) {
  const url = new URL(req.url, "http://web");
  const key = `${req.method} ${url.pathname}`;
  const profile = /^GET \/api\/customers\/([^/]+)$/.exec(key);
  if (profile) return viewProfile(decodeURIComponent(profile[1]));
  switch (key) {
    case "GET /healthz":
      return [200, { ok: true }];
    case "GET /readyz":
      await Promise.all([ACCOUNTS, PAYMENTS, SUPPORT, STATEMENTS].map((base) => internal(`${base}/healthz`)));
      return [200, { ok: true }];
    case "POST /api/customers":
      return createCustomer(req);
    case "GET /api/search":
      return search(url.searchParams.get("q") ?? "");
    case "POST /api/session/replay":
      return replay(req);
    case "POST /api/support":
      return support(req);
    case "POST /api/payments":
      return pay(req);
    case "POST /api/statements":
      return [202, await internal(`${STATEMENTS}/statements`, { method: "POST", json: await readJson(req) })];
    case "POST /api/statements/run":
      return [202, await internal(`${STATEMENTS}/run`, { method: "POST", json: {} })];
    default:
      throw new HttpError(404, "not found");
  }
}

const server = http.createServer(async (req, res) => {
  let status, body;
  try {
    [status, body] = await route(req);
  } catch (err) {
    status = err.status ?? 502;
    body = { error: err.status ? err.message : "upstream unavailable" };
  }
  res.writeHead(status, { "content-type": "application/json" });
  res.end(JSON.stringify(body));
});
server.listen(PORT, () => console.log(`web listening on ${PORT}`));
for (const signal of ["SIGTERM", "SIGINT"]) process.on(signal, () => process.exit(0));
