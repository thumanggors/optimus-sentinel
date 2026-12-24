import { type ReactNode, useId } from "react"

type Props = { title: ReactNode; className?: string; children: ReactNode }

export function Section({ title, className, children }: Props) {
  const id = useId()
  return (
    <section className={className} aria-labelledby={id}>
      <h2 id={id}>{title}</h2>
      {children}
    </section>
  )
}
