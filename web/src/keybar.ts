import { h } from './dom'

const STORAGE_KEY = 'agentgate:terminal-keys'

// 方向键有普通和应用光标两种序列，按远端程序当前设置发。
const KEYS: { label: string; seq: (app: boolean) => string }[] = [
  { label: 'Esc', seq: () => '\x1b' },
  { label: 'Tab', seq: () => '\t' },
  { label: '⇧Tab', seq: () => '\x1b[Z' },
  { label: 'Ctrl-C', seq: () => '\x03' },
  { label: '↑', seq: (app) => (app ? '\x1bOA' : '\x1b[A') },
  { label: '↓', seq: (app) => (app ? '\x1bOB' : '\x1b[B') },
  { label: '←', seq: (app) => (app ? '\x1bOD' : '\x1b[D') },
  { label: '→', seq: (app) => (app ? '\x1bOC' : '\x1b[C') },
  { label: 'Enter', seq: () => '\r' },
]

function hiddenKeys() {
  try {
    const saved: unknown = JSON.parse(localStorage.getItem(STORAGE_KEY) ?? '[]')
    if (Array.isArray(saved)) return new Set(saved.filter((value) => typeof value === 'string'))
  } catch {
    // 配置被清除或浏览器禁用存储时，显示默认按键。
  }
  return new Set<string>()
}

export function createKeybar(applicationCursor: () => boolean, send: (data: string) => unknown) {
  const hidden = hiddenKeys()
  const keybar = h('div', { class: 'keybar', role: 'group', 'aria-label': '终端快捷键' })
  const keys = KEYS.map((key) => {
    const button = h('button', {
      type: 'button',
      onpointerdown: (event: PointerEvent) => event.preventDefault(), // 软键盘保持原来的焦点
      onclick: () => send(key.seq(applicationCursor())),
    }, key.label)
    const toggle = h('input', {
      type: 'checkbox',
      onchange: () => {
        if (toggle.checked) hidden.delete(key.label)
        else hidden.add(key.label)
        render()
        save()
      },
    })
    return { label: key.label, button, toggle }
  })

  const render = () => {
    for (const key of keys) {
      key.button.hidden = hidden.has(key.label)
      key.toggle.checked = !key.button.hidden
    }
    keybar.hidden = keys.every((key) => key.button.hidden)
  }
  const save = () => {
    try {
      localStorage.setItem(STORAGE_KEY, JSON.stringify([...hidden]))
    } catch {
      // 按键仍可在本页调整。
    }
  }
  keybar.append(...keys.map((key) => key.button))
  render()

  const dialog = h('dialog', { class: 'terminal-dialog', 'aria-labelledby': 'keybar-title' },
    h('div', { class: 'terminal-dialog-body' },
      h('h2', { id: 'keybar-title' }, '按键栏设置'),
      h('div', { class: 'key-options' }, ...keys.map(({ label, toggle }) => h('label', {}, toggle, label))),
      h('div', { class: 'terminal-dialog-actions' },
        h('button', { type: 'button', class: 'secondary', onclick: () => {
          hidden.clear()
          render()
          save()
        } }, '恢复默认'),
        h('button', { type: 'button', onclick: () => dialog.close() }, '完成'),
      ),
    ),
  )
  return { keybar, dialog, open: () => dialog.showModal() }
}
