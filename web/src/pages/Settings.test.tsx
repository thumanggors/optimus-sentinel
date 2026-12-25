import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react"
import { afterEach, beforeEach, expect, test, vi } from "vitest"
import { App } from "../App"
import { api, drive, type Sample } from "../testdata"

const minute = 60_000
const url = "https://contoh.test/alert?kunci=url-rahasia"
const secret = "rahasia-yang-panjang"

const logged = (["log", "info", "warn", "error", "debug"] as const).map((name) => vi.spyOn(console, name))

beforeEach(() => {
  vi.useFakeTimers({ now: new Date(2026, 11, 24, 14, 5) })
  history.replaceState(null, "", "/#/settings")
  sessionStorage.clear()
  localStorage.clear()
  logged.forEach((spy) => spy.mockClear())
})

afterEach(() => {
  expect(document.body.textContent).not.toMatch(/\b(aman|sehat|optimal)\b|\u2014/i)
  // Neither is written anywhere, whatever the test did.
  const kept = [document.body.textContent, location.href, JSON.stringify([{ ...sessionStorage }, { ...localStorage }]), JSON.stringify(logged.map((s) => s.mock.calls))]
  for (const value of ["url-rahasia", secret]) expect(kept.join()).not.toContain(value)
  cleanup()
  delete window.sentinelCode
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

const pass = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms))
const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status })
const field = (label: string) => screen.getByLabelText<HTMLInputElement>(label)
const type = (label: string, value: string) => fireEvent.change(field(label), { target: { value } })
const button = (name: string) => screen.getByRole("button", { name })
const region = (name: string) => screen.getByRole("region", { name })
const alertsIn = (name: string) => within(region(name)).queryAllByRole("alert").map((e) => e.textContent).filter((t) => t !== "")
const click = async (name: string) => {
  act(() => {
    button(name).focus()
    button(name).click()
  })
  await pass(0)
}

async function open(sample: Partial<Sample> = {}) {
  const fetch = api({ drives: [drive({ id: "a" })], ...sample })
  render(<App />)
  await pass(0)
  return fetch
}

type Fetch = ReturnType<typeof api>
const sent = (fetch: Fetch) => fetch.mock.calls.filter(([, init]) => init?.method === "PUT").map(([, init]) => JSON.parse(init!.body as string))

// refusing answers each change of the settings with this instead.
function refusing(usual: Fetch, answer: () => Response | Promise<Response>) {
  const fetch = vi.fn((path: string, init?: RequestInit) => (init?.method === "PUT" ? Promise.resolve(answer()) : usual(path, init)))
  vi.stubGlobal("fetch", fetch)
  return fetch as unknown as Fetch
}

const interval = "Interval pembacaan (menit)"

test.each(["0", "1441", "", "1,5", "1.440", "-1", "1e2", "abc"])("the interval %j is refused before it is sent", async (value) => {
  const fetch = await open()
  type(interval, value)
  await click("Simpan interval")
  expect(alertsIn("Pembacaan drive")).toEqual(["Isi bilangan bulat dari 1 sampai 1440, tanpa titik atau koma."])
  expect(field(interval).getAttribute("aria-invalid")).toBe("true")
  expect(document.activeElement).toBe(field(interval))
  expect(sent(fetch)).toEqual([])
})

test.each([1, 1440])("the interval %d is saved alone", async (minutes) => {
  const fetch = await open()
  expect(field(interval).value).toBe("15")
  type(interval, ` ${minutes} `)
  await click("Simpan interval")
  expect(sent(fetch)).toEqual([{ interval_minutes: minutes }])
  expect(field(interval).value).toBe(String(minutes))
  within(region("Pembacaan drive")).getByText(/^Tersimpan\./)
})

