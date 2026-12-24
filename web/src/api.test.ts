import { afterEach, beforeEach, expect, test, vi } from "vitest"
import { ApiError, call } from "./api"
import { start } from "./session"

type Handler = (path: string, init: RequestInit) => Response | Promise<Response>

function serve(handler: Handler) {
  const mock = vi.fn(async (path: string, init: RequestInit = {}) => handler(path, init))
  vi.stubGlobal("fetch", mock)
  return mock
}

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status })
const auth = (init: RequestInit) => new Headers(init.headers).get("Authorization")

// A server that knows one session key, and gives it for each code.
function server(valid: string): Handler {
  return (path, init) => {
    if (path === "/api/session") return json(200, { session: valid, expires_in_seconds: 43200 })
    return auth(init) === `Bearer ${valid}` ? json(200, { path }) : json(401, { error: "token atau sesi tidak valid" })
  }
}

beforeEach(() => {
  sessionStorage.clear()
  history.replaceState(null, "", "/")
})

afterEach(() => {
  delete window.sentinelCode
  vi.unstubAllGlobals()
})

test("start exchanges the code and takes it out of the address first", async () => {
  history.replaceState(null, "", "/#code=abc")
  const before = history.length
  let hashDuringExchange: string | undefined
  const fetch = serve(() => {
    hashDuringExchange = location.href
    return json(200, { session: "key", expires_in_seconds: 43200 })
  })
  await start()
  expect(fetch).toHaveBeenCalledTimes(1)
  const [path, init] = fetch.mock.calls[0]!
  expect([path, init!.method, init!.body]).toEqual(["/api/session", "POST", '{"code":"abc"}'])
  expect(hashDuringExchange).toBe("http://127.0.0.1:47999/")
  expect(location.hash).toBe("")
  expect(history.length).toBe(before)

  const next = serve(() => json(200, {}))
  await call("GET", "/api/drives")
  expect(auth(next.mock.calls[0]![1]!)).toBe("Bearer key")
})

test.each([
  ["refused", () => json(401, { error: "x" })],
  ["disconnected", () => Promise.reject(new TypeError("Failed to fetch"))],
  ["no key in the answer", () => json(200, {})],
  ["no JSON", () => new Response("<html>")],
])("a failed exchange empties the address and keeps the old session: %s", async (_, answer) => {
  sessionStorage.setItem("sentinel-session", "old")
  history.replaceState(null, "", "/#code=abc")
  serve(answer)
  await start()
  expect(location.href).toBe("http://127.0.0.1:47999/")
  expect(sessionStorage.getItem("sentinel-session")).toBe("old")
})

test("start leaves other addresses alone", async () => {
  history.replaceState(null, "", "/#/drive/1")
  const fetch = serve(() => json(200, {}))
  await start()
  expect(fetch).not.toHaveBeenCalled()
  expect(location.hash).toBe("#/drive/1")
})

test("two calls that get 401 share one renewal", async () => {
  sessionStorage.setItem("sentinel-session", "old")
  window.sentinelCode = vi.fn(async () => "code")
  const fetch = serve(server("new"))
  const got = await Promise.all([call("GET", "/api/drives"), call("GET", "/api/alerts")])
  expect(got).toEqual([{ path: "/api/drives" }, { path: "/api/alerts" }])
  expect(window.sentinelCode).toHaveBeenCalledTimes(1)
  expect(fetch.mock.calls.filter(([path]) => path === "/api/session")).toHaveLength(1)
})

test("a late 401 for the old key uses the session renewed since", async () => {
  sessionStorage.setItem("sentinel-session", "old")
  window.sentinelCode = vi.fn(async () => "code")
  const answer = server("new")
  let release = () => {}
  const held = new Promise<void>((done) => (release = done))
  serve(async (path, init) => {
    const response = await answer(path, init)
    if (path === "/api/slow" && response.status === 401) await held
    return response
  })
  const slow = call("GET", "/api/slow")
  await call("GET", "/api/drives")
  release()
  expect(await slow).toEqual({ path: "/api/slow" })
  expect(window.sentinelCode).toHaveBeenCalledTimes(1)
})

test("a call is repeated only once", async () => {
  window.sentinelCode = vi.fn(async () => "code")
  const fetch = serve((path) => (path === "/api/session" ? json(200, { session: "k" }) : json(401, { error: "ditolak" })))
  await expect(call("GET", "/api/drives")).rejects.toMatchObject({ status: 401, message: "ditolak" })
  expect(fetch).toHaveBeenCalledTimes(3)
})

test.each([
  ["in a browser", undefined],
  ["the app gives no code", () => Promise.reject(new Error("no"))],
])("a session that cannot be renewed ends with 401: %s", async (_, sentinelCode) => {
  if (sentinelCode) window.sentinelCode = sentinelCode
  serve(server("new"))
  await expect(call("GET", "/api/drives")).rejects.toMatchObject({ status: 401 })
})

test("a lost connection is an ApiError with status 0", async () => {
  serve(() => Promise.reject(new TypeError("Failed to fetch")))
  const error = await call("GET", "/api/drives").catch((e: unknown) => e)
  expect(error).toBeInstanceOf(ApiError)
  expect(error).toMatchObject({ status: 0 })
})

test("call sends JSON and passes on the server's message", async () => {
  const fetch = serve(() => json(400, { error: "interval_minutes harus antara 1 dan 1440" }))
  await expect(call("PUT", "/api/settings", { interval_minutes: 0 })).rejects.toMatchObject({
    status: 400,
    message: "interval_minutes harus antara 1 dan 1440",
  })
  const init = fetch.mock.calls[0]![1]!
  expect([init.method, init.body, new Headers(init.headers).get("Content-Type")]).toEqual([
    "PUT",
    '{"interval_minutes":0}',
    "application/json",
  ])
})

test("an answer that is no JSON is an ApiError", async () => {
  serve(() => new Response("<html>", { status: 200 }))
  await expect(call("GET", "/api/drives")).rejects.toBeInstanceOf(ApiError)
  serve(() => new Response("<html>", { status: 502 }))
  await expect(call("GET", "/api/drives")).rejects.toMatchObject({ status: 502 })
})
