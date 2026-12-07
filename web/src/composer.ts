import { h } from './dom'

const DRAFT_PREFIX = 'agentgate:draft:'
const MAX_PASTE_BYTES = 32 * 1024
const MULTILINE_HINT = '多行草稿可复制。直接发送只支持单行，避免把换行当成终端回车。'

export function clearComposerDrafts() {
  try {
    for (const key of Object.keys(sessionStorage)) {
      if (key.startsWith(DRAFT_PREFIX)) sessionStorage.removeItem(key)
    }
  } catch {
    // 浏览器禁用存储时，草稿只保存在当前页面。
  }
}

function pasteBytes(text: string, enter: boolean): Uint8Array {
  if (!text.trim()) throw new Error('请输入内容。')
  if (/[\r\n\t]/.test(text)) throw new Error(MULTILINE_HINT)
  if (/[\x00-\x1f\x7f-\x9f]/.test(text)) {
    throw new Error('内容含终端控制字符，请改成纯文本。')
  }
  const bytes = new TextEncoder().encode(text + (enter ? '\r' : ''))
  if (bytes.byteLength > MAX_PASTE_BYTES) throw new Error('每次最多粘贴 32 KiB，请分段输入。')
  return bytes
}

export function createComposer(
  hostID: number,
  session: string,
  canSend: () => boolean,
  send: (bytes: Uint8Array) => boolean,
) {
  const draftKey = `${DRAFT_PREFIX}${hostID}:${session}`
  const input = h('textarea', {
    id: 'prompt-draft', rows: 6, maxLength: MAX_PASTE_BYTES,
    autocapitalize: 'off', autocomplete: 'off',
    'aria-describedby': 'prompt-help',
  })
  input.spellcheck = false
  try {
    input.value = sessionStorage.getItem(draftKey) ?? ''
  } catch {
    // 仍允许在当前页面编辑。
  }
  const saveDraft = () => {
    try {
      if (input.value) sessionStorage.setItem(draftKey, input.value)
      else sessionStorage.removeItem(draftKey)
    } catch {
      // 存储不可用时，保留输入框中的内容。
    }
  }

  const notice = h('p', { class: 'hint', role: 'status' })
  const copy = h('button', { type: 'button', class: 'secondary' }, '复制草稿')
  const paste = h('button', { type: 'button', class: 'secondary' }, '只粘贴')
  const submit = h('button', { type: 'button' }, '粘贴并回车')
  const dialog = h('dialog', { class: 'terminal-dialog', 'aria-labelledby': 'prompt-title' },
    h('div', { class: 'terminal-dialog-body' },
      h('h2', { id: 'prompt-title' }, '写提示词'),
      h('p', { id: 'prompt-help', class: 'hint' }, '内容会送到当前终端。Enter 换行，Ctrl 或 ⌘ + Enter 粘贴并回车。'),
      h('label', { class: 'sr-only', htmlFor: 'prompt-draft' }, '提示词草稿'),
      input, notice,
      h('div', { class: 'terminal-dialog-actions' },
        h('button', { type: 'button', class: 'secondary', onclick: () => dialog.close() }, '关闭'), copy, paste, submit),
    ),
  )

  const update = () => {
    const connected = canSend()
    const multiline = /[\r\n\t]/.test(input.value)
    copy.disabled = !input.value
    paste.disabled = submit.disabled = !connected || multiline || !input.value.trim()
    notice.textContent = connected ? (multiline ? MULTILINE_HINT : '') : '终端尚未接通，草稿已保留。'
  }

  const sendDraft = (enter: boolean) => {
    if (!canSend()) return update()
    let bytes: Uint8Array
    try {
      bytes = pasteBytes(input.value, enter)
    } catch (error) {
      notice.textContent = (error as Error).message
      return
    }
    if (!send(bytes)) return update()
    input.value = ''
    saveDraft()
    dialog.close()
  }

  input.addEventListener('input', () => {
    saveDraft()
    update()
  })
  input.addEventListener('keydown', (event) => {
    if (!event.isComposing && event.key === 'Enter' && (event.ctrlKey || event.metaKey)) {
      event.preventDefault()
      sendDraft(true)
    }
  })
  paste.addEventListener('click', () => sendDraft(false))
  submit.addEventListener('click', () => sendDraft(true))
  copy.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(input.value)
      notice.textContent = '已复制草稿。'
    } catch {
      input.focus()
      input.select()
      notice.textContent = '已选中草稿，请用系统的复制操作。'
    }
  })

  return {
    dialog,
    update,
    open() {
      update()
      dialog.showModal()
      input.focus()
    },
  }
}
