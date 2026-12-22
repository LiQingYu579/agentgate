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

const { outputText: archiveCode } = ts.transpileModule(await readFile(new URL('../src/task-archive.ts', import.meta.url), 'utf8'), {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
})

const { outputText: mergeCode } = ts.transpileModule(await readFile(new URL('../src/task-merge.ts', import.meta.url), 'utf8'), {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
})

// Exercise the task view with a controlled server snapshot and polling clock.
async function openTask(leadStatus, extra = {}, merge = {}) {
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
    querySelectorAll: () => [], append(...children) { this.children.push(...children) },
    scrollIntoView() {}, focus() {},
  })
  const modules = {
    './api': { api: { ...merge.api, task: async () => task, stopRework: async id => { calls.push(id); task.rework_stopped = true }, leadStatus, dispatchTask: async (...args) => calls.push(args),
      feedbackDelivery: async (...args) => calls.push(args),
      submissionDiff: async () => ({ base: 'b'.repeat(40), revision: submission.revision,
        files: [{path: 'guide.md', added: 1, deleted: 1}],
        patch: 'diff --git a/guide.md b/guide.md\n@@ -3 +3 @@\n-old\n+new\n' }) } },
    './dom': { h, mount: (parent, ...children) => { parent.children = children } },
    './review-report': {},
    './task-diff': {},
    './task-merge': {},
    './task-archive': {},
  }
  vm.runInNewContext(archiveCode, { exports: modules['./task-archive'], require: name => modules[name], window: { confirm: merge.confirm } })
  vm.runInNewContext(mergeCode, { exports: modules['./task-merge'], require: name => modules[name], window: { confirm: merge.confirm } })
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
    task, calls, nodes, settle, button: name => nodes().find(n => n.tag === 'button' && n.children.includes(name)),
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
  assert.ok(!page.nodes().includes(note))
  assert.equal(page.button('评审通过'), undefined)
  const draft = page.nodes().find(n => n['aria-label'] === '上一轮草稿（仅供复制）')
  assert.equal(draft.readOnly, true)
  assert.equal(draft.value, '未发送的意见')
  assert.equal(page.nodes().find(n => n.name === 'review_note').value, '')
  assert.equal(page.calls.length, 0)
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

test('只有本轮已批准的干净预演显示合并入口，取消不执行，连点只提交一次', async () => {
  const clean = { revision: 'a'.repeat(40), base: 'b'.repeat(40), head: 'b'.repeat(40), target: 'practice',
    moved: false, dirty: false, task_dirty: false, conflicts: [], proof: 'proof', expires: 123 }
  let accepted = false
  const calls = []
  async function view(changes, kind = 'approved') {
    const latest = { kind, revision: clean.revision, id: 2 }
    const page = await openTask(null, { latest, history: [latest], project: '例子', target: 'practice' }, {
      confirm: () => accepted,
      api: {
        mergePreview: async () => ({ ...clean, ...changes }),
        confirmMerge: async (id, event, p) => { calls.push([id, event, p.target, p.proof]) },
      },
    })
    await page.button('只读合并预演').onclick()
    return page.button('确认合并并复测')
  }
  assert.ok(!await view({}, 'submit'))
  for (const invalid of [{ dirty: true }, { task_dirty: true }, { moved: true }, { conflicts: ['a'] },
    { revision: 'old' }, { target: 'other' }, { proof: undefined }, { blocked: '缺少自测' }]) {
    assert.ok(!await view(invalid))
  }
  const submit = await view({})
  await submit.onclick()
  assert.deepEqual(calls, [])
  accepted = true
  await Promise.all([submit.onclick(), submit.onclick()])
  assert.deepEqual(calls, [[7, 2, 'practice', 'proof']])
})

test('回执区分合并待核对、复测失败与成功，已有回执不再提供合并按钮', async () => {
  for (const [state, label] of [['unknown','合并结果待核对'], ['failed','已合并 · 复测未通过'], ['passed','已合并 · 复测通过']]) {
    const latest = { kind: 'approved', revision: 'a'.repeat(40), id: 2 }
    const page = await openTask(null, { latest, history: [latest], project: '例子', target: 'practice',
      merge: { state, started_at: 100, commands: [{ command: 'git diff --check', exit_code: 1 }] } })
    assert.ok(page.nodes().some(n => n.children.includes(label)))
    assert.ok(!page.button('只读合并预演'))
    assert.ok(!page.button('确认合并并复测'))
  }
})

