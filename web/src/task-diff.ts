import { api, type DiffComparison, type DiffFile, type ReviewComment, type SubmissionDiff } from './api'
import { h, mount } from './dom'

type Guard = <T>(request: Promise<T>) => Promise<T>

type LineReference = Omit<ReviewComment, 'body'>

const maxPreviewLines = 2500

function fileLabel(file: DiffFile) {
  const name = file.old_path ? `${file.old_path} → ${file.path}` : file.path
  return `${name}  ${file.binary ? '二进制' : `+${file.added} −${file.deleted}`}`
}

function patchRows(diff: SubmissionDiff, selectLine: (line: LineReference) => void) {
  const root = h('div', { class: 'diff-lines mono', tabIndex: 0, 'aria-label': 'Git 改动明细' })
  const lines = diff.patch!.replace(/\n$/, '').split('\n')
  const file = diff.files[0]
  const canReference = file && lines.filter((line) => line.startsWith('diff --git ')).length === 1
  let oldLine: number | undefined
  let newLine: number | undefined
  for (const line of lines.slice(0, maxPreviewLines)) {
    const range = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(line)
    if (range) {
      oldLine = Number(range[1])
      newLine = Number(range[2])
      root.append(h('div', { class: 'diff-meta diff-hunk' }, line))
    } else if (oldLine !== undefined && newLine !== undefined && /^[+\- ]/.test(line)) {
      const kind = line[0]
      const before = kind === '+' ? undefined : oldLine++
      const after = kind === '-' ? undefined : newLine++
      root.append(h('div', { class: `diff-line ${kind === '+' ? 'diff-added' : kind === '-' ? 'diff-deleted' : ''}` },
        lineNumber(before, 'base', file?.old_path ?? file?.path, diff.base),
        lineNumber(after, 'submission', file?.path, diff.revision),
        h('code', {}, line)))
    } else if (line) {
      if (line.startsWith('diff --git ')) oldLine = newLine = undefined
      root.append(h('div', { class: 'diff-meta' }, line))
    }
  }
  return h('div', {},
    canReference && root.querySelector('.diff-line-button')
      ? h('p', { class: 'diff-comment-help' }, '点行号旁的「＋」写意见。左列是原版，右列是交付版。') : null,
    root, lines.length > maxPreviewLines ? h('p', { class: 'hint' }, `已显示前 ${maxPreviewLines} 行。`) : null)

  function lineNumber(line: number | undefined, side: LineReference['side'], path?: string, revision?: string) {
    if (line === undefined || line < 1 || !path || !revision || !canReference) {
      return h('span', { class: 'diff-number' }, line === undefined ? '' : String(line))
    }
    const label = side === 'base' ? '起点' : '交付版'
    return h('span', { class: 'diff-number' },
      h('span', { class: 'diff-static-number' }, String(line)),
      h('button', { type: 'button', class: 'diff-line-button', title: `给${label}第 ${line} 行写意见`,
        'aria-label': `给${label}第 ${line} 行写意见`, onclick: () => selectLine({path, line, revision, side}) },
      h('span', { class: 'diff-plus', 'aria-hidden': 'true' }, '+'), String(line)))
  }
}

export function referenceLabel(reference: LineReference) {
  const path = /[\u0000-\u001f\u007f]/.test(reference.path) ? JSON.stringify(reference.path) : reference.path
  const label = reference.side === 'base' ? '对比起点' : '交付版'
  return `${path}:${reference.line}（${label} ${reference.revision.slice(0, 12)}）`
}

