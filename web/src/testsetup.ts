import { vi } from "vitest"

// jsdom draws nothing and has no sizes. The charts themselves are tested in the
// browser; here it counts what they are given.
export type Drawn = { options: import("uplot").Options; data: import("uplot").AlignedData }
export const drawn: Drawn[] = []

vi.mock("uplot", () => ({
  default: class {
    static paths = { bars: () => () => null }
    static pxRatio = 1
    #mine: Drawn
    constructor(options: Drawn["options"], data: Drawn["data"]) {
      drawn.push((this.#mine = { options, data }))
    }
    setSize() {}
    destroy() {
      drawn.splice(drawn.indexOf(this.#mine), 1)
    }
  },
}))

// Not with vi.stubGlobal, which tests undo.
globalThis.ResizeObserver = class {
  #changed: ResizeObserverCallback
  constructor(changed: ResizeObserverCallback) {
    this.#changed = changed
  }
  observe() {
    this.#changed([], this)
  }
  unobserve() {}
  disconnect() {}
}