test("what is being typed is not overwritten by polling, but the rest follows it", async () => {
  await open()
  type(interval, "2")
  type("URL webhook", url)
  type("Rahasia", secret)
  api({ drives: [], interval: 30, webhook: { configured: true, error: null } })
  await pass(minute)
  expect([field(interval).value, field("URL webhook").value, field("Rahasia").value]).toEqual(["2", url, secret])
  // It cannot say that alerts arrive: the service does not tell.
  within(region("Webhook")).getByText(/^Webhook menyala\. Program mencoba .* tidak menunjukkan .* sentineld\.log\.$/)
})

test("an interval that was not edited follows the service, also after it was saved here", async () => {
  await open()
  type(interval, "20")
  await click("Simpan interval")
  api({ drives: [], interval: 30 })
  await pass(minute)
  expect(field(interval).value).toBe("30")
})

test("a refused interval keeps its text, and leaves the webhook alone", async () => {
  const usual = await open()
  refusing(usual, () => json(500, { error: "konfigurasi tidak bisa disimpan" }))
  type(interval, "20")
  type("URL webhook", url)
  await click("Simpan interval")
  expect(alertsIn("Pembacaan drive")).toEqual(["konfigurasi tidak bisa disimpan"])
  expect(alertsIn("Webhook")).toEqual([])
  expect([field(interval).value, field("URL webhook").value]).toEqual(["20", url])
})

test("without an answer it is not said that nothing was saved", async () => {
  const usual = await open()
  refusing(usual, () => Promise.reject(new TypeError("Failed to fetch")))
  type(interval, "20")
  await click("Simpan interval")
  expect(alertsIn("Pembacaan drive")[0]).toContain("belum pasti")
})

test("both fields of the webhook are required", async () => {
  const fetch = await open()
  await click("Simpan webhook")
  expect(alertsIn("Webhook")).toEqual(["Isi URL webhook.", "Isi rahasia. URL dan rahasia selalu disimpan bersama."])
  expect(document.activeElement).toBe(field("URL webhook"))
  type("URL webhook", url)
  type("Rahasia", " ".repeat(20))
  await click("Simpan webhook")
  expect(alertsIn("Webhook")).toEqual(["Isi rahasia. URL dan rahasia selalu disimpan bersama."])
  expect(document.activeElement).toBe(field("Rahasia"))
  expect(sent(fetch)).toEqual([])
})

test.each([
  ["a".repeat(15), 15],
  ["é".repeat(7) + "a", 15],
  ["a".repeat(513), 513],
  ["🔑".repeat(128) + "a", 513],
])("a secret of the wrong size is refused before it is sent: %#", async (value, size) => {
  const fetch = await open()
  type("URL webhook", url)
  type("Rahasia", value)
  await click("Simpan webhook")
  expect(alertsIn("Webhook")).toEqual([`Rahasia harus 16 sampai 512 byte, yang ini ${size} byte.`])
  expect(sent(fetch)).toEqual([])
})

test.each(["a".repeat(16), "é".repeat(8), "🔑".repeat(128)])("a secret of an allowed size is sent as it is: %#", async (value) => {
  const fetch = await open()
  type("URL webhook", ` ${url} `)
  type("Rahasia", value)
  await click("Simpan webhook")
  expect(sent(fetch)).toEqual([{ webhook_url: url, webhook_secret: value }])
})

test.each(["contoh.test", "ftp://contoh.test", "http://contoh.test", "http://localhost.contoh.test", "https://", `https://contoh.test/${"a".repeat(2048)}`])(
  "URL refused before it is sent: %#",
  async (value) => {
    const fetch = await open()
    type("URL webhook", value)
    type("Rahasia", secret)
    await click("Simpan webhook")
    expect(alertsIn("Webhook")).toHaveLength(1)
    expect(field("URL webhook").getAttribute("aria-invalid")).toBe("true")
    expect(sent(fetch)).toEqual([])
  },
)

