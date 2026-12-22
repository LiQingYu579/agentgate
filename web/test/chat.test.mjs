import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { test } from 'node:test'
import vm from 'node:vm'
import { webcrypto } from 'node:crypto'
import ts from 'typescript'

const { outputText } = ts.transpileModule(await readFile(new URL('../src/chat.ts', import.meta.url), 'utf8'), {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
})
const turn = id => ({ id, text: id, role: 'assistant' })
const page = id => ({ thread: 'thread-' + id, last: '1', reply: 'r', status: 'idle', messages: [turn('r')] })

function setup() {
  const exports = {}, calls = [], events = {}
  let approved = false
  const h = (tag, props = {}, ...children) => ({
    tag, children, style: {}, ...props, scrollTop: 0, scrollHeight: 500, clientHeight: 200,
    addEventListener(k, f) { this['on' + k] = f }, querySelector() {}, querySelectorAll: () => [],
  })
  const modules = {
    './dom': { h, mount: (el, ...children) => { el.children = children } },
    './api': { ApiError: class extends Error {}, api: {
      tasks: async () => [1, 2].map(id => ({ id, title: 'QA', lead: { name: 'lead' + id }, host_id: 3, chat: true })),
      chat: async id => ({ ...page(id), approved }),
      sendChat: (id, request) => new Promise((resolve, reject) => calls.push({ id, request, resolve, reject })),
    } },
  }
  vm.runInNewContext(outputText, {
    exports, require: name => modules[name], AbortController, crypto: webcrypto,
    document: { addEventListener() {}, removeEventListener() {} },
    window: { addEventListener(k, f) { events[k] = f }, innerHeight: 844, setTimeout() {}, clearTimeout() {} }, setTimeout() {}, clearTimeout() {},
  })
  async function open(id) {
    const view = exports.chatView(id, p => p)
    await new Promise(resolve => setImmediate(resolve))
    const [head, , log, , form] = view.root.children
    const [input, send] = form.children[2].children
    return { head, log, input, send, close: view.dispose, submit: () => form.onsubmit({ preventDefault() {} }),
      type(value) { input.value = value; input.oninput() } }
  }
  return { ...exports, calls, open, approve: async () => {
    approved = true
    events.online()
    await new Promise(resolve => setImmediate(resolve))
  } }
}

test('a new page keeps contiguous history and drops gaps or a different conversation', () => {
  const { mergeChat } = setup()
  const old = { ...page(1), messages: ['a', 'b', 'c'].map(turn), cursor: 'old' }
  const current = { ...page(1), messages: ['b', 'c', 'd'].map(turn), cursor: 'new' }
  const merged = mergeChat(old, current)
  assert.equal(merged.cursor, 'old')
  assert.equal(merged.messages.map(m => m.id).join(''), 'abcd')
  assert.equal(mergeChat(page(1), current), current)
  assert.equal(mergeChat({ ...old, thread: 'changed' }, current), current)
})

test('switching tasks during a send isolates drafts, scroll and late receipts', async () => {
  const { open, calls, clearChats } = setup()
  const a = await open(1)
  assert.equal(a.head.children[2].href, '#/term/3/lead1?task=1&role=lead&from=chat')
  a.type('message A')
  const pending = a.submit()
  await a.submit()
  assert.equal(calls.length, 1)
  assert.equal(calls[0].request.thread, 'thread-1')
  a.close()
  const b = await open(2)
  assert.equal(b.input.value, '')
  b.type('draft B')
  b.log.scrollTop = 32
  b.log.onscroll()
  calls[0].resolve({ turn: '2' })
  await pending
  assert.equal(b.input.value, 'draft B')
  b.close()
  const again = await open(1)
  assert.equal(again.input.value, '')
  again.close()
  const restored = await open(2)
  assert.equal(restored.input.value, 'draft B')
  assert.equal(restored.log.scrollTop, 32)
  restored.close()
  clearChats()
  assert.equal((await open(2)).input.value, '')
})

test('an ambiguous network error preserves the draft without resending', async () => {
  const { open, calls } = setup()
  const a = await open(1)
  a.type('keep')
  const pending = a.submit()
  calls[0].reject(new Error('offline'))
  await pending
  assert.equal(calls.length, 1)
  assert.equal(a.input.value, 'keep')
})

test('reconnect after desktop approval retains a read-only draft without posting', async () => {
  const { open, calls, approve } = setup()
  const chat = await open(1)
  chat.type('手机草稿')
  assert.equal(chat.send.disabled, false)
  await approve()
  assert.equal(chat.send.disabled, true)
  assert.equal(chat.input.readOnly, true)
  assert.equal(chat.input.value, '手机草稿')
  await chat.submit()
  assert.equal(calls.length, 0)
  chat.close()
})
