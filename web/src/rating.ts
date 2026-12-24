// A TBW rating is written in decimal TB and sent in bytes. The digits are moved
// instead of multiplied, so that no rounding error can occur.
const places = 12 // of a TB in bytes

const invalid = "Isi angka di atas 0, misalnya 300 atau 1,5. Pakai koma untuk desimal."

export function parseRating(text: string): { bytes: number | null } | { error: string } {
  text = text.trim()
  if (text === "") return { bytes: null }
  // Points only between groups of thousands: "300.5" could be meant either way.
  const match = /^(\d+|\d{1,3}(?:\.\d{3})+)(?:,(\d+))?$/.exec(text)
  if (match === null) return { error: invalid }
  const fraction = (match[2] ?? "").replace(/0+$/, "")
  if (fraction.length > places) return { error: `Paling banyak ${places} angka di belakang koma.` }
  const bytes = BigInt(match[1]!.replaceAll(".", "") + fraction.padEnd(places, "0"))
  if (bytes === 0n) return { error: invalid }
  if (bytes >= BigInt(Number.MAX_SAFE_INTEGER)) return { error: "Rating harus di bawah 9.007 TB." }
  return { bytes: Number(bytes) }
}

// ratingText is the reverse of parseRating.
export function ratingText(bytes: number | null): string {
  if (bytes === null) return ""
  const digits = String(bytes).padStart(places + 1, "0")
  const fraction = digits.slice(-places).replace(/0+$/, "")
  return digits.slice(0, -places) + (fraction && `,${fraction}`)
}
