// terminal.ts：终端页面。xterm.js 负责画终端，TermConnection 负责网络。

import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import '@xterm/xterm/css/xterm.css'
import { TermConnection, type Status, type TaskTerminal } from './connection'
import { h } from './dom'
import { createComposer } from './composer'
import { createKeybar } from './keybar'
import { leadResume } from './lead-resume'

const STATUS_TEXT: Record<Status, string> = {
  connecting: '连接中…',
  open: '已连接',
  reconnecting: '重连中…',
  offline: '网络已断开',
  ended: '已结束',
  error: '连接失败',
}

export function copyInBrowser(text: string): boolean {
  let copied = false
  const onCopy = (event: ClipboardEvent) => {
    if (!event.clipboardData) return
    event.clipboardData.setData('text/plain', text)
    event.preventDefault()
    event.stopImmediatePropagation()
    copied = true
  }
  document.addEventListener('copy', onCopy, true)
  try {
    return document.execCommand('copy') && copied
  } catch {
    return false
  } finally {
    document.removeEventListener('copy', onCopy, true)
  }
}

export function terminalView(hostId: number, hostName: string, session: string, onBack: () => void, task?: TaskTerminal) {
  const statusEl = h('span', { class: 'status', role: 'status' }, STATUS_TEXT.connecting)
  const latencyEl = h('span', { class: 'latency' })
  const retryBtn = h('button', { class: 'small', hidden: true }, '重试')
  const copyBtn = h('button', { type: 'button', disabled: true }, '复制选中')
  const copyNotice = h('span', { class: 'terminal-copy-notice', role: 'status' })
  const termEl = h('div', { class: 'term' })

  const term = new Terminal({
    fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Consolas, "Noto Sans Mono CJK SC", monospace',
    fontSize: window.innerWidth < 600 ? 13 : 14,
    cursorBlink: true,
    scrollback: 5000,
    theme: { background: '#1e1e1e' },
  })
  const fit = new FitAddon()
  term.loadAddon(fit)

  const copySelection = async () => {
    const text = term.getSelection()
    if (!text) return
    let copied = false
    if (navigator.clipboard?.writeText) {
      try {
        await navigator.clipboard.writeText(text)
        copied = true
      } catch {
        // Intranet browsers can deny clipboard permission.
      }
    }
    if (!copied) copied = copyInBrowser(text)
    copyNotice.textContent = copied ? '已复制' : '浏览器未允许复制'
  }

  term.onSelectionChange(() => {
    copyBtn.disabled = !term.hasSelection()
    copyNotice.textContent = ''
  })
  term.attachCustomKeyEventHandler((event) => {
    if (event.type !== 'keydown' || event.isComposing || event.altKey ||
        (!event.ctrlKey && !event.metaKey) || event.key.toLowerCase() !== 'c' || !term.hasSelection()) return true
    event.preventDefault()
    if (!event.repeat) void copySelection()
    return false
  })
  copyBtn.addEventListener('click', () => void copySelection())

  // 尺寸归属：手机和电脑同时开着同一个会话时，终端只能有一个尺寸。
  // own=true 表示由这个窗口说了算，窗口变大变小时终端跟着变；
  // own=false 时这个窗口只是跟随别人的尺寸显示，按任意键就把控制权拿过来。
  let own = true
  let applyingRemote = false
  const sizeHint = h('span', { class: 'size-hint', hidden: true }, '尺寸由另一个窗口控制，按任意键接管')

  const refit = () => {
    if (!own) return
    try {
      fit.fit()
    } catch {
      /* 页面已离开 */
    }
  }

  const send = (data: string | Uint8Array) => {
    if (!conn.canSend()) return false
    takeOver()
    return conn.send(data)
  }
  const composer = createComposer(hostId, session, () => conn.canSend(), send)
  const keys = createKeybar(() => term.modes.applicationCursorKeysMode, send)

  const conn = new TermConnection(hostId, session, () => ({ cols: term.cols, rows: term.rows }), {
    onReset: () => term.reset(), // 网关要发一份完整的屏幕，先清掉旧内容
    onData: (d) => term.write(d),
    onStatus: (s, detail) => {
      statusEl.textContent = detail ? `${STATUS_TEXT[s]}：${detail}` : STATUS_TEXT[s]
      statusEl.dataset.state = s
      retryBtn.hidden = !(s === 'error' || s === 'ended')
      // TermConnection 在构造期间也会上报初始状态。
      if (composer.dialog.open) composer.update()
    },
    onSize: (cols, rows, isOwn) => {
      own = isOwn
      sizeHint.hidden = isOwn
      if (isOwn) return refit()
      if (term.cols !== cols || term.rows !== rows) {
        applyingRemote = true
        term.resize(cols, rows)
        applyingRemote = false
      }
    },
    onLatency: (ms) => (latencyEl.textContent = `${ms} ms`),
  }, task)

  // 在这个窗口里动手了：如果尺寸不归我管，按我的窗口大小接管。
  const takeOver = () => {
    if (own) return
    own = true
    sizeHint.hidden = true
    const d = fit.proposeDimensions()
    if (d) conn.resize(d.cols, d.rows, true)
  }

  // 键盘输入 → 网关。onBinary 是某些鼠标上报模式下 xterm 产生的原始字节。
  term.onData(send)
  term.onBinary((d) => {
    send(Uint8Array.from(d, (c) => c.charCodeAt(0) & 0xff))
  })
  term.onResize(({ cols, rows }) => {
    if (!applyingRemote) conn.resize(cols, rows)
  })

  retryBtn.addEventListener('click', () => conn.retry())

  const root = h(
    'div',
    { class: 'term-page' },
    h(
      'header',
      { class: 'term-bar' },
      h('button', { class: 'small', onclick: onBack }, '← 返回'),
      h('span', { class: 'title' }, `${hostName} · ${session}`),
      sizeHint,
      statusEl,
      latencyEl,
      retryBtn,
    ),
    termEl,
    keys.keybar,
    h('div', { class: 'terminal-tools' },
      h('button', { type: 'button', onclick: composer.open }, '写提示词'),
      copyBtn,
      h('button', { type: 'button', onclick: keys.open }, '按键设置'),
      ...(task?.role === 'lead' ? leadResume(Number(task.id), send) : []),
      copyNotice,
    ),
    composer.dialog,
    keys.dialog,
  )

  // 元素挂到页面上之后才能测量大小，所以在下一帧打开终端
  let ro: ResizeObserver | undefined
  const frame = requestAnimationFrame(() => {
    term.open(termEl)
    refit()
    if (!matchMedia('(pointer: coarse)').matches) term.focus()
    // 窗口大小变化（旋转手机、弹出软键盘）时重新计算行列数（只在尺寸归我管时）
    ro = new ResizeObserver(refit)
    ro.observe(termEl)
  })

  const dispose = () => {
    cancelAnimationFrame(frame)
    ro?.disconnect()
    conn.dispose()
    term.dispose()
  }
  return {
    root, dispose,
    wake: () => {
      if (conn.status === 'error' || (task && conn.status === 'ended')) return false
      conn.wake()
      return true
    },
  }
}
