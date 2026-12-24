import { readFileSync } from "node:fs"
import { expect, test } from "vitest"

const css = readFileSync("src/theme.css", "utf8").replace(/\/\*[\s\S]*?\*\//g, "")
const root = /:root\s*\{([^}]*)\}/.exec(css)![1]!
const rules = css.replace(/:root\s*\{[^}]*\}/, "")
const tokens = new Map([...root.matchAll(/(--[\w-]+):\s*(#[0-9a-f]{6})\s*;/gi)].map((m) => [m[1]!, m[2]!]))

function luminance(hex: string): number {
  const [r, g, b] = [1, 3, 5].map((i) => {
    const c = parseInt(hex.slice(i, i + 2), 16) / 255
    return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4
  })
  return 0.2126 * r! + 0.7152 * g! + 0.0722 * b!
}

function contrast(a: string, b: string): number {
  const [low, high] = [luminance(tokens.get(a)!), luminance(tokens.get(b)!)].sort((x, y) => x - y)
  return (high! + 0.05) / (low! + 0.05)
}

// used lists the tokens that the rules use in one of these properties.
function used(properties: string): string[] {
  const found = [...rules.matchAll(new RegExp(`(?<![\\w-])(?:${properties}):([^;}]*)`, "g"))]
  return [...new Set(found.flatMap((m) => [...m[1]!.matchAll(/--[\w-]+/g)].map((t) => t[0])))].filter((t) => tokens.has(t))
}

const surfaces = used("background|background-color")
const onSurfaces = (foreground: string[]) => foreground.flatMap((f) => surfaces.map((s) => [f, s] as const))

test("colours are only defined as tokens", () => {
  expect(rules).not.toMatch(/#[0-9a-f]{3,8}\b|\b(rgb|hsl|oklch|color-mix)a?\(/i)
  expect(rules).not.toMatch(/(?<![\w-])opacity:/) // would lower the contrast unnoticed
  expect(surfaces.length).toBeGreaterThanOrEqual(4)
  expect(used("color").length).toBeGreaterThanOrEqual(4)
})

// Every text colour on every surface, so that a new combination needs no new test.
test.each(onSurfaces(used("color")))("text %s on %s", (text, surface) =>
  expect(contrast(text, surface)).toBeGreaterThanOrEqual(4.5),
)

// --line only separates, nothing is told by it alone. --bg is the sign inside the
// red shape of the critical status.
test.each(onSurfaces(used("stroke|fill|outline|border|border-color").filter((t) => t !== "--line" && t !== "--bg")))(
  "mark %s on %s",
  (mark, surface) => expect(contrast(mark, surface)).toBeGreaterThanOrEqual(3),
)

test("sign inside the critical status", () => expect(contrast("--bg", "--red")).toBeGreaterThanOrEqual(3))

test.each(["--green", "--text", "--red", "--dim"])("gauge %s on its track", (arc) =>
  expect(contrast(arc, "--line")).toBeGreaterThanOrEqual(3),
)
