import { api, type DiffFile, type SubmissionDiff } from './api'
import { h, mount } from './dom'

type Guard = <T>(request: Promise<T>) => Promise<T>

function fileLabel(file: DiffFile) {
  const name = file.old_path ? `${file.old_path} → ${file.path}` : file.path
  return `${name}  ${file.binary ? '二进制' : `+${file.added} −${file.deleted}`}`
}

function patchRows(patch: string) {
  const rows = []
  let oldLine: number | undefined
  let newLine: number | undefined
  for (const line of patch.replace(/\n$/, '').split('\n')) {
    const range = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(line)
    if (range) {
      oldLine = Number(range[1])
      newLine = Number(range[2])
      rows.push(h('div', { class: 'diff-meta diff-hunk' }, line))
    } else if (oldLine !== undefined && newLine !== undefined && /^[+\- ]/.test(line)) {
      const kind = line[0]
      rows.push(h('div', { class: `diff-line ${kind === '+' ? 'diff-added' : kind === '-' ? 'diff-deleted' : ''}` },
        h('span', { class: 'diff-number' }, kind === '+' ? '' : String(oldLine++)),
        h('span', { class: 'diff-number' }, kind === '-' ? '' : String(newLine++)),
        h('code', {}, line)))
    } else if (line) {
      if (line.startsWith('diff --git ')) oldLine = newLine = undefined
      rows.push(h('div', { class: 'diff-meta' }, line))
    }
  }
  return h('div', { class: 'diff-lines mono', tabIndex: 0, 'aria-label': 'Git 改动明细' }, ...rows)
}

export function submissionDiffView(taskID: number, submissionID: number, guard: Guard) {
  const region = h('div', { class: 'diff-content', 'aria-live': 'polite' })
  const section = h('details', { class: 'task-disclosure task-diff', 'data-disclosure': `diff-${submissionID}` },
    h('summary', {}, '查看代码改动'), region)
  let requested = false

  function showError(target: HTMLElement, error: unknown, retry: () => void) {
    mount(target, h('p', { class: 'error' }, error instanceof Error ? error.message : '暂时无法读取改动'),
      h('button', { type: 'button', class: 'small secondary', onclick: retry }, '重试'))
  }

  function showFiles(diff: SubmissionDiff) {
    const comparison = h('p', { class: 'hint mono' },
      `${diff.base?.slice(0, 12) ?? '空目录'} → ${diff.revision.slice(0, 12)}`)
    if (!diff.files.length) {
      mount(region, comparison, h('p', { class: 'hint' }, '这两个版本的文件内容相同。'))
      return
    }
    const pick = h('select', {}, ...diff.files.map((file, index) => h('option', { value: String(index) }, fileLabel(file))))
    const preview = h('div', { class: 'diff-preview' })
    const results = new Map<number, SubmissionDiff>()
    let requestVersion = 0
    async function loadFile() {
      const index = Number(pick.value)
      const version = ++requestVersion
      if (diff.files[index].binary) {
        mount(preview, h('p', { class: 'hint' }, '二进制文件已变更。'))
        return
      }
      const existing = results.get(index)
      mount(preview, h('p', { class: 'hint' }, '正在读取改动…'))
      try {
        const result = existing ?? await guard(api.submissionDiff(taskID, submissionID, index))
        results.set(index, result)
        if (version !== requestVersion) return
        mount(preview, result.patch ? patchRows(result.patch) : h('p', { class: 'hint' }, '没有可显示的文本行。'),
          ...(result.truncated ? [h('p', { class: 'hint' }, '改动较长，已显示开头部分。')] : []))
      } catch (error) {
        if (version === requestVersion) showError(preview, error, loadFile)
      }
    }
    pick.addEventListener('change', () => void loadFile())
    mount(region, comparison, h('label', { class: 'task-field' },
      `${diff.files.length} 个文件${diff.truncated ? '（列表已截断）' : ''}`, pick), preview)
    void loadFile()
  }

  async function loadFiles() {
    requested = true
    mount(region, h('p', { class: 'hint' }, '正在读取改动文件…'))
    try {
      showFiles(await guard(api.submissionDiff(taskID, submissionID)))
    } catch (error) {
      showError(region, error, loadFiles)
    }
  }
  section.addEventListener('toggle', () => {
    if (section.open && !requested) void loadFiles()
  })
  return section
}
