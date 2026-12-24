import { type FormEvent, type KeyboardEvent, useEffect, useId, useRef, useState } from "react"
import { type ApiError, call, type Settings } from "../api"
import { serverVerified } from "../session"
import { secretProblem, urlProblem } from "../webhook"
import { savingFailure } from "./StateView"
import { StatusIcon } from "./Status"

type Props = { webhook: Settings["webhook"]; onChanged(): void }

const unverified =
  "Keaslian service tidak bisa dipastikan, jadi URL dan rahasia tidak dikirim. Pastikan service Optimus Sentinel berjalan, lalu simpan lagi."

export function WebhookForm({ webhook, onChanged }: Props) {
  const id = useId()
  // URL and secret stay in the fields and never get into the state of React. The
  // fields have no name, so that no form can put them into an address.
  const url = useRef<HTMLInputElement>(null)
  const secret = useRef<HTMLInputElement>(null)
  const [visible, setVisible] = useState(false)
  const [busy, setBusy] = useState<"save" | "off" | null>(null)
  const [problems, setProblems] = useState<{ url: string | null; secret: string | null }>({ url: null, secret: null })
  const [failure, setFailure] = useState<string | null>(null)
  const [done, setDone] = useState<string | null>(null)

  useEffect(() => {
    const fields = [url.current!, secret.current!]
    const clear = () => fields.forEach((f) => (f.value = ""))
    addEventListener("pagehide", clear) // the browser may keep the page for going back
    return () => {
      removeEventListener("pagehide", clear)
      clear()
    }
  }, [])

  // change sends a change of the webhook and tells how it went.
  const change = async (kind: "save" | "off", send: () => Promise<string | null>, success: string) => {
    setBusy(kind)
    setDone(null)
    setFailure(null)
    let failed: string | null
    try {
      failed = await send()
      if (failed === null) onChanged()
    } catch (e) {
      failed = savingFailure(e as ApiError)
      if ((e as ApiError).status === 0) onChanged() // it may have been
    }
    setFailure(failed)
    setDone(failed === null ? success : null)
    setBusy(null)
    return failed === null
  }

  const save = async (event: FormEvent) => {
    event.preventDefault()
    if (busy) return
    const values = { webhook_url: url.current!.value.trim(), webhook_secret: secret.current!.value }
    const found = { url: urlProblem(values.webhook_url), secret: secretProblem(values.webhook_secret) }
    setProblems(found)
    if (found.url !== null || found.secret !== null) {
      setDone(null)
      setFailure(null)
      return (found.url !== null ? url : secret).current!.focus()
    }
    const send = async () => {
      if (!(await serverVerified())) return unverified
      await call("PUT", "/api/settings", values)
      for (const field of [url, secret]) if (field.current) field.current.value = ""
      setVisible(false)
      return null
    }
    await change("save", send, "Webhook tersimpan.")
  }

  const [asking, setAsking] = useState(false)
  const question = useRef<HTMLDivElement>(null)
  const opener = useRef<HTMLButtonElement>(null)
  const result = useRef<HTMLParagraphElement>(null)
  const focusNext = useRef<typeof opener | typeof result | null>(null)
  useEffect(() => {
    if (asking) question.current?.focus()
    else focusNext.current?.current?.focus()
    focusNext.current = null
  }, [asking])
  const cancel = () => {
    if (busy) return
    setFailure(null)
    focusNext.current = opener
    setAsking(false)
  }
  const turnOff = async () => {
    if (busy) return
    const send = async () => {
      await call("PUT", "/api/settings", { webhook_url: "" })
      return null
    }
    if (!(await change("off", send, "Webhook dimatikan. URL dan rahasia yang tersimpan sudah dihapus."))) return
    focusNext.current = result
    setAsking(false)
  }

  return (
    <>
      <State webhook={webhook} />
      <form className="form webhook" onSubmit={save} noValidate>
        <h3>{webhook.configured ? "Ganti webhook" : "Atur webhook"}</h3>
        {webhook.configured && <p>URL dan rahasia yang tersimpan tidak bisa ditampilkan. Untuk menggantinya, isi keduanya lagi.</p>}

        <label htmlFor={`${id}-url`}>URL webhook</label>
        <input
          ref={url}
          id={`${id}-url`}
          type="text"
          inputMode="url"
          autoComplete="off"
          autoCapitalize="none"
          spellCheck={false}
          readOnly={busy !== null}
          aria-invalid={problems.url !== null}
          aria-describedby={`${id}-url-hint ${id}-url-error`}
        />
        <p id={`${id}-url-error`} className="field-error" role="alert">
          {problems.url}
        </p>
        <p id={`${id}-url-hint`} className="dim">
          Harus diawali https://, kecuali untuk localhost dan 127.0.0.1.
        </p>

        <label htmlFor={`${id}-secret`}>Rahasia</label>
        <div className="field">
          <input
            ref={secret}
            id={`${id}-secret`}
            type={visible ? "text" : "password"}
            autoComplete="off"
            autoCapitalize="none"
            spellCheck={false}
            readOnly={busy !== null}
            aria-invalid={problems.secret !== null}
            aria-describedby={`${id}-secret-hint ${id}-secret-error`}
          />
          <button type="button" onClick={() => setVisible(!visible)}>
            {visible ? "Sembunyikan rahasia" : "Tampilkan rahasia"}
          </button>
        </div>
        <p id={`${id}-secret-error`} className="field-error" role="alert">
          {problems.secret}
        </p>
        <p id={`${id}-secret-hint`} className="dim">
          16 sampai 512 byte. Penerima memakainya untuk memeriksa tanda tangan tiap kiriman, jadi simpan salinannya di tempat lain.
        </p>

        <div className="notice">
          <p>Isi alert serta ID, model, dan nomor seri drive akan dikirim ke alamat ini.</p>
          <p>Alert peringatan dan kritis yang masih terbuka dan belum pernah terkirim ikut dikirim, paling lambat setelah pembacaan drive berikutnya.</p>
        </div>
        <div className="field">
          <button type="submit" aria-disabled={busy !== null}>
            Simpan webhook
          </button>
          {webhook.configured && !asking && (
            <button ref={opener} type="button" onClick={() => setAsking(true)}>
              Matikan webhook
            </button>
          )}
        </div>
      </form>
      {webhook.configured && asking && (
        <div
          ref={question}
          className="question"
          role="group"
          aria-labelledby={`${id}-question`}
          aria-describedby={`${id}-loss`}
          tabIndex={-1}
          onKeyDown={(e: KeyboardEvent) => e.key === "Escape" && cancel()}
        >
          <h3 id={`${id}-question`}>Matikan webhook?</h3>
          <p id={`${id}-loss`}>
            Alert tidak lagi dikirim ke alamat itu. URL dan rahasia yang tersimpan dihapus dan tidak bisa dikembalikan dari sini, jadi keduanya harus
            diisi ulang untuk menyalakannya lagi.
          </p>
          <div className="field">
            <button type="button" aria-disabled={busy !== null} onClick={turnOff}>
              Ya, matikan
            </button>
            <button type="button" aria-disabled={busy !== null} onClick={cancel}>
              Batal
            </button>
          </div>
        </div>
      )}
      <p className="field-error" role="alert">
        {failure}
      </p>
      <p ref={result} className="said" role="status" tabIndex={-1}>
        {busy === null ? done : busy === "save" ? "Menyimpan webhook." : "Mematikan webhook."}
      </p>
    </>
  )
}

function State({ webhook }: Pick<Props, "webhook">) {
  if (!webhook.configured) return <p>Webhook mati. Alert hanya tercatat di komputer ini.</p>
  if (webhook.error === null) return <p>Webhook menyala. Alert baru dikirim ke alamat yang tersimpan.</p>
  return (
    <p className="status">
      <StatusIcon status="attention" />
      <span>{webhook.error[0]?.toUpperCase() + webhook.error.slice(1).replace(/\.$/, "")}.</span>
    </p>
  )
}
