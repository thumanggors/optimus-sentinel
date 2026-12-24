import type { Settings, Status } from "../api"
import { IntervalForm } from "../components/IntervalForm"
import { Section } from "../components/Section"
import { StateView } from "../components/StateView"
import { WebhookForm } from "../components/WebhookForm"
import { NA } from "../format"
import type { Poll } from "../poll"

export function SettingsPage({ settings, status }: { settings: Poll<Settings>; status: Poll<Status> }) {
  return (
    <>
      <div className="page-head">
        <h1>Pengaturan</h1>
      </div>
      <StateView poll={settings} loading="Memuat pengaturan.">
        {(data) => (
          <div className="settings">
            <Section title="Pembacaan drive" className="panel">
              <IntervalForm minutes={data.interval_minutes} readAt={settings.at!} onSaved={settings.reload} />
            </Section>
            <Section title="Webhook" className="panel">
              <WebhookForm webhook={data.webhook} readAt={settings.at!} onChanged={settings.reload} />
            </Section>
          </div>
        )}
      </StateView>
      <p className="version dim">Versi program: {versionText(status)}</p>
    </>
  )
}

function versionText({ data, error }: Poll<Status>): string {
  if (data === null) return error === null ? "sedang dimuat" : NA
  return error === null ? data.version : `${data.version} (data lama)`
}
