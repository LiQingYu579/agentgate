import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { test } from 'node:test'
import vm from 'node:vm'
import ts from 'typescript'

// Execute the real entry point; replace only browser/UI and API boundaries.
const source = await readFile(new URL('../src/main.ts', import.meta.url), 'utf8')
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
})

async function browser(initialHash, expireOnHosts = false) {
  let hash = initialHash
  let authenticated = expireOnHosts
  let listener
  let loginForm
  let terminal
  let taskID
  let workerMessage
  let wakes = 0
  const node = (tag, props = {}, ...children) => ({
    tag, ...props, children, value: props.value ?? '',
    append() {}, addEventListener() {}, focus() {},
  })
  const app = node('main')
  function mount(parent, ...children) {
    parent.children = children
    if (parent === app) loginForm = children.find((child) => child?.tag === 'form' && child.onsubmit)
  }
  class ApiError extends Error {
    constructor(status) { super('expired'); this.status = status }
  }
  const user = { id: 1, username: 'test' }
  const api = {
    status: async () => ({ setup_needed: false, user: authenticated ? user : null }),
    hosts: async () => {
      if (expireOnHosts) {
        expireOnHosts = false
        authenticated = false
        throw new ApiError(401)
      }
      return [{ id: 3, name: 'test host' }]
    },
    login: async () => { authenticated = true; return { user } },
  }
  const modules = {
    './style.css': {},
    './workspace.css': {},
    './start': { startView: () => node('workspace'), clearStartDrafts() {} },
    './workspace': { attachWorkspace: () => () => {}, clearTabs() {} },
    './chat': { clearChats() {}, chatView: id => { taskID = id; return { root: node('chat'), dispose() {} } } },
    './api': { api, ApiError },
    './dom': { h: node, mount, timeAgo() {} },
    './terminal': { terminalView: (id, name, session, back, task) => {
      terminal = { id, session }
      if (task) terminal.task = task
      return { root: node('terminal'), dispose() {}, wake() { wakes++ } }
    } },
    './tasks': { taskDetailView: (id) => { taskID = id; return node('task') } },
    './composer': { clearComposerDrafts() {} },
    './attention': { attentionView: () => ({ root: node('div'), render() {}, dispose() {} }) },
    './push': { pushSettings: () => ({ section: node('div'), dispose() {} }) },
  }
  const location = {
    get hash() { return hash },
    set hash(value) {
      if (hash === value) return
      hash = value
      queueMicrotask(() => listener?.())
    },
  }
  vm.runInNewContext(outputText, {
    AbortController, exports: {}, require(name) { assert.ok(name in modules, name); return modules[name] },
    document: { getElementById: () => app }, location, URLSearchParams,
    navigator: { serviceWorker: { addEventListener(name, fn) {
      assert.equal(name, 'message')
      workerMessage = fn
    } } },
    window: { addEventListener(name, fn) { assert.equal(name, 'hashchange'); listener = fn } },
  })
  const settle = () => new Promise((resolve) => setImmediate(resolve))
  await settle()
  return {
    location,
    get terminal() { return terminal },
    get taskID() { return taskID },
    get wakes() { return wakes },
    notify(hash) { workerMessage({ data: { type: 'agentgate:notification-open', hash } }) },
    async login() {
      assert.equal(location.hash, '#/login')
      assert.ok(loginForm, 'login form should be rendered')
      await loginForm.onsubmit({ preventDefault() {} })
      await settle()
    },
  }
}

const target = '#/term/3/codex-phone?from=attention'

test('login preserves the intended task chat', async () => {
  const page = await browser('#/tasks/17/chat')
  await page.login()
  assert.equal(page.taskID, 17)
  assert.equal(page.location.hash, '#/tasks/17/chat')
})

test('a notification to the existing terminal wakes that view only', async () => {
  const page = await browser(target)
  await page.login()
  page.notify(target + '&task=42&role=lead')
  assert.equal(page.wakes, 0)
  page.notify(target)
  assert.equal(page.wakes, 1)
  assert.equal(page.location.hash, target)
})

test('401 while opening a terminal preserves the full link through login', async () => {
  const page = await browser(target, true)
  await page.login()
  assert.equal(page.location.hash, target)
  assert.deepEqual(page.terminal, { id: 3, session: 'codex-phone' })
})

test('unauthenticated terminal deep link returns to its terminal after login', async () => {
  const page = await browser(target)
  await page.login()
  assert.equal(page.location.hash, target)
  assert.deepEqual(page.terminal, { id: 3, session: 'codex-phone' })
})

test('ordinary login opens the workspace', async () => {
  const page = await browser('#/login')
  await page.login()
  assert.equal(page.location.hash, '#/tasks')
  assert.equal(page.terminal, undefined)
})

test('401 while opening an assigned terminal preserves its task and role', async () => {
  const taskTarget = '#/term/3/codex-phone?from=attention&task=7&role=reviewer'
  const page = await browser(taskTarget, true)
  await page.login()
  assert.equal(page.location.hash, taskTarget)
  assert.deepEqual(JSON.parse(JSON.stringify(page.terminal)), {
    id: 3, session: 'codex-phone', task: { id: '7', role: 'reviewer' },
  })
})

test('unauthenticated task link returns to the same task', async () => {
  const page = await browser('#/tasks/7')
  await page.login()
  assert.equal(page.location.hash, '#/tasks/7')
  assert.equal(page.taskID, 7)
})
