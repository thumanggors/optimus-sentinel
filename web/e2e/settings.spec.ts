import type { Page } from "@playwright/test"
import { noOverflow, noSeriousViolations, widths } from "./checks"
import { expect, type Server, test } from "./server"

const url = "https://contoh.invalid/alert?kunci=url-rahasia"
const secret = "rahasia-yang-panjang"

// open collects what the console says, which includes violations of the CSP.
async function open(page: Page, server: Server, width: number, hash: string, title: string) {
  const said: string[] = []
  page.on("console", (m) => said.push(m.text()))
  page.on("pageerror", (e) => said.push(String(e)))
  await page.setViewportSize({ width, height: 800 })
  await page.goto(await server.url())
  await expect(page.getByRole("heading", { level: 1, name: "Ringkasan" })).toBeVisible()
  await page.evaluate((h) => (location.hash = h), hash)
  await expect(page.getByRole("heading", { level: 1, name: title })).toBeVisible()
  return said
}

const openSettings = async (page: Page, server: Server, width: number) => {
  const said = await open(page, server, width, "#/settings", "Pengaturan")
  await expect(page.getByLabel("URL webhook")).toBeVisible()
  return said
}

const openAlerts = async (page: Page, server: Server, width: number, query = "") => {
  const said = await open(page, server, width, `#/alerts${query}`, "Riwayat alert")
  await expect(page.locator(".alert").first()).toBeVisible()
  return said
}

const largeText = (page: Page) => page.evaluate(() => document.documentElement.style.setProperty("font-size", "200%"))

// kept is everything in which a page could keep a value where others find it.
const kept = (page: Page) =>
  page.evaluate(() =>
    [
      document.documentElement.outerHTML,
      ...[...document.querySelectorAll("input")].map((i) => i.value),
      JSON.stringify([{ ...sessionStorage }, { ...localStorage }, history.state]),
      location.href,
      document.cookie,
    ].join("\n"),
  )

