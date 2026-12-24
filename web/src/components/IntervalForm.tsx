import { type FormEvent, useEffect, useId, useRef, useState } from "react"
import { type ApiError, call } from "../api"
import { savingFailure } from "./StateView"

export function IntervalForm({ minutes, onSaved }: { minutes: number; onSaved(): void }) {
  const id = useId()
  const field = useRef<HTMLInputElement>(null)
  const [text, setText] = useState<string | null>(null) // null = as stored
  const [saving, setSaving] = useState(false)
  const [invalid, setInvalid] = useState(false)
  const [failure, setFailure] = useState<string | null>(null)
  const [saved, setSaved] = useState<string | null>(null)

  // Once the text is what is stored, it follows the service again.
  useEffect(() => {
    if (text === String(minutes)) setText(null)
  }, [text, minutes])

  const save = async (event: FormEvent) => {
    event.preventDefault()
    if (saving) return
    const typed = (text ?? String(minutes)).trim()
    const value = Number(typed)
    const valid = /^\d+$/.test(typed) && value >= 1 && value <= 1440
    setSaved(null)
    setFailure(null)
    setInvalid(!valid)
    if (!valid) return field.current!.focus()
    setSaving(true)
    try {
      await call("PUT", "/api/settings", { interval_minutes: value })
      setText((now) => (now === text ? String(value) : now)) // unless edited meanwhile
      setSaved(`Tersimpan. Drive dibaca setiap ${value} menit.`)
      onSaved()
    } catch (e) {
      setFailure(savingFailure(e as ApiError))
      if ((e as ApiError).status === 0) onSaved() // it may have been
    }
    setSaving(false)
  }

  return (
    <form className="form" onSubmit={save} noValidate>
      <label htmlFor={id}>Interval pembacaan (menit)</label>
      <div className="field">
        <input
          ref={field}
          id={id}
          type="text"
          inputMode="numeric"
          autoComplete="off"
          value={text ?? String(minutes)}
          onChange={(e) => {
            setText(e.target.value)
            setSaved(null)
          }}
          aria-invalid={invalid}
          aria-describedby={`${id}-hint ${id}-error`}
        />
        <button type="submit" aria-disabled={saving}>
          Simpan interval
        </button>
        <p id={`${id}-error`} className="field-error" role="alert">
          {invalid ? "Isi bilangan bulat dari 1 sampai 1440, tanpa titik atau koma." : failure}
        </p>
      </div>
      <p role="status">{saving ? "Menyimpan interval." : saved}</p>
      <p id={`${id}-hint`} className="dim">
        Dari 1 sampai 1440 menit (24 jam). Perubahan berlaku langsung.
      </p>
    </form>
  )
}