export function submissionDiffView(taskID: number, submissionID: number, guard: Guard,
  appendNote: (comment: ReviewComment) => string | undefined) {
  const region = h('div', { class: 'diff-content' })
  const title = h('strong')
  const input = h('textarea', { rows: 3, maxLength: 500, 'aria-label': '逐行评审意见',
    placeholder: '希望这一行怎么改？加入后可继续评论其他行。' })
  const error = h('p', { class: 'error', hidden: true, role: 'alert' })
  const status = h('p', { class: 'hint diff-comment-status', hidden: true, role: 'status' })
  const editor = h('div', { class: 'diff-comment-editor', hidden: true },
    title, input, error, h('div', { class: 'task-actions' },
      h('button', { type: 'button', onclick: addLineNote }, '加入评审意见'),
      h('button', { type: 'button', class: 'secondary', onclick: clearLineNote }, '取消')))
  const section = h('details', { class: 'task-disclosure task-diff', 'data-disclosure': `diff-${submissionID}` },
    h('summary', {}, '查看代码改动', h('span', { class: 'diff-comment-entry' }, '＋ 逐行评审')),
    region, editor, status)
  let requested = false
  let selected: LineReference | undefined
  let editable = false

  function clearLineNote() {
    selected = undefined
    input.value = ''
    error.hidden = true
    editor.hidden = true
  }

  function selectLine(reference: LineReference) {
    if (!editable) return
    if (selected && input.value.trim() && referenceLabel(selected) !== referenceLabel(reference)) {
      error.textContent = '请先加入或取消当前这条意见。'
      error.hidden = false
    } else {
      selected = reference
      status.hidden = true
      title.textContent = referenceLabel(reference)
      error.hidden = true
      editor.hidden = false
    }
    editor.scrollIntoView({ block: 'nearest' })
    input.focus({ preventScroll: true })
  }

  function addLineNote() {
    if (!editable || !selected) return
    const text = input.value.trim()
    const problem = text ? appendNote({ ...selected, body: text }) : '请填写这条评审意见。'
    if (problem) {
      error.textContent = problem
      error.hidden = false
      return
    }
    clearLineNote()
    status.textContent = '意见已加入，尚未发送。可继续选行，或在下方发回修改。'
    status.hidden = false
    status.scrollIntoView({ block: 'nearest' })
  }

  function showError(target: HTMLElement, error: unknown, retry: () => void) {
    mount(target, h('p', { class: 'error' }, error instanceof Error ? error.message : '暂时无法读取改动'),
      h('button', { type: 'button', class: 'small secondary', onclick: retry }, '重试'))
  }

  function showFiles(diff: SubmissionDiff, compare: DiffComparison) {
    const comparison = h('p', { class: 'hint mono' },
      `${diff.base?.slice(0, 12) ?? '空目录'} → ${diff.revision.slice(0, 12)}`)
    const scope = h('select', { 'aria-label': '比较范围' },
      h('option', { value: 'base' }, '查看全部改动'),
      h('option', { value: 'previous' }, '与上一轮交付比较'))
    scope.value = compare
    scope.addEventListener('change', () => void loadFiles(scope.value as DiffComparison))
    const scopeField = diff.previous ? h('label', { class: 'task-field' }, '比较范围', scope) : null
    if (!diff.files.length) {
      mount(region, ...(scopeField ? [scopeField] : []), comparison, h('p', { class: 'hint' }, '这两个版本的文件内容相同。'))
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
        const result = existing ?? await guard(api.submissionDiff(taskID, submissionID, compare, index))
        results.set(index, result)
        if (version !== requestVersion) return
        mount(preview, result.patch ? patchRows(result, selectLine) : h('p', { class: 'hint' }, '没有可显示的文本行。'),
          ...(result.truncated ? [h('p', { class: 'hint' }, '改动较长，已显示开头部分。')] : []))
      } catch (error) {
        if (version === requestVersion) showError(preview, error, loadFile)
      }
    }
    pick.addEventListener('change', () => void loadFile())
    const tree = h('details', { class: 'change-tree' }, h('summary', {}, '变更目录'))
    const folders = new Map<string, HTMLElement>()
    diff.files.forEach((file, index) => {
      const parts = file.path.split('/')
      const name = parts.pop()!
      let parent: HTMLElement = tree
      let path = ''
      for (const part of parts) {
        path += '/' + part
        if (!folders.has(path)) {
          const directory = h('details', { open: true }, h('summary', {}, part))
          folders.set(path, directory)
          parent.append(directory)
        }
        parent = folders.get(path)!
      }
      parent.append(h('button', { type: 'button', title: file.path, onclick: () => {
        pick.value = String(index)
        void loadFile()
      } }, name))
    })
    mount(region, ...(scopeField ? [scopeField] : []), comparison, tree, h('label', { class: 'task-field' },
      `${diff.files.length} 个文件${diff.truncated ? '（列表已截断）' : ''}`, pick), preview)
    void loadFile()
  }

  async function loadFiles(compare: DiffComparison = 'base') {
    requested = true
    mount(region, h('p', { class: 'hint' }, '正在读取改动文件…'))
    try {
      showFiles(await guard(api.submissionDiff(taskID, submissionID, compare)), compare)
    } catch (error) {
      showError(region, error, () => void loadFiles(compare))
    }
  }
  section.addEventListener('toggle', () => {
    if (section.open && !requested) void loadFiles()
  })
  return {
    element: section,
    pendingText: () => selected && input.value.trim() ? `${referenceLabel(selected)}\n${input.value}` : '',
    hasPendingNote: () => Boolean(selected && input.value.trim()),
    setEditable(value: boolean) {
      editable = value
      section.toggleAttribute('data-commentable', value)
      if (!value) {
        clearLineNote()
        status.hidden = true
      }
    },
  }
}
