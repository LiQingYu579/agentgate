import assert from 'node:assert/strict'
import { webcrypto } from 'node:crypto'
import { readFile } from 'node:fs/promises'
import { test } from 'node:test'
import vm from 'node:vm'
import ts from 'typescript'

const { outputText } = ts.transpileModule(await readFile(new URL('../src/task-launch.ts', import.meta.url), 'utf8'), {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
})

async function formFor(launch, projects) {
  const elements = []
  function mount(node, ...children) {
    node.children = children
    if (node.tag === 'select') node.value = (children.find(c => c.selected) ?? children[0])?.value ?? ''
  }
  function h(tag, props, ...children) {
    const node = { tag, value: '', isConnected: true, ...props,
      addEventListener(event, fn) { this['on' + event] = fn } }
    mount(node, ...children)
    elements.push(node)
    return node
  }
  const options = { projects, project: 'demo', history: [{ id: 1, title: 'docs' }, { id: 4, title: '手机' }],
    models: [{ model: 'first', efforts: ['low'] }, { model: 'second', efforts: ['low', 'high'], defaultReasoningEffort: 'high' }] }
  const modules = { './dom': { h, mount }, './api': { api: { launch, leadOptions: async () => options } } }
  const exports = {}
  vm.runInNewContext(outputText, { exports, require: key => modules[key], crypto: webcrypto })
  const routes = []
  exports.launchForm({ id: 3, name: 'vm' }, p => p, hash => routes.push(hash))
  await Promise.resolve()
  await new Promise(resolve => setImmediate(resolve))
  const byTag = tag => elements.filter(e => e.tag === tag)
  const [title, search] = byTag('input')
  const [model, effort, source, reviewer, reviewModel, reviewEffort, limit, project, target] = byTag('select')
  title.value = ' 新任务 '
  return { project, target, limit, reviewer, reviewModel, reviewEffort, model, effort, search, source, routes, submit: () => byTag('form')[0].onsubmit({ preventDefault() {} }) }
}

test('历史搜索需显式选择来源，切换模型刷新推理强度', async () => {
  const calls = []
  const ui = await formFor(async (host, data) => { calls.push({host, ...data}); return {id: 7} })
  ui.search.value = '手机'
  ui.search.oninput()
  assert.deepEqual(ui.source.children.map(n => n.value), ['0', '4'])
  assert.equal(ui.source.value, '0')
  ui.source.value = '4'
  ui.source.onchange()
  ui.model.value = 'second'
  ui.model.onchange()
  assert.equal(ui.effort.value, 'high')
  await ui.submit()
  assert.deepEqual(calls, [{ host: 3, title: '新任务', source: 4, model: 'second', effort: 'high', key: calls[0].key }])
  assert.deepEqual(ui.routes, ['#/tasks/7'])
})

test('重复点击只提交一次，丢失响应时重试沿用请求编号，更换参数才生成新编号', async () => {
  const keys = []
  const ui = await formFor(async (_, data) => { keys.push(data.key); throw new Error('offline') })
  await Promise.all([ui.submit(), ui.submit()])
  assert.equal(keys.length, 1)
  await ui.submit()
  assert.match(keys[0], /^[0-9a-f]{32}$/)
  assert.equal(keys[0], keys[1])
  ui.model.value = 'second'
  ui.model.onchange()
  await ui.submit()
  assert.notEqual(keys[1], keys[2])
  assert.equal(ui.routes.length, 0)
})

test('评审选项与主做分开，改成人工时清除模型并换请求编号', async () => {
  const calls = []
  const ui = await formFor(async (_, data) => { calls.push(data); throw new Error('offline') })
  assert.equal(ui.reviewer.children.find(n => n.value === 'claude').disabled, true)
  ui.reviewModel.value = 'second'
  ui.reviewModel.onchange()
  await ui.submit()
  assert.equal(calls[0].model, 'first')
  assert.equal(calls[0].review_model, 'second')
  assert.equal(calls[0].review_effort, 'high')
  ui.reviewer.value = 'manual'
  ui.reviewer.onchange()
  await ui.submit()
  assert.equal(calls[1].review_agent, 'manual')
  assert.equal(calls[1].review_model, undefined)
  assert.equal(calls[1].review_effort, undefined)
  assert.notEqual(calls[0].key, calls[1].key)
})

test('自动返工默认关闭，改上限换请求编号，切换评审不会恢复旧授权', async () => {
  const calls = []
  const ui = await formFor(async (_, data) => { calls.push(data); throw new Error('offline') })
  await ui.submit()
  assert.equal(calls[0].rework_limit, undefined)
  ui.limit.value = '2'
  ui.limit.onchange()
  await ui.submit()
  assert.equal(calls[1].rework_limit, 2)
  assert.notEqual(calls[0].key, calls[1].key)
  ui.reviewer.value = 'manual'
  ui.reviewer.onchange()
  assert.equal(ui.limit.disabled, true)
  await ui.submit()
  assert.equal(calls[2].rework_limit, undefined)
  ui.reviewer.value = 'codex'
  ui.reviewer.onchange()
  assert.equal(ui.limit.value, '0')
})

test('切换项目清空历史选择，目标分支和起点绑定请求，空项目禁止提交', async () => {
  const calls = []
  const ui = await formFor(async (_, data) => { calls.push(data); throw new Error('offline') }, [
    { id: 'a', name: '甲', history: [{ id: 5, title: '甲任务' }], branches: [{ name: 'main', head: 'a'.repeat(40) }] },
    { id: 'b', name: '乙', history: [{ id: 6, title: '乙任务' }], branches: [{ name: 'main', head: 'b'.repeat(40) }, { name: 'dev', head: 'c'.repeat(40) }] },
    { id: 'empty', name: '空', history: [], branches: [] },
  ])
  ui.source.value = '5'
  ui.search.value = '甲'
  ui.project.value = 'b'
  ui.project.onchange()
  assert.equal(ui.search.value, '')
  assert.equal(ui.source.value, '0')
  assert.deepEqual(ui.source.children.map(n => n.value), ['0', '6'])
  await ui.submit()
  ui.target.value = 'dev'
  ui.target.onchange()
  await ui.submit()
  assert.equal(calls[0].base, 'b'.repeat(40))
  assert.equal(calls[1].base, 'c'.repeat(40))
  assert.equal(calls[1].target, 'dev')
  assert.equal(calls[1].project_id, 'b')
  assert.notEqual(calls[0].key, calls[1].key)
  ui.project.value = 'empty'
  ui.project.onchange()
  await ui.submit()
  assert.equal(calls.length, 2)
})
