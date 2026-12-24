import { type FormEvent, useId, useState } from "react"
import { type ApiError, call } from "../api"
import { bytes as bytesText } from "../format"
import { parseRating, ratingText } from "../rating"
import { drivePath } from "../route"

type Props = { id: string; rating: number | null; onSaved(): void }

export function RatingForm({ id, rating, onSaved }: Props) {
  const field = useId()
  const [text, setText] = useState<string | null>(null) // null = not edited
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [saved, setSaved] = useState<string | null>(null)

  const save = async (event: FormEvent) => {
    event.preventDefault()
    if (saving) return
    setSaved(null)
    const parsed = parseRating(text ?? ratingText(rating))
    if ("error" in parsed) return setError(parsed.error)
    setError(null)
    setSaving(true)
    try {
      await call("PUT", `${drivePath(id)}/rating`, { rating_tbw_bytes: parsed.bytes })
      setText((now) => (now === text ? ratingText(parsed.bytes) : now)) // unless edited meanwhile
      setSaved(`${parsed.bytes === null ? "Rating dikosongkan" : `Tersimpan: ${bytesText(parsed.bytes)}`}. Berlaku mulai penilaian berikutnya.`)
      onSaved()
    } catch (e) {
      setError((e as ApiError).message)
    }
    setSaving(false)
  }

  return (
    <form className="rating" onSubmit={save} noValidate>
      <label htmlFor={field}>Rating TBW (TB)</label>
      <div className="rating-field">
        <input
          id={field}
          type="text"
          inputMode="decimal"
          autoComplete="off"
          value={text ?? ratingText(rating)}
          onChange={(e) => {
            setText(e.target.value)
            setSaved(null)
          }}
          aria-invalid={error !== null}
          aria-describedby={`${field}-hint ${field}-error`}
        />
        <button type="submit" aria-disabled={saving}>
          Simpan rating
        </button>
        <p id={`${field}-error`} className="field-error" role="alert">
          {error}
        </p>
      </div>
      <p role="status">{saving ? "Menyimpan rating." : saved}</p>
      <p id={`${field}-hint`} className="dim">
        Batas data tertulis dari pembuat SSD, biasanya ada di lembar spesifikasi. Kosongkan bila tidak diketahui.
      </p>
    </form>
  )
}
