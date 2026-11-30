// terminal.ts：终端页面。xterm.js 负责画终端，TermConnection 负责网络。

import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import '@xterm/xterm/css/xterm.css'
import { TermConnection, type Status } from './connection'
import { h } from './dom'

const STATUS_TEXT: Record<Status, string> = {
  connecting: '连接中…',
  open: '已连接',
  reconnecting: '重连中…',
  offline: '网络已断开',
  ended: '已结束',
  error: '连接失败',
}

// 手机上没有 Esc、Tab、方向键，给一排最常用的按键。
// 方向键要看终端当前是不是"应用光标模式"（vim、tmux 等会打开），发送的序列不同。
const KEYS: { label: string; seq: (app: boolean) => string }[] = [
  { label: 'Esc', seq: () => '\x1b' },
  { label: 'Tab', seq: () => '\t' },
  { label: '⇧Tab', seq: () => '\x1b[Z' },
  { label: 'Ctrl-C', seq: () => '\x03' },
  { label: '↑', seq: (a) => (a ? '\x1bOA' : '\x1b[A') },
  { label: '↓', seq: (a) => (a ? '\x1bOB' : '\x1b[B') },
  { label: '←', seq: (a) => (a ? '\x1bOD' : '\x1b[D') },
  { label: '→', seq: (a) => (a ? '\x1bOC' : '\x1b[C') },
  { label: 'Enter', seq: () => '\r' },
]

export function terminalView(hostId: number, hostName: string, session: string, onBack: () => void) {
  const statusEl = h('span', { class: 'status' }, STATUS_TEXT.connecting)
  const latencyEl = h('span', { class: 'latency' })
  const retryBtn = h('button', { class: 'small', hidden: true }, '重试')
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

  const conn = new TermConnection(hostId, session, () => ({ cols: term.cols, rows: term.rows }), {
    onData: (d) => term.write(d),
    onReady: () => term.reset(), // tmux 接上后会重画整个屏幕，先清掉旧内容
    onStatus: (s, detail) => {
      statusEl.textContent = detail ? `${STATUS_TEXT[s]}：${detail}` : STATUS_TEXT[s]
      statusEl.dataset.state = s
      retryBtn.hidden = !(s === 'error' || s === 'ended')
    },
    onLatency: (ms) => (latencyEl.textContent = `${ms} ms`),
  })

  // 键盘输入 → 网关。onBinary 是某些鼠标上报模式下 xterm 产生的原始字节。
  term.onData((d) => conn.send(d))
  term.onBinary((d) => conn.send(Uint8Array.from(d, (c) => c.charCodeAt(0) & 0xff)))
  term.onResize(({ cols, rows }) => conn.resize(cols, rows))

  retryBtn.addEventListener('click', () => conn.retry())

  const keybar = h(
    'div',
    { class: 'keybar' },
    ...KEYS.map((k) =>
      h(
        'button',
        {
          // pointerdown + preventDefault：点按键时不让终端失去焦点，软键盘不会收起
          onpointerdown: (e: PointerEvent) => {
            e.preventDefault()
            conn.send(k.seq(term.modes.applicationCursorKeysMode))
          },
        },
        k.label,
      ),
    ),
  )

  const root = h(
    'div',
    { class: 'term-page' },
    h(
      'header',
      { class: 'term-bar' },
      h('button', { class: 'small', onclick: onBack }, '← 返回'),
      h('span', { class: 'title' }, `${hostName} · ${session}`),
      statusEl,
      latencyEl,
      retryBtn,
    ),
    termEl,
    keybar,
  )

  // 元素挂到页面上之后才能测量大小，所以在下一帧打开终端
  let ro: ResizeObserver | undefined
  requestAnimationFrame(() => {
    term.open(termEl)
    fit.fit()
    term.focus()
    // 窗口大小变化（旋转手机、弹出软键盘）时重新计算行列数
    ro = new ResizeObserver(() => {
      try {
        fit.fit()
      } catch {
        /* 页面已离开 */
      }
    })
    ro.observe(termEl)
  })

  const dispose = () => {
    ro?.disconnect()
    conn.dispose()
    term.dispose()
  }
  return { root, dispose }
}
