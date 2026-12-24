import { expect, test } from "vitest"
import { alertsHref, parseRoute } from "./route"

test.each([
  ["#/alerts", null, null],
  ["#/alerts?", null, null],
  ["#/alerts?severity=critical", "critical", null],
  ["#/alerts?state=resolved&severity=info", "info", "resolved"],
  ["#/alerts?severity=fatal&state=open", null, "open"],
  ["#/alerts?severity=&state=OPEN", null, null],
  ["#/alerts?severity=toString&state=%E0%A4%A", null, null],
  ["#/alerts?severity=critical%26limit%3D1&limit=9&x=1", null, null],
])("filter of %s", (hash, severity, state) => {
  expect(parseRoute(hash)).toEqual({ page: "alerts", severity, state })
})

test("the address of a filter is read back", () => {
  for (const severity of [null, "info", "warning", "critical"] as const)
    for (const state of [null, "open", "acknowledged", "resolved"] as const)
      expect(parseRoute(alertsHref({ severity, state }))).toEqual({ page: "alerts", severity, state })
  expect(alertsHref({ severity: null, state: null })).toBe("#/alerts")
})
