import { expect, test } from "vitest"
import { parseRating, ratingText } from "./rating"

test.each([
  ["300", 300_000_000_000_000],
  [" 300 ", 300_000_000_000_000],
  ["0,1", 100_000_000_000],
  ["0,3", 300_000_000_000],
  ["1,1", 1_100_000_000_000],
  ["4,35", 4_350_000_000_000],
  ["1.200", 1_200_000_000_000_000],
  ["1.200,5", 1_200_500_000_000_000],
  ["0,000000000001", 1],
  ["9007,199254740990", 9_007_199_254_740_990],
  ["150,0000000000000", 150_000_000_000_000],
  ["", null],
  ["  ", null],
])("%j is %s bytes", (text, bytes) => expect(parseRating(text)).toEqual({ bytes }))

test.each(["0", "0,0", "abc", "-5", "300.5", "0.3", "1.20", "1e3", "3,", ",5", "300 TB", "0,0000000000001", "9007,199254740991", "99999999999999999999", "Infinity"])(
  "%j is refused",
  (text) => expect(parseRating(text)).toHaveProperty("error"),
)

test.each([
  [300e12, "300"],
  [1_200_500_000_000_000, "1200,5"],
  [1, "0,000000000001"],
  [null, ""],
])("%s bytes are written as %j, which gives them again", (bytes, text) => {
  expect(ratingText(bytes)).toBe(text)
  expect(parseRating(text)).toEqual({ bytes })
})
