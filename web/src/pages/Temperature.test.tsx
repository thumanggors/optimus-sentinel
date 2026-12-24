import { act, cleanup, render, screen } from "@testing-library/react"
import { afterEach, beforeEach, expect, test, vi } from "vitest"
import { App } from "../App"
import { api, drive, limits, point, type Sample } from "../testdata"
import { drawn } from "../testsetup"

const minute = 60_000

beforeEach(() => {
  vi.useFakeTimers({ now: new Date(2026, 11, 24, 14, 5) })
  history.replaceState(null, "", "/#/temperature")
  sessionStorage.clear()
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

const pass = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms))
const text = (name: string) => screen.getByRole("region", { name }).textContent!
const readings = (value: number | null) =>
  [30, 15, 0].map((n) => point({ taken_at: new Date(Date.now() - n * minute).toISOString(), temperature_c: value }))

async function open(sample: Sample) {
  const fetch = api(sample)
  render(<App />)
  for (const _ of [1, 2, 3]) await pass(0)
  return fetch
}

const sample = (): Sample => ({
  drives: [
    drive({ id: "a", temperature_c: 71, last_status: "failed" }),
    drive({ id: "b", last_status: "standby", stale: true }),
    drive({ id: "c", temperature_c: null }),
  ],
  metrics: { a: {}, b: {}, c: {} },
  limits: { a: limits(70), b: limits(50, true), c: limits(70, true) },
  histories: { a: readings(71), b: readings(37), c: readings(null) },
})

test("one chart per drive with its limits, and marks of what is not current", async () => {
  await open(sample())
  expect(text("Model a")).toMatch(/71 °C di atas ambang drive 70 °C.*Pembacaan terakhir gagal.*ambang drive 70 °C/)
  expect(text("Model b")).toMatch(/37 °C.*Sedang standby.*Data usang.*ambang bawaan 50 °C.*batas kritis \(ambang bawaan\) 60 °C/)
  expect(text("Model c")).toMatch(/tidak tersedia.*Suhu tidak dilaporkan drive ini\./)
  expect(drawn).toHaveLength(2)
  expect(screen.getByRole("link", { name: "Model a" }).getAttribute("href")).toBe("#/drive/a")
  expect(screen.getByRole("main").textContent).not.toMatch(/kipas/i)
})

test("histories are asked for one after the other", async () => {
  const s = sample()
  let running = 0
  let most = 0
  const fetch = api(s)
  const usual = fetch.getMockImplementation()!
  fetch.mockImplementation(async (path) => {
    if (!path.includes("/history")) return usual(path)
    most = Math.max(most, ++running)
    await new Promise((done) => setTimeout(done, 100))
    running--
    return usual(path)
  })
  render(<App />)
  await pass(0)
  await pass(0)
  await pass(150)
  expect(text("Model a")).toContain("Terbaru")
  expect(text("Model b")).toContain("Memuat riwayat, rentang 24 jam.")
  await pass(300)
  expect(text("Model b")).toContain("Terbaru")
  expect(most).toBe(1)
})

test("a history that fails is told for its drive only", async () => {
  const fetch = api(sample())
  const usual = fetch.getMockImplementation()!
  fetch.mockImplementation(async (path) => (path.startsWith("/api/drives/a/h") ? new Response('{"error":"gangguan"}', { status: 500 }) : usual(path)))
  render(<App />)
  for (const _ of [1, 2, 3]) await pass(0)
  expect(text("Model a")).toMatch(/gangguan.*Coba lagi/)
  expect(text("Model b")).toContain("Terbaru")
})

test("a lost connection asks for one history only, and keeps old charts with a notice", async () => {
  await open(sample())
  const lost = vi.fn((_: string) => Promise.reject(new TypeError("Failed to fetch")))
  vi.stubGlobal("fetch", lost)
  await pass(6 * minute)
  expect(lost.mock.calls.filter(([path]) => path.includes("/history")).length).toBeLessThanOrEqual(2)
  for (const name of ["Model a", "Model b"]) {
    expect(text(name)).toContain("Tidak terhubung ke service, data terakhir dari 14.05")
    expect(text(name)).toContain("Rincian tidak bisa diperbarui")
    expect(text(name)).toContain("Terbaru")
  }
})

// slow keeps the history of drive a from being answered.
function slow(fetch: ReturnType<typeof api>) {
  const usual = fetch.getMockImplementation()!
  fetch.mockImplementation(async (path) => (path.startsWith("/api/drives/a/h") ? new Promise<Response>(() => {}) : usual(path)))
}

test("a history that takes too long is no lost connection, and the others are read", async () => {
  slow(api(sample()))
  render(<App />)
  for (const _ of [1, 2, 3]) await pass(0)
  expect(text("Model b")).toContain("Memuat riwayat")
  await pass(60_000)
  await pass(0)
  expect(text("Model a")).toContain("Riwayat belum selesai dibaca dalam batas waktu.")
  expect(text("Model a")).not.toMatch(/Tidak terhubung|Pastikan service/)
  expect(text("Model b")).toContain("Terbaru")
})

test("a history that takes too long leaves the older chart, with its time", async () => {
  slow(await open(sample()))
  await pass(5 * minute)
  await pass(minute)
  await pass(0)
  expect(text("Model a")).toMatch(/Riwayat belum selesai dibaca dalam batas waktu.*data terakhir dari 14\.05.*Terbaru/)
  expect(text("Model a")).not.toMatch(/Tidak terhubung|Pastikan service/)
  expect(text("Model b")).not.toContain("data terakhir")
})

test("a session that cannot be renewed in time is a lost connection for all histories", async () => {
  const fetch = api(sample())
  const usual = fetch.getMockImplementation()!
  fetch.mockImplementation(async (path) => (path.includes("/history") ? new Response('{"error":"x"}', { status: 401 }) : usual(path)))
  window.sentinelCode = () => new Promise(() => {})
  try {
    render(<App />)
    for (const _ of [1, 2, 3]) await pass(0)
    await pass(10_000)
    for (const name of ["Model a", "Model b", "Model c"]) {
      expect(text(name)).toContain("Tidak terhubung ke service Optimus Sentinel.")
      expect(text(name)).not.toContain("Riwayat belum selesai")
    }
    expect(fetch.mock.calls.filter(([path]) => path.includes("/history"))).toHaveLength(1)
  } finally {
    delete window.sentinelCode
  }
})

test("a drive that is not read any more", async () => {
  await open({ drives: [drive({ id: "a", last_read_at: new Date(Date.now() - 46 * minute).toISOString() })] })
  expect(text("Model a")).toContain("Tidak terbaca lagi")
})

test("limits that cannot be read are not missing in silence", async () => {
  const fetch = api(sample())
  const usual = fetch.getMockImplementation()!
  fetch.mockImplementation(async (path) => (/\/drives\/\w$/.test(path) ? new Response('{"error":"gangguan"}', { status: 500 }) : usual(path)))
  render(<App />)
  for (const _ of [1, 2, 3]) await pass(0)
  expect(text("Model a")).toContain("Rincian tidak bisa dibaca")
  expect(text("Model a")).not.toContain("ambang drive")
})

test("no drives", async () => {
  await open({ drives: [] })
  screen.getByText("Belum ada drive yang terbaca.")
})
