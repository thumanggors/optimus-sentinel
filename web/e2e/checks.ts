import type { Page } from "@playwright/test"
import { readFileSync } from "node:fs"
import { createRequire } from "node:module"
import type { AxeResults } from "axe-core"
import { expect } from "./server"

const axe = readFileSync(createRequire(import.meta.url).resolve("axe-core/axe.min.js"), "utf8")

export const widths = [1280, 480]

export async function noOverflow(page: Page) {
  const cut = await page.evaluate(() => {
    const root = document.documentElement
    const found = [...document.querySelectorAll<HTMLElement>("body *")].filter((e) => {
      const box = e.getBoundingClientRect()
      const clips = getComputedStyle(e).overflowX !== "visible" && e.scrollWidth > e.clientWidth + 1
      return clips || box.right > root.clientWidth + 1 || box.left < -1
    })
    return [root.scrollWidth - root.clientWidth, ...found.map((e) => e.outerHTML.slice(0, 120))]
  })
  expect(cut).toEqual([0])
}

export async function noSeriousViolations(page: Page) {
  await page.evaluate(axe) // a script element would be blocked by the CSP
  const { violations } = await page.evaluate(
    () => (window as unknown as { axe: { run(): Promise<AxeResults> } }).axe.run(),
  )
  expect(
    violations
      .filter((v) => v.impact === "serious" || v.impact === "critical")
      .map((v) => [v.id, v.nodes.map((n) => n.html)]),
  ).toEqual([])
}
