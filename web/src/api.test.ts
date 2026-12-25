import { afterEach, beforeEach, expect, test, vi } from "vitest"
import { ApiError, call } from "./api"
import { serverVerified, start } from "./session"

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
  vi.useRealTimers()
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
  ["the app has no token", async () => null],
])("a session that cannot be renewed ends with 401: %s", async (_, sentinelCode) => {
  if (sentinelCode) window.sentinelCode = sentinelCode
  serve(server("new"))
  await expect(call("GET", "/api/drives")).rejects.toMatchObject({ status: 401 })
})

test("a service that the app cannot reach or does not trust is no ended session", async () => {
  sessionStorage.setItem("sentinel-session", "old")
  window.sentinelCode = () => Promise.reject(new Error("no"))
  serve(server("new"))
  await expect(call("GET", "/api/drives")).rejects.toMatchObject({ status: 0, timedOut: false })
  window.sentinelCode = async () => "code"
  expect(await call("GET", "/api/drives")).toEqual({ path: "/api/drives" })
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

test("a renewal that fails is shared, and does not keep a later one from working", async () => {
  sessionStorage.setItem("sentinel-session", "old")
  window.sentinelCode = vi.fn(() => Promise.reject(new Error("no")))
  serve(server("new"))
  const got = await Promise.allSettled([call("GET", "/api/drives"), call("GET", "/api/alerts")])
  expect(got.map((r) => r.status === "rejected" && r.reason.status)).toEqual([0, 0])
  expect(window.sentinelCode).toHaveBeenCalledTimes(1)

  window.sentinelCode = vi.fn(async () => "code")
  expect(await call("GET", "/api/drives")).toEqual({ path: "/api/drives" })
})

// A promise to be settled by the test.
function pending<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((yes, no) => ([resolve, reject] = [yes, no]))
  return { promise, resolve, reject }
}

test("start during a renewal that then fails", async () => {
  sessionStorage.setItem("sentinel-session", "old")
  const code = pending<string>()
  window.sentinelCode = vi.fn(() => code.promise)
  serve(server("new"))
  const waiting = call("GET", "/api/drives")
  await vi.waitFor(() => expect(window.sentinelCode).toHaveBeenCalled())
  history.replaceState(null, "", "/#code=abc")
  await start()
  code.reject(new Error("no"))
  expect(await waiting).toEqual({ path: "/api/drives" })
})

test("start still under way when the renewal fails", async () => {
  sessionStorage.setItem("sentinel-session", "old")
  const code = pending<string>()
  const exchange = pending<void>()
  window.sentinelCode = vi.fn(() => code.promise)
  const answer = server("new")
  serve(async (path, init) => {
    if (path === "/api/session") await exchange.promise
    return answer(path, init)
  })
  const waiting = call("GET", "/api/drives").catch((e: unknown) => e)
  await vi.waitFor(() => expect(window.sentinelCode).toHaveBeenCalled())
  history.replaceState(null, "", "/#code=abc")
  const started = start()
  code.reject(new Error("no"))
  await new Promise((done) => setTimeout(done, 10))
  exchange.resolve()
  await started
  expect(await waiting).toEqual({ path: "/api/drives" })
})

test("a 401 while start is under way waits for its session", async () => {
  sessionStorage.setItem("sentinel-session", "old")
  const exchange = pending<void>()
  const answer = server("new")
  serve(async (path, init) => {
    if (path === "/api/session") await exchange.promise
    return answer(path, init)
  })
  history.replaceState(null, "", "/#code=abc")
  const started = start()
  const waiting = call("GET", "/api/drives").catch((e: unknown) => e)
  await new Promise((done) => setTimeout(done, 10))
  exchange.resolve()
  await started
  expect(await waiting).toEqual({ path: "/api/drives" })
})

test("a connection lost during the renewal is no ended session", async () => {
  window.sentinelCode = async () => "code"
  serve((path) => (path === "/api/session" ? Promise.reject(new TypeError("Failed to fetch")) : json(401, { error: "x" })))
  await expect(call("GET", "/api/drives")).rejects.toMatchObject({ status: 0 })
  serve(server("new"))
  expect(await call("GET", "/api/drives")).toEqual({ path: "/api/drives" })
})

// outcome records what became of a promise, without waiting for it.
function outcome(promise: Promise<unknown>) {
  const o: { settled: boolean; value?: unknown } = { settled: false }
  const set = (value: unknown) => Object.assign(o, { settled: true, value })
  promise.then(set, set)
  return o
}

const endless = () => new Response(new ReadableStream({ start: (c) => c.enqueue(new TextEncoder().encode("{")) }))

test.each([
  ["no answer", "/api/drives", 10_000, () => new Promise<Response>(() => {})],
  ["endless body", "/api/drives", 10_000, endless],
  ["no answer to a history request", "/api/drives/1/history?range=30d", 60_000, () => new Promise<Response>(() => {})],
  ["endless history", "/api/drives/1/history?range=30d", 60_000, endless],
])("a request has a time limit: %s", async (_, path, limit, answer) => {
  vi.useFakeTimers()
  const fetch = serve(answer)
  const got = outcome(call("GET", path))
  await vi.advanceTimersByTimeAsync(limit - 1)
  expect(got.settled).toBe(false)
  await vi.advanceTimersByTimeAsync(1)
  expect(got.value).toMatchObject({ status: 0 })
  expect(fetch.mock.calls[0]![1]!.signal!.aborted).toBe(true)

  serve(() => json(200, { ok: true }))
  expect(await call("GET", path)).toEqual({ ok: true })
})

test("call takes another time limit", async () => {
  vi.useFakeTimers()
  serve(() => new Promise<Response>(() => {}))
  const got = outcome(call("GET", "/api/drives", undefined, 20_000))
  await vi.advanceTimersByTimeAsync(19_999)
  expect(got.settled).toBe(false)
  await vi.advanceTimersByTimeAsync(1)
  expect(got.value).toMatchObject({ status: 0 })
})

test.each([
  ["the app gives no answer", () => new Promise<string>(() => {}), server("new")],
  [
    "the exchange gets no answer",
    async () => "code",
    (path: string) => (path === "/api/session" ? new Promise<Response>(() => {}) : json(401, { error: "x" })),
  ],
] as [string, () => Promise<string>, Handler][])("a renewal has a time limit: %s", async (_, sentinelCode, answer) => {
  vi.useFakeTimers()
  window.sentinelCode = sentinelCode
  serve(answer)
  const got = outcome(call("GET", "/api/drives"))
  await vi.advanceTimersByTimeAsync(10_000)
  expect(got.value).toMatchObject({ status: 0, timedOut: false }) // it concerns every request

  window.sentinelCode = async () => "code"
  serve(server("new"))
  expect(await call("GET", "/api/drives")).toEqual({ path: "/api/drives" })
})

test("in a browser there is nothing to check before a secret is sent", async () => {
  const fetch = serve(server("new"))
  expect(await serverVerified()).toBe(true)
  expect(fetch).not.toHaveBeenCalled()
})

test("without a token the app cannot check the service", async () => {
  window.sentinelCode = async () => null
  serve(server("new"))
  expect(await serverVerified()).toBe(false)
})

test("a code in the address does not stand in for the check by the app", async () => {
  const exchange = pending<void>()
  const answer = server("new")
  serve(async (path, init) => {
    if (path === "/api/session") await exchange.promise
    return answer(path, init)
  })
  window.sentinelCode = vi.fn(() => Promise.reject(new Error("no")))
  history.replaceState(null, "", "/#code=abc")
  const started = start() // before the check
  const got = serverVerified()
  exchange.resolve()
  await started
  expect(await got).toBe(false)
  expect(window.sentinelCode).toHaveBeenCalledTimes(1)
})

test("nor does one that arrives while the app is asked", async () => {
  const code = pending<string>()
  const exchange = pending<void>()
  window.sentinelCode = vi.fn(() => code.promise)
  const answer = server("new")
  serve(async (path, init) => {
    if (path === "/api/session") await exchange.promise
    return answer(path, init)
  })
  const got = serverVerified()
  await vi.waitFor(() => expect(window.sentinelCode).toHaveBeenCalled())
  history.replaceState(null, "", "/#code=abc")
  const started = start()
  code.reject(new Error("no"))
  await new Promise((done) => setTimeout(done, 10))
  exchange.resolve()
  await started
  expect(await got).toBe(false)
})

test("a renewal under way is not taken for the check either", async () => {
  sessionStorage.setItem("sentinel-session", "old")
  const first = pending<string>()
  const ask = vi.fn(() => Promise.reject(new Error("no")) as Promise<string>).mockImplementationOnce(() => first.promise)
  window.sentinelCode = ask
  serve(server("new"))
  const waiting = call("GET", "/api/drives")
  await vi.waitFor(() => expect(ask).toHaveBeenCalledTimes(1))
  const got = serverVerified()
  first.resolve("code")
  await waiting
  expect(await got).toBe(false)
  expect(ask).toHaveBeenCalledTimes(2)
})