test("after saving both fields are empty and the page says that nothing can be shown", async () => {
  const fetch = await open()
  const hook = region("Webhook")
  within(hook).getByText("Isi alert serta ID, model, dan nomor seri drive akan dikirim ke alamat ini.")
  within(hook).getByText(/masih terbuka dan belum pernah dicoba dikirim/)
  within(hook).getByText(/^Webhook mati/)
  expect(screen.queryByRole("button", { name: "Matikan webhook" })).toBeNull()
  type("URL webhook", url)
  type("Rahasia", secret)
  await click("Tampilkan rahasia")
  expect(field("Rahasia").type).toBe("text")
  await click("Simpan webhook")
  expect(sent(fetch)).toEqual([{ webhook_url: url, webhook_secret: secret }])
  expect([field("URL webhook").value, field("Rahasia").value, field("Rahasia").type]).toEqual(["", "", "password"])
  within(hook).getByText("Webhook tersimpan.")
  within(hook).getByText(/^Webhook menyala/)
  within(hook).getByText(/tidak bisa ditampilkan/)
  button("Matikan webhook")
})

test("a refused webhook shows the reason and keeps the fields", async () => {
  const usual = await open()
  refusing(usual, () => json(400, { error: "webhook_url harus berupa URL https yang valid" }))
  type("URL webhook", url)
  type("Rahasia", secret)
  await click("Simpan webhook")
  expect(alertsIn("Webhook")).toEqual(["webhook_url harus berupa URL https yang valid"])
  expect([field("URL webhook").value, field("Rahasia").value]).toEqual([url, secret])
})

test("the fields are locked while they are sent, and are sent once", async () => {
  const usual = await open()
  let release!: (r: Response) => void
  const fetch = refusing(usual, () => new Promise((done) => (release = done)))
  type("URL webhook", url)
  type("Rahasia", secret)
  await click("Simpan webhook")
  await click("Simpan webhook")
  expect(sent(fetch)).toHaveLength(1)
  expect(field("Rahasia").readOnly).toBe(true)
  release(json(200, {}))
  await pass(0)
  expect(field("Rahasia").readOnly).toBe(false)
})

test("the secret is hidden, not offered for storing, and has no name to be submitted with", async () => {
  await open()
  expect(field("Rahasia").type).toBe("password")
  expect(field("Rahasia").getAttribute("autocomplete")).toMatch(/^(off|new-password)$/)
  expect(field("URL webhook").getAttribute("autocomplete")).toBe("off")
  for (const label of ["Rahasia", "URL webhook"]) {
    expect(field(label).name).toBe("")
    expect(field(label).getAttribute("spellcheck")).toBe("false")
  }
  await click("Tampilkan rahasia")
  await click("Sembunyikan rahasia")
  expect(field("Rahasia").type).toBe("password")
})

test("leaving the page empties the fields", async () => {
  await open()
  const fields = [field("URL webhook"), field("Rahasia")]
  const fill = () => {
    type("URL webhook", url)
    type("Rahasia", secret)
  }
  fill()
  act(() => void dispatchEvent(new Event("pagehide")))
  expect(fields.map((f) => f.value)).toEqual(["", ""])
  fill()
  await act(async () => {
    location.hash = "#/"
    await vi.advanceTimersByTimeAsync(0)
  })
  expect(fields.map((f) => f.value)).toEqual(["", ""])
})

const session = (fetch: Fetch) => fetch.mock.calls.filter(([path]) => path === "/api/session").length

test("in the desktop app the service is checked before anything is sent", async () => {
  const usual = await open()
  const order: string[] = []
  window.sentinelCode = vi.fn(async () => {
    order.push("asked the app")
    return "code"
  })
  const fetch = vi.fn((path: string, init?: RequestInit) => {
    if (path === "/api/session") {
      order.push("session")
      return Promise.resolve(json(200, { session: "new" }))
    }
    if (init?.method === "PUT") order.push(`saved with ${new Headers(init.headers).get("Authorization")}`)
    return usual(path, init)
  })
  vi.stubGlobal("fetch", fetch)
  type("URL webhook", url)
  type("Rahasia", secret)
  await click("Simpan webhook")
  expect(order).toEqual(["asked the app", "session", "saved with Bearer new"])
  screen.getByText("Webhook tersimpan.")
})

