import { test } from 'node:test'
import assert from 'node:assert/strict'
import { createSSEParser } from '../src/api/client.js'

test('parses a single well-formed frame in the Core’s exact format', () => {
  const p = createSSEParser()
  const out = p.push('id: abc123\ndata: {"topic":"webhook.github","id":"abc123"}\n\n')
  assert.equal(out.length, 1)
  assert.equal(out[0].id, 'abc123')
  assert.deepEqual(out[0].event, { topic: 'webhook.github', id: 'abc123' })
})

test('reassembles a frame delivered across multiple chunks', () => {
  const p = createSSEParser()
  assert.deepEqual(p.push('id: 1\nda'), [])
  assert.deepEqual(p.push('ta: {"n":'), [])
  const out = p.push('1}\n\n')
  assert.equal(out.length, 1)
  assert.deepEqual(out[0].event, { n: 1 })
})

test('emits multiple frames arriving in one chunk', () => {
  const p = createSSEParser()
  const out = p.push('id: 1\ndata: {"n":1}\n\nid: 2\ndata: {"n":2}\n\n')
  assert.equal(out.length, 2)
  assert.deepEqual(out.map((f) => f.event.n), [1, 2])
})

test('ignores comment / keep-alive lines', () => {
  const p = createSSEParser()
  const out = p.push(': keep-alive\n\nid: 9\ndata: {"ok":true}\n\n')
  assert.equal(out.length, 1)
  assert.equal(out[0].id, '9')
})

test('tolerates CRLF line endings', () => {
  const p = createSSEParser()
  const out = p.push('id: 5\r\ndata: {"n":5}\r\n\r\n')
  assert.equal(out.length, 1)
  assert.deepEqual(out[0].event, { n: 5 })
})

test('keeps a partial trailing frame buffered until complete', () => {
  const p = createSSEParser()
  assert.deepEqual(p.push('id: 1\ndata: {"n":1}\n\nid: 2\ndata: {"n":2}'), [
    { id: '1', event: { n: 1 } },
  ])
  const out = p.push('\n\n')
  assert.deepEqual(out, [{ id: '2', event: { n: 2 } }])
})