const approved = { kind: 'approved', id: 2, revision: 'a'.repeat(40), created_at: 2 }
const mergedTask = { latest: approved, history: [approved], merge: { state: 'passed', started_at: 1 },
  worktree: { ready: true, directory: '/tmp/task-7', branch: 'agentgate/task-7', base: 'b'.repeat(40) } }

test('only retested merges offer archive and archiving does not remove files', async () => {
  const failed = await openTask(null, { ...mergedTask, merge: { state: 'failed' } })
  assert.equal(failed.button('归档任务'), undefined)
  const calls = []
  const page = await openTask(null, mergedTask, { api: { archive: async (id, body) => calls.push([id, body]) } })
  assert.equal(page.button('检查能否清理'), undefined)
  await page.button('归档任务').onclick()
  assert.deepEqual(JSON.parse(JSON.stringify(calls)), [[7, { event: 2, revision: approved.revision, version: 0, archive: true }]])
})

test('cleanup requires inspection and explicit confirmation for the same archive', async () => {
  const calls = []
  let accept = false
  const archived = { ...mergedTask, archived_at: 3, archive_version: 1 }
  const page = await openTask(null, archived, { confirm: () => accept, api: {
    checkCleanup: async () => ({ ...archived.worktree, proof: 'once', expires: 123 }),
    cleanup: async (id, body) => calls.push([id, body]),
  } })
  assert.equal(page.button('确认清理工作目录'), undefined)
  await page.button('检查能否清理').onclick()
  const remove = page.button('确认清理工作目录')
  await remove.onclick()
  assert.equal(calls.length, 0)
  accept = true
  await Promise.all([remove.onclick(), remove.onclick()])
  assert.deepEqual(JSON.parse(JSON.stringify(calls)), [[7, { event: 2, revision: approved.revision, version: 1, proof: 'once', expires: 123, confirm: true }]])
  const cleaned = await openTask(null, { ...archived, cleaned_at: 4 })
  assert.ok(cleaned.button('取消归档'))
  assert.equal(cleaned.button('检查能否清理'), undefined)
})

test('manual refresh keeps both added comments and unfinished line drafts on their old revision', async () => {
  const p = await openTask()
  const section = p.nodes().find(n => n['data-commentable'])
  section.open = true
  section.ontoggle()
  await p.settle()
  const buttons = p.nodes().filter(n => n.class === 'diff-line-button')
  const input = p.nodes().find(n => n.class === 'diff-comment-editor').children[1]
  buttons[0].onclick()
  input.value = '已加入'
  p.button('加入评审意见').onclick()
  buttons[1].onclick()
  input.value = '还在写'
  const latest = { ...p.task.latest, id: 3, revision: 'c'.repeat(40) }
  p.task.history.unshift(latest)
  p.task.latest = latest
  p.button('刷新').onclick()
  await p.settle()
  const draft = p.nodes().find(n => n.readOnly)
  assert.match(draft.value, /guide.md:3（对比起点 b{12}）\n已加入/)
  assert.match(draft.value, /guide.md:3（交付版 a{12}）\n还在写/)
  assert.equal(p.nodes().find(n => n.class === 'task-history review-drafts').children.length, 0)
  assert.equal(p.calls.length, 0)
})

test('dispatch text survives refresh and is isolated when the other device dispatches', async () => {
  const p = await openTask(async () => ({ state: 'ready', thread: 'one' }))
  const note = () => p.nodes().find(n => n.tag === 'textarea' && n.required)
  note().value = '先检查文件'
  note().oninput()
  p.task.title = '更新'
  p.button('刷新').onclick()
  await p.settle()
  assert.equal(note().value, '先检查文件')
  p.task.can_dispatch = false
  p.button('刷新').onclick()
  await p.settle()
  assert.equal(p.button('交给主做'), undefined)
  assert.equal(p.nodes().find(n => n.readOnly).value, '先检查文件')
  assert.equal(p.calls.length, 0)
})
