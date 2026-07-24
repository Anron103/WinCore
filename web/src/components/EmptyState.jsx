// EmptyState — the shared "nothing here yet" placeholder used by the module
// rail, the event stream, and the secrets panel so every empty region of the
// dashboard reads the same way.
export default function EmptyState({ title, hint, error = false }) {
  return (
    <div className={`empty-state${error ? ' empty-state--error' : ''}`}>
      <div className="empty-state__title">{title}</div>
      {hint ? <div className="empty-state__hint">{hint}</div> : null}
    </div>
  )
}