test.each([
  ["the app has no code", async () => Promise.reject(new Error("no")), () => json(200, { session: "new" })],
  ["the code is refused", async () => "code", () => json(401, { error: "x" })],
  ["the connection is lost", async () => "code", () => Promise.reject(new TypeError("Failed to fetch"))],
  ["the app does not answer", () => new Promise<string>(() => {}), () => json(200, { session: "new" })],
] as [string, () => Promise<string>, () => Response | Promise<Response>][])("nothing is sent when the check fails: %s", async (_, code, answer) => {
  const usual = await open()
  window.sentinelCode = code
  const fetch = vi.fn((path: string, init?: RequestInit) => (path === "/api/session" ? Promise.resolve(answer()) : usual(path, init)))
  vi.stubGlobal("fetch", fetch)
  type("URL webhook", url)
  type("Rahasia", secret)
  await click("Simpan webhook")
  await pass(10_000)
  expect(alertsIn("Webhook")[0]).toContain("Keaslian service tidak bisa dipastikan")
  expect(sent(fetch as unknown as Fetch)).toEqual([])
  for (const [, init] of fetch.mock.calls) {
    expect(String(init?.body)).not.toContain(secret)
    expect(String(init?.body)).not.toContain("url-rahasia")
  }
  expect(field("Rahasia").value).toBe(secret) // to try again
})

test("in an ordinary browser no session is opened for saving", async () => {
  const fetch = await open()
  type("URL webhook", url)
  type("Rahasia", secret)
  await click("Simpan webhook")
  expect(session(fetch)).toBe(0)
  expect(sent(fetch)).toHaveLength(1)
})

test("turning the webhook off has to be confirmed in the page", async () => {
  const confirm = vi.fn()
  vi.stubGlobal("confirm", confirm)
  const fetch = await open({ webhook: { configured: true, error: null } })
  await click("Matikan webhook")
  const question = screen.getByRole("group", { name: "Matikan webhook?" })
  expect(question.textContent).toContain("dihapus dari pengaturan")
  expect(question.textContent).toContain("Paling banyak 5 cadangan config.json")
  expect(document.activeElement).toBe(question)
  await click("Batal")
  expect(screen.queryByRole("group", { name: "Matikan webhook?" })).toBeNull()
  expect(document.activeElement).toBe(button("Matikan webhook"))

  await click("Matikan webhook")
  fireEvent.keyDown(document.activeElement!, { key: "Escape" })
  expect(document.activeElement).toBe(button("Matikan webhook"))
  expect(sent(fetch)).toEqual([])

  await click("Matikan webhook")
  await click("Ya, matikan")
  expect(sent(fetch)).toEqual([{ webhook_url: "" }])
  expect(confirm).not.toHaveBeenCalled()
  within(region("Webhook")).getByText(/^Webhook mati\./)
  expect(document.activeElement!.textContent).toBe("Webhook dimatikan. URL dan rahasia sudah dihapus dari pengaturan.")
  expect(screen.queryByRole("button", { name: "Matikan webhook" })).toBeNull()
})

test("a refusal to turn the webhook off leaves the question open", async () => {
  const usual = await open({ webhook: { configured: true, error: null } })
  refusing(usual, () => json(500, { error: "kesalahan internal" }))
  await click("Matikan webhook")
  await click("Ya, matikan")
  expect(alertsIn("Webhook")).toEqual(["kesalahan internal"])
  button("Ya, matikan")
})

