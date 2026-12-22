import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { test } from 'node:test'
import vm from 'node:vm'
import ts from 'typescript'

const { outputText } = ts.transpileModule(await readFile(new URL('../src/api.ts', import.meta.url), 'utf8'), {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
})

test('abandoned and stalled task reads stop without replaying requests', async () => {
  let timeout, calls = 0
  const exports = {}
  vm.runInNewContext(outputText, {
    exports, AbortController,
    setTimeout(fn, ms) { assert.equal(ms, 15000); timeout = fn; return fn },
    clearTimeout(fn) { assert.equal(timeout, fn); timeout = undefined },
    fetch(path, { signal, method }) {
      calls++
      assert.equal(method, 'GET')
      if (calls === 3) return Response.json({ id: 7 })
      if (calls === 4) return new Response('{')
      return new Promise((_, reject) => signal.addEventListener('abort', () => reject(signal.reason)))
    },
  })
  const controller = new AbortController()
  const list = exports.api.tasks(controller.signal)
  controller.abort()
  await assert.rejects(list, { name: 'AbortError' })
  assert.equal(timeout, undefined)
  const read = exports.api.task(7)
  timeout()
  await assert.rejects(read, { name: 'AbortError' })
  assert.equal(timeout, undefined)
  assert.equal((await exports.api.task(7)).id, 7)
  await assert.rejects(exports.api.task(7), /响应不完整/)
  assert.equal(timeout, undefined)
  assert.equal(calls, 4)
})
