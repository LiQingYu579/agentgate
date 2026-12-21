import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { test } from 'node:test'
import vm from 'node:vm'
import ts from 'typescript'

const { outputText } = ts.transpileModule(await readFile(new URL('../src/tasks.ts', import.meta.url), 'utf8'), {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
})

// Exercise the task view with a controlled server snapshot and polling clock.
async function openTask() {
  const submission = { kind: 'submit', id: 1, revision: 'a'.repeat(40), created_at: 1 }
  const task = { id: 7, title: 'QA', lead: { name: 'main' }, reviewer: {}, can_relay: true,
    latest: submission, history: [submission] }
  let tick
  const calls = []
  const h = (tag, props = {}, ...children) => ({
    tag, children, value: '', isConnected: true, ...props,
    addEventListener() {}, querySelectorAll: () => [], append(child) { this.children.push(child) },
  })
  const modules = {
    './api': { api: { task: async () => task, feedbackDelivery: async (...args) => calls.push(args) } },
    './dom': { h, mount: (parent, ...children) => { parent.children = children } },
    './review-report': {},
    './task-diff': { submissionDiffView: () => ({ element: h('details'), setEditable() {}, hasPendingNote: () => false }) },
  }
  const exports = {}
  vm.runInNewContext(outputText, {
    exports, require: name => modules[name], document: { hidden: false }, HTMLElement: class {},
    setTimeout: fn => { tick = fn }, clearTimeout: () => { tick = null },
  })
  const root = exports.taskDetailView(7, p => p)
  const settle = () => new Promise(resolve => setImmediate(resolve))
  await settle()
  function nodes(el = root) {
    return el?.tag ? [el, ...el.children.filter(Boolean).flatMap(nodes)] : []
  }
  return {
    calls, nodes, button: name => nodes().find(n => n.tag === 'button' && n.children.includes(name)),
    async update(state, key, turn) {
      task.latest = { kind: 'changes_requested', id: 2, revision: submission.revision, created_at: 2,
        delivery: { state, receipt_key: key, turn } }
      task.history = [task.latest, submission]
      assert.ok(tick)
      tick()
      await settle()
    },
  }
}

test('a second device sees feedback, retries only a failure and checks an uncertain receipt without sending', async () => {
  const page = await openTask()
  assert.ok(page.button('评审通过'))
  await page.update('failed', 'first')
  assert.equal(page.button('评审通过'), undefined)
  await page.button('重试投递').onclick()
  await page.update('unknown', 'second')
  assert.equal(page.button('重试投递'), undefined)
  await page.button('核对原对话回执').onclick()
  assert.deepEqual(page.calls, [[7, 2, 'first', 'retry'], [7, 2, 'second', 'check']])
  await page.update('sent', 'second', 'abcdef123456')
  assert.equal(page.button('核对原对话回执'), undefined)
  assert.ok(page.nodes().some(n => n.children.some(c => typeof c === 'string' && c.includes('回合 abcdef12'))))
})

test('a remote review decision leaves an unsaved local note visible with a warning', async () => {
  const page = await openTask()
  const note = page.nodes().find(n => n.name === 'review_note')
  note.value = '未发送的意见'
  await page.update('pending', 'first')
  assert.ok(page.nodes().includes(note))
  assert.equal(note.value, '未发送的意见')
  assert.ok(page.nodes().some(n => !n.hidden && n.textContent?.includes('其他设备已更新任务')))
})