test("the error of the stored webhook is shown", async () => {
  await open({ webhook: { configured: true, error: "webhook tersimpan tetapi tidak bisa dibuka oleh akun service ini" } })
  within(region("Webhook")).getByText("Webhook tersimpan tetapi tidak bisa dibuka oleh akun service ini.")
  expect(within(region("Webhook")).queryByText(/^Webhook menyala/)).toBeNull()
  button("Matikan webhook")
})

test("settings that cannot be read show no form, but the version", async () => {
  await open({ interval: null })
  within(screen.getByRole("main")).getByText("config rusak")
  expect(screen.queryByLabelText(interval)).toBeNull()
  within(screen.getByRole("main")).getByText("Versi program: 1.2.3")
})

test("a lost connection is visible, and the version is not taken for the current one", async () => {
  await open()
  type(interval, "20")
  vi.stubGlobal("fetch", () => Promise.reject(new TypeError("Failed to fetch")))
  await pass(minute)
  screen.getByText("Tidak terhubung ke service, data terakhir dari 14.05")
  screen.getByText("Versi program: 1.2.3 (data lama)")
  expect(field(interval).value).toBe("20")
  cleanup()
  render(<App />)
  await pass(0)
  screen.getByText("Versi program: tidak tersedia")
})

test("the note about a saved interval goes away once the service has another one", async () => {
  const usual = await open()
  type(interval, "20")
  await click("Simpan interval")
  const note = () => within(region("Pembacaan drive")).queryByText(/^Tersimpan/)
  await pass(minute)
  expect(note()).not.toBeNull()
  api({ drives: [], interval: 30 })
  await pass(minute)
  expect([note(), field(interval).value]).toEqual([null, "30"])

  // Also when it never showed the saved one.
  vi.stubGlobal("fetch", usual)
  await pass(minute)
  const back = api({ drives: [], interval: 20 })
  refusing(back, () => json(200, {}))
  type(interval, "45")
  await click("Simpan interval")
  expect([note(), field(interval).value]).toEqual([null, "20"])
})

test("the note about the webhook goes away once the service says otherwise", async () => {
  await open()
  type("URL webhook", url)
  type("Rahasia", secret)
  await click("Simpan webhook")
  api({ drives: [] })
  await pass(minute)
  expect(screen.queryByText("Webhook tersimpan.")).toBeNull()
})

test("the question does not come back by itself after the webhook was turned off elsewhere", async () => {
  const on = { drives: [], webhook: { configured: true, error: null } }
  await open(on)
  await click("Matikan webhook")
  api({ drives: [] })
  await pass(minute)
  expect(screen.queryByRole("group", { name: "Matikan webhook?" })).toBeNull()
  expect(document.activeElement!.textContent).toBe("Webhook sudah mati.")
  api(on)
  await pass(minute)
  button("Matikan webhook")
  expect(screen.queryByRole("group", { name: "Matikan webhook?" })).toBeNull()
  expect(screen.queryByText("Webhook sudah mati.")).toBeNull()
})

test.each(["another page", "the tab"])("nothing is sent when %s was left during the check", async (left) => {
  const usual = await open()
  let answer!: (code: string) => void
  window.sentinelCode = () => new Promise((done) => (answer = done))
  const fetch = vi.fn((path: string, init?: RequestInit) =>
    path === "/api/session" ? Promise.resolve(json(200, { session: "new" })) : usual(path, init),
  )
  vi.stubGlobal("fetch", fetch)
  type("URL webhook", url)
  type("Rahasia", secret)
  await click("Simpan webhook")
  await act(async () => {
    if (left === "the tab") dispatchEvent(new Event("pagehide"))
    else location.hash = "#/"
    await vi.advanceTimersByTimeAsync(1)
  })
  answer("code")
  await pass(1)
  expect(fetch.mock.calls.some(([path]) => path === "/api/session")).toBe(true) // the check itself succeeded
  expect(sent(fetch as unknown as Fetch)).toEqual([])
  expect(screen.queryByText("Webhook tersimpan.")).toBeNull()
})
