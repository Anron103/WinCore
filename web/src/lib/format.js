// format.js — small, pure display helpers shared by the read-only views.
// Kept framework-free so they can be unit-tested without a browser.

// Decode a base64 string to UTF-8 text, or return null if it isn't valid
// base64. Event payloads arrive base64-encoded because the Core models an
// event's Payload as Go []byte, which encoding/json marshals as base64 (see
// core/internal/eventbus/eventbus.go). atob() exists in browsers and in
// Node >= 16, so this works in both the app and the test runner.
export function base64ToUtf8(b64) {
  if (typeof b64 !== 'string' || b64 === '') return null
  // A quick shape check avoids atob throwing on obviously non-base64 input.
  if (!/^[A-Za-z0-9+\/]*={0,2}$/.test(b64) || b64.length % 4 !== 0) return null
  try {
    const binary = atob(b64)
    const bytes = Uint8Array.from(binary, (c) => c.charCodeAt(0))
    return new TextDecoder('utf-8', { fatal: false }).decode(bytes)
  } catch {
    return null
  }
}

// True if s is text safe to show inline. Allows tab/newline/carriage-return
// but rejects other C0 control bytes and U+FFFD (the replacement char, which
// signals a botched decode). Escapes are used instead of literal control
// characters so this source stays plain ASCII.
export function looksPrintable(s) {
  if (typeof s !== 'string') return false
  return !/[\x00-\x08\x0B\x0C\x0E-\x1F�]/.test(s)
}

// Turn an event's payload (a base64 string, or undefined when omitted) into
// something displayable. Returns { empty, decoded, text }:
//   empty=true   -> no payload on this event
//   decoded=true -> base64 decoded cleanly to printable text (show `text`)
//   decoded=false-> couldn't decode to text; `text` is the raw value as-is
export function formatEventPayload(payload) {
  if (payload === undefined || payload === null || payload === '') {
    return { empty: true, decoded: false, text: '' }
  }
  const text = base64ToUtf8(payload)
  if (text !== null && looksPrintable(text)) {
    return { empty: false, decoded: true, text }
  }
  return { empty: false, decoded: false, text: String(payload) }
}

// Format an RFC3339 timestamp for the event list. Returns a short label for
// display and the full ISO string for a hover title. Falls back gracefully
// on anything unparseable.
export function formatTimestamp(iso) {
  if (!iso) return { label: '', title: '' }
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return { label: String(iso), title: String(iso) }
  return { label: d.toLocaleTimeString(), title: d.toLocaleString() }
}

// Compact form of a long event id for dense rows.
export function shortId(id) {
  if (typeof id !== 'string' || id.length <= 10) return id || ''
  return `${id.slice(0, 8)}…`
}
