import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { test } from 'node:test'
import vm from 'node:vm'
import ts from 'typescript'

const { outputText } = ts.transpileModule(await readFile(new URL('../src/lead-resume.ts', import.meta.url), 'utf8'), {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
})
const thread = '00000000-0000-0000-0000-000000000001'
const status = { state: 'shell', source_task: 2, thread, command: `bash /home/qa/release-v0.11.0/source/scripts/resume-lead.sh ${thread}` }

async function open(first, second) {
  const h = (tag, props, ...children) => ({ tag, children, isConnected: true, ...props })
  const responses = [first, second]
  const modules = { './api': { api: { leadStatus: async () => responses.shift() } },
    './dom': { h, mount: (parent, ...children) => { parent.children = children } } }
  const exports = {}
  vm.runInNewContext(outputText, { exports, require: name => modules[name] })
  const sent = []
  const [button, panel] = exports.leadResume(7, cmd => sent.push(cmd))
  await button.onclick()
  assert.deepEqual(sent, [])
  return { sent, fill: panel.children[0].children.find(n => n.tag === 'button') }
}

test('recovery fills once after a second check, without Enter', async () => {
  const { sent, fill } = await open(status, status)
  await fill.onclick()
  await fill.onclick()
  assert.deepEqual(sent, [status.command])
})

test('no terminal input for unsafe commands, active programs or changed targets', async () => {
  for (const command of [status.command + '\n', 'codex resume --last', 'bash /tmp/other.sh ' + thread]) {
    assert.equal((await open({ ...status, command })).fill, undefined)
  }
  for (const change of [{ state: 'ready' }, { source_task: 3 }, { command: 'codex resume ' + thread }]) {
    const { sent, fill } = await open(status, { ...status, ...change })
    await fill.onclick()
    assert.deepEqual(sent, [])
  }
})
