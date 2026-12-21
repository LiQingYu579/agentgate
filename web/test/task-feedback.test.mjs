import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { test } from 'node:test'
import vm from 'node:vm'
import ts from 'typescript'

const { outputText } = ts.transpileModule(await readFile(new URL('../src/tasks.ts', import.meta.url), 'utf8'), {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
})

const { outputText: diffCode } = ts.transpileModule(await readFile(new URL('../src/task-diff.ts', import.meta.url), 'utf8'), {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
})

// Exercise the task view with a controlled server snapshot and polling clock.
async function openTask(leadStatus, extra = {}) {
  const submission = { kind: 'submit', id: 1, revision: 'a'.repeat(40), created_at: 1 }
  const task = { id: 7, title: 'QA', lead: { name: 'main' }, reviewer: {}, can_relay: true,
    latest: submission, history: [submission], ...extra }
  let tick
  if (leadStatus) Object.assign(task, { latest: undefined, history: [], can_dispatch: true, host_id: 1 })
  const calls = []
  const h = (tag, props = {}, ...children) => ({
    tag, children, value: '', isConnected: true, ...props,
    addEventListener(event, fn) { this['on' + event] = fn },
    toggleAttribute(name, value) { this[name] = value },
    querySelector(selector) { return nodes(this).find(n => '.' + n.class === selector) },
    querySelectorAll: () => [], append(child) { this.children.push(child) },
    scrollIntoView() {}, focus() {},
  })
  const modules = {
    './api': { api: { task: async () => task, stopRework: async id => { calls.push(id); task.rework_stopped = true }, leadStatus, dispatchTask: async (...args) => calls.push(args),
      feedbackDelivery: async (...args) => calls.push(args),
      submissionDiff: async () => ({ base: 'b'.repeat(40), revision: submission.revision,
        files: [{path: 'guide.md', added: 1, deleted: 1}],
        patch: 'diff --git a/guide.md b/guide.md\n@@ -3 +3 @@\n-old\n+new\n' }) } },
    './dom': { h, mount: (parent, ...children) => { parent.children = children } },
    './review-report': {},
    './task-diff': {},
  }
  vm.runInNewContext(diffCode, { exports: modules['./task-diff'], require: name => modules[name] })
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
    calls, nodes, settle, button: name => nodes().find(n => n.tag === 'button' && n.children.includes(name)),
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

test('preflight preserves the requirement and pins dispatch to the checked thread', async () => {
  let state = 'shell'
  const page = await openTask(async () => ({ state, thread: 'thread-123', detail: state }))
  const submit = page.button('交给主做')
  assert.equal(submit.disabled, true)
  const note = page.nodes().find(n => n.tag === 'textarea' && n.required)
  note.value = '手机草稿'
  state = 'ready'
  page.button('重新检查').onclick()
  await page.settle()
  assert.equal(note.value, '手机草稿')
  assert.equal(submit.disabled, false)
  await page.nodes().find(n => n['aria-label'] === '主做派工').onsubmit({ preventDefault() {} })
  assert.deepEqual(page.calls, [[7, '手机草稿', 'thread-123']])
})

test('line review opens from the diff and keeps original and submitted lines separate', async () => {
  const page = await openTask()
  const find = cls => page.nodes().find(n => n.class === cls)
  const section = page.nodes().find(n => n['data-commentable'])
  assert.ok(find('diff-comment-entry'))
  section.open = true
  section.ontoggle()
  await page.settle()
  const buttons = page.nodes().filter(n => n.class === 'diff-line-button')
  assert.equal(buttons.length, 2)
  assert.ok(buttons.every(b => b.children.some(c => c.class === 'diff-plus')))
  for (const [i, label] of ['对比起点 bbbbbbbbbbbb', '交付版 aaaaaaaaaaaa'].entries()) {
    buttons[i].onclick()
    const editor = find('diff-comment-editor')
    assert.equal(editor.hidden, false)
    assert.equal(editor.children[0].textContent, `guide.md:3（${label}）`)
    editor.children[1].value = '修改本行'
    page.button('加入评审意见').onclick()
    assert.equal(editor.hidden, true)
    assert.match(find('hint diff-comment-status').textContent, /尚未发送/)
    assert.equal(find('task-history review-drafts').children.length, i + 1)
  }
})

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

test('复审只给建议，可停止后续轮次，已达上限时转人工处理', async () => {
  for (const [verdict, label] of [['pass', '评审建议通过 · 等你确认'], ['unverified', '未验证 · 请人工复核'], ['changes', '评审建议修改 · 等你处理']]) {
    const latest = { kind: 'submit', id: 1, revision: 'a'.repeat(40), review: { state: 'completed', verdict, reason: 'QA' } }
    const ui = await openTask(null, { latest, history: [latest], rework_limit: 1, rework_used: verdict === 'changes' ? 1 : 0 })
    assert.ok(ui.nodes().some(n => n.children.includes(label)))
    assert.ok(ui.button('评审通过'))
    const stop = ui.button('关闭后续自动返工')
    if (verdict === 'changes') {
      assert.ok(!stop)
      assert.ok(ui.nodes().some(n => n.children.includes('已达上限，不再自动发回')))
    } else {
      await stop.onclick()
      assert.deepEqual(ui.calls, [7])
      assert.ok(!ui.button('关闭后续自动返工'))
    }
  }
})
