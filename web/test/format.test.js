import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  base64ToUtf8,
  looksPrintable,
  formatEventPayload,
  formatTimestamp,
  shortId,
} from '../src/lib/format.js'

test('base64ToUtf8 decodes valid base64 to text', () => {
  assert.equal(base64ToUtf8('e30='), '{}') // {}
  assert.equal(base64ToUtf8('aGVsbG8='), 'hello')
})

test('base64ToUtf8 returns null for non-base64 input', () => {
  assert.equal(base64ToUtf8('not base64!!'), null)
  assert.equal(base64ToUtf8(''), null)
  assert.equal(base64ToUtf8(undefined), null)
})

test('formatEventPayload decodes a printable JSON payload', () => {
  // base64 of {"action":"push"}
  const b64 = Buffer.from('{"action":"push"}').toString('base64')
  const out = formatEventPayload(b64)
  assert.equal(out.empty, false)
  assert.equal(out.decoded, true)
  assert.equal(out.text, '{"action":"push"}')
})

test('formatEventPayload marks an absent payload empty', () => {
  assert.deepEqual(formatEventPayload(undefined), { empty: true, decoded: false, text: '' })
  assert.deepEqual(formatEventPayload(''), { empty: true, decoded: false, text: '' })
})

test('formatEventPayload falls back to raw for non-printable bytes', () => {
  // base64 of bytes 0x00 0x01 0x02 0x7f — not printable text
  const b64 = Buffer.from([0, 1, 2, 0x7f]).toString('base64')
  const out = formatEventPayload(b64)
  assert.equal(out.decoded, false)
  assert.equal(out.text, b64)
})

test('looksPrintable rejects control bytes but allows whitespace', () => {
  assert.equal(looksPrintable('hello world\n\t'), true)
  const withNul = 'bad' + String.fromCharCode(0) + 'null'
  assert.equal(looksPrintable(withNul), false)
})

test('formatTimestamp returns a label and falls back gracefully', () => {
  const ok = formatTimestamp('2026-07-24T12:00:00Z')
  assert.equal(typeof ok.label, 'string')
  assert.ok(ok.label.length > 0)
  const bad = formatTimestamp('not-a-date')
  assert.equal(bad.label, 'not-a-date')
})

test('shortId truncates long ids only', () => {
  assert.equal(shortId('short'), 'short')
  assert.equal(shortId('0123456789abcdef'), '01234567…')
})