for (const width of widths) {
  test.describe(`${width} px`, () => {
    test("a saved webhook is nowhere in the page, also after a reload, and can be turned off", async ({ page, server }) => {
      const said = await openSettings(page, server, width)
      await page.getByLabel("URL webhook").fill(url)
      await page.getByLabel("Rahasia", { exact: true }).fill(secret)
      await page.getByRole("button", { name: "Simpan webhook" }).click()
      await expect(page.getByText("Webhook tersimpan.")).toBeVisible()
      for (const reload of [false, true]) {
        if (reload) await page.reload()
        await expect(page.getByText(/^Webhook menyala/)).toBeVisible()
        const text = await kept(page)
        expect(text).toContain("sentinel-session") // it does look into the storage
        expect(text).not.toContain("url-rahasia")
        expect(text).not.toContain(secret)
      }
      await noOverflow(page)
      await noSeriousViolations(page)

      await page.getByRole("button", { name: "Matikan webhook" }).press("Enter")
      await expect(page.getByRole("group", { name: "Matikan webhook?" })).toBeFocused()
      await noOverflow(page)
      await noSeriousViolations(page)
      await page.keyboard.press("Tab")
      await expect(page.getByRole("button", { name: "Ya, matikan" })).toBeFocused()
      await page.keyboard.press("Enter")
      await expect(page.getByText(/^Webhook mati\./)).toBeVisible()
      await expect(page.getByText(/^Webhook dimatikan\./)).toBeFocused()
      expect(said).toEqual([])
    })

    test("refused settings, with text at 200%", async ({ page, server }) => {
      await openSettings(page, server, width)
      const interval = page.getByLabel("Interval pembacaan (menit)")
      await interval.fill("1441")
      await interval.press("Enter")
      await page.getByRole("button", { name: "Simpan webhook" }).click()
      await expect(page.getByRole("alert").filter({ hasText: /./ })).toHaveCount(3)
      await expect(page.getByText(/^Versi program: \S+$/)).toBeVisible()
      await noSeriousViolations(page)
      await largeText(page)
      await noOverflow(page)
    })

    test("alerts are filtered, and reload and back keep the filter", async ({ page, server }) => {
      const said = await openAlerts(page, server, width)
      const all = await page.locator(".alert").count()
      await noOverflow(page)
      await noSeriousViolations(page)
      const main = page.getByRole("main")
      await main.getByRole("link", { name: "Kritis" }).press("Enter")
      await main.getByRole("link", { name: "Selesai" }).press("Enter")
      await expect(page.locator(".alert")).toHaveCount(1)
      await expect(page.locator(".alert")).toContainText("Suhu 87°C")
      await page.reload()
      await expect(page).toHaveURL(/#\/alerts\?severity=critical&state=resolved$/)
      await expect(page.locator(".alert")).toHaveCount(1)
      await page.goBack()
      await page.goBack()
      await expect(page.locator(".alert")).toHaveCount(all)
      await main.getByRole("link", { name: "Info" }).click()
      await main.getByRole("link", { name: "Terbuka" }).click()
      await expect(page.getByText("Tidak ada alert yang cocok dengan filter.")).toBeVisible()
      await noOverflow(page)
      await noSeriousViolations(page)
      expect(said).toEqual([])
    })

    test("alerts with text at 200%", async ({ page, server }) => {
      await openAlerts(page, server, width)
      await largeText(page)
      await noOverflow(page)
    })

    test("an alert is marked as seen from the keyboard, and stays so", async ({ page, server }) => {
      await openAlerts(page, server, width)
      const buttons = page.getByRole("button", { name: "Tandai sudah dilihat" })
      await expect(buttons.first()).toBeVisible()
      const before = await buttons.count()
      await buttons.first().press("Enter")
      await expect(buttons).toHaveCount(before - 1)
      await expect(page.locator(".alert:focus")).toContainText("Sudah dilihat")
      await page.reload()
      await expect(page.locator(".alert").first()).toBeVisible()
      await expect(buttons).toHaveCount(before - 1)
    })
  })
}

test("no alerts at all", async ({ page, emptyServer }) => {
  await open(page, emptyServer, 1280, "#/alerts", "Riwayat alert")
  await expect(page.getByText("Belum ada alert.")).toBeVisible()
  await noSeriousViolations(page)
})

test("a lost connection is visible on both pages", async ({ page, server }) => {
  await page.clock.install()
  await openAlerts(page, server, 480)
  await page.route("**/api/**", (route) => route.abort())
  const lost = page.getByText(/^Tidak terhubung ke service, data terakhir dari \d\d\.\d\d$/)
  await page.clock.runFor(61_000)
  await expect(lost).toBeVisible()
  await expect(page.locator(".alert").first()).toBeVisible()
  await page.evaluate(() => (location.hash = "#/settings"))
  await expect(page.getByRole("heading", { level: 1, name: "Pengaturan" })).toBeVisible()
  await expect(lost).toBeVisible()
  await noOverflow(page)
})

for (const [hash, title] of [
  ["#/", "Ringkasan"],
  ["#/temperature", "Suhu"],
  ["#/alerts", "Riwayat alert"],
  ["#/settings", "Pengaturan"],
] as const) {
  test(`the page takes the focus without a ring, its controls have one: ${title}`, async ({ page, server }) => {
    await open(page, server, 1280, hash === "#/" ? "#/settings" : "#/", hash === "#/" ? "Pengaturan" : "Ringkasan")
    await page.getByRole("navigation").getByRole("link", { name: title }).press("Enter")
    await expect(page.getByRole("heading", { level: 1, name: title })).toBeVisible()
    await expect(page.getByText(/^Memuat/)).toHaveCount(0)
    const main = page.getByRole("main")
    await expect(main).toBeFocused()
    await expect(main).toHaveCSS("outline-style", "none")

    const controls = await main.locator("a, button, input").count()
    expect(controls).toBeGreaterThan(2)
    for (let i = 0; i < controls; i++) {
      await page.keyboard.press("Tab")
      const ring = await page.evaluate(() => {
        const e = document.activeElement!
        const drawn = [getComputedStyle(e), getComputedStyle(e, "::after")] // a card has it on its link
        return [e.closest("main") !== null && e.matches("a, button, input"), drawn.some((s) => s.outlineStyle === "solid" && s.outlineWidth === "2px")]
      })
      expect(ring, `control ${i}`).toEqual([true, true])
    }
  })
}
