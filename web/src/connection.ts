// connection.ts：浏览器和网关之间的终端连接，断了能自己接回来，而且接回来时"不重来"。
//
// 网关给每个输出字节编了号（绝对偏移）。我们记住两样东西：
//   sid    —— 网关上那个常驻会话的 ID
//   offset —— 已经收到的字节数（下一个想要的字节编号）
// 重连时把它们带上，网关就只补发缺的那一段，屏幕不清、不闪。
// 网关重启过、或者缺得太多时，网关会让我们清屏，然后发一份完整的屏幕。

import type { TaskRole } from './api'

export type Status = 'connecting' | 'open' | 'reconnecting' | 'offline' | 'ended' | 'error'
export type TaskTerminal = { id: string; role: TaskRole }

export interface Handlers {
  onReset(): void // 清屏，接下来会收到完整的屏幕
  onData(data: Uint8Array): void
  onStatus(s: Status, detail?: string): void
  onSize?(cols: number, rows: number, own: boolean): void
  onLatency?(ms: number): void
}

const PING_EVERY = 20_000
const PONG_TIMEOUT = 8_000
// SSH 拨号允许 15 秒。给网关留时间返回具体失败原因，再兜底重连。
const HELLO_TIMEOUT = 25_000

function randomId(): string {
  return Array.from(crypto.getRandomValues(new Uint8Array(12)), (b) => (b % 36).toString(36)).join('')
}

export class TermConnection {
  private ws: WebSocket | null = null
  private gen = 0 // 每建一条新连接加一，旧连接迟到的回调直接忽略
  private attempt = 0
  private timer: number | undefined
  private pingTimer: number | undefined
  private pongDeadline: number | undefined
  private helloDeadline: number | undefined
  private stopped = false
  private ready = false // 补完终端输出、收到 live 后才能发输入
  private everOpen = false
  private sid: string | null = null
  private offset: number | null = null
  // 窗口 id：同一个页面重连时不变，网关据此认出"还是你"，尺寸控制权不会丢。
  private viewer = randomId()
  status: Status = 'connecting'

  constructor(
    private hostId: number,
    private session: string,
    private size: () => { cols: number; rows: number },
    private h: Handlers,
    private task?: TaskTerminal,
  ) {
    window.addEventListener('online', this.wake)
    window.addEventListener('offline', this.onOffline)
    document.addEventListener('visibilitychange', this.onVisible)
    this.open()
  }

  dispose() {
    this.stopped = true
    window.removeEventListener('online', this.wake)
    window.removeEventListener('offline', this.onOffline)
    document.removeEventListener('visibilitychange', this.onVisible)
    clearTimeout(this.timer)
    this.drop()
  }

  // 键盘输入：以二进制帧发送。断线期间的输入直接丢弃：重连后屏幕可能已经变了，
  // 盲目补发可能把命令打到不该去的地方。
  canSend() {
    return this.ready && this.status === 'open' && this.ws?.readyState === WebSocket.OPEN
  }

  send(data: string | Uint8Array) {
    const ws = this.ws
    if (!ws || !this.canSend()) return false
    ws.send(typeof data === 'string' ? new TextEncoder().encode(data) : data)
    return true
  }

  // take=true 表示"我在这个窗口里动手了，尺寸听我的"。
  resize(cols: number, rows: number, take = false) {
    if (this.ready && this.ws?.readyState === WebSocket.OPEN) {
      this.ws.send(JSON.stringify({ t: 'resize', cols, rows, take }))
    }
  }

  retry() {
    this.stopped = false
    this.attempt = 0
    this.open()
  }

  private setStatus(s: Status, detail?: string) {
    this.status = s
    this.h.onStatus(s, detail)
  }

  private drop() {
    clearInterval(this.pingTimer)
    clearTimeout(this.pongDeadline)
    clearTimeout(this.helloDeadline)
    this.ready = false
    const ws = this.ws
    this.ws = null
    this.gen++
    if (ws) {
      ws.onopen = ws.onmessage = ws.onclose = ws.onerror = null
      try {
        ws.close()
      } catch {
        /* 忽略 */
      }
    }
  }

  private open() {
    if (this.stopped) return
    clearTimeout(this.timer)
    this.drop()
    const gen = this.gen
    const { cols, rows } = this.size()
    const q = new URLSearchParams({ session: this.session, cols: String(cols), rows: String(rows), viewer: this.viewer })
    if (this.task) {
      q.set('task', this.task.id)
      q.set('role', this.task.role)
    }
    if (this.sid !== null && this.offset !== null) {
      q.set('sid', this.sid)
      q.set('offset', String(this.offset))
    }
    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:'
    const ws = new WebSocket(`${proto}//${location.host}/api/hosts/${this.hostId}/terminal?${q}`)
    ws.binaryType = 'arraybuffer'
    this.ws = ws
    this.setStatus(this.everOpen ? 'reconnecting' : 'connecting')
    this.helloDeadline = window.setTimeout(() => this.giveUp(gen), HELLO_TIMEOUT)

    ws.onmessage = (e) => {
      if (gen !== this.gen) return
      if (typeof e.data !== 'string') return this.onBinary(e.data as ArrayBuffer)
      const m = JSON.parse(e.data)
      switch (m.t) {
        case 'hello': {
          // reset：网关让我们清屏重来；否则接下来的数据正好接在已有内容后面
          if (m.reset || this.offset === null) this.h.onReset()
          this.sid = m.sid
          this.offset = m.offset
          break
        }
        case 'live': {
          clearTimeout(this.helloDeadline)
          this.ready = true
          this.attempt = 0
          // 第一次打开时接管尺寸；重连时只是报告一下（如果本来就归我管，网关会继续听我的）
          const s = this.size()
          this.resize(s.cols, s.rows, !this.everOpen)
          this.everOpen = true
          this.setStatus('open')
          this.startPing(ws, gen)
          break
        }
        case 'size':
          this.h.onSize?.(m.cols, m.rows, !!m.own)
          break
        case 'pong':
          clearTimeout(this.pongDeadline)
          if (this.ready && this.status === 'offline' && navigator.onLine) this.setStatus('open')
          this.h.onLatency?.(Math.max(0, Date.now() - m.ts))
          break
        case 'state':
          if (m.state === 'exited') {
            // tmux 退出或被 detach：正常结束，不再自动重连
            this.stopped = true
            this.drop()
            this.setStatus('ended', `会话已结束（退出码 ${m.code}）`)
          } else {
            // 网关重启、连接断了、需要刷新：连接马上会关闭，onclose 里自动重连
            this.setStatus('reconnecting', m.reason)
          }
          break
        case 'error':
          // 密码错、指纹变了之类：重试没有意义，等用户处理
          this.stopped = true
          this.drop()
          this.setStatus('error', m.message)
          break
      }
    }

    ws.onclose = (ev) => {
      if (gen !== this.gen) return
      this.ws = null
      this.ready = false
      clearInterval(this.pingTimer)
      clearTimeout(this.pongDeadline)
      clearTimeout(this.helloDeadline)
      if (this.stopped) return
      if (ev.code === 1006 && !this.everOpen) void this.checkLogin()
      this.scheduleReconnect()
    }
  }

  // 二进制帧：前 8 字节是这段数据的绝对偏移。
  private onBinary(buf: ArrayBuffer) {
    if (this.offset === null || buf.byteLength < 8) return
    const at = Number(new DataView(buf).getBigUint64(0))
    let data = new Uint8Array(buf, 8)
    let start = at
    if (at > this.offset) {
      // 中间缺了一段（不应该发生）：重连，让网关补
      this.drop()
      this.scheduleReconnect()
      return
    }
    if (at < this.offset) {
      // 和已收到的部分重叠：跳过重叠的字节
      const skip = this.offset - at
      if (skip >= data.length) return
      data = data.subarray(skip)
      start = this.offset
    }
    this.h.onData(data)
    this.offset = start + data.length
  }

  private async checkLogin() {
    try {
      const r = await fetch('/api/hosts', { credentials: 'same-origin' })
      if (r.status === 401) {
        this.stopped = true
        clearTimeout(this.timer)
        this.setStatus('error', '登录已过期，请重新登录')
      }
    } catch {
      /* 网络不通，继续重试 */
    }
  }

  // 指数退避：0.5s、1s、2s……最多 15s，再加随机抖动。
  private scheduleReconnect() {
    if (!navigator.onLine) {
      this.setStatus('offline')
      return
    }
    this.setStatus('reconnecting')
    const base = Math.min(15_000, 500 * 2 ** this.attempt)
    const delay = base / 2 + Math.random() * (base / 2)
    this.attempt++
    clearTimeout(this.timer)
    this.timer = window.setTimeout(() => this.open(), delay)
  }

  // 心跳：定期 ping，收不到 pong 就认为连接已死，直接丢掉它重连。
  // （不用 ws.close()：半死的连接上，浏览器可能要很久才触发 onclose。）
  private startPing(ws: WebSocket, gen: number) {
    clearInterval(this.pingTimer)
    const ping = () => {
      if (gen !== this.gen || ws.readyState !== WebSocket.OPEN) return
      ws.send(JSON.stringify({ t: 'ping', ts: Date.now() }))
      clearTimeout(this.pongDeadline)
      this.pongDeadline = window.setTimeout(() => this.giveUp(gen), PONG_TIMEOUT)
    }
    ping()
    this.pingTimer = window.setInterval(ping, PING_EVERY)
  }

  private giveUp(gen: number) {
    if (gen !== this.gen || this.stopped) return
    this.drop()
    this.scheduleReconnect()
  }

  // 页面回到前台或网络恢复：连接还"看起来开着"就探一下，已经断了就立刻重连。
  private wake = () => {
    if (this.stopped) return
    const ws = this.ws
    if (ws?.readyState === WebSocket.OPEN) {
      // SSH / 历史补传还没完成时，网关还没开始读 ping。
      if (!this.ready) return
      ws.send(JSON.stringify({ t: 'ping', ts: Date.now() }))
      const gen = this.gen
      clearTimeout(this.pongDeadline)
      this.pongDeadline = window.setTimeout(() => this.giveUp(gen), 2500)
      return
    }
    if (ws?.readyState === WebSocket.CONNECTING) return
    this.attempt = 0
    this.open()
  }

  private onVisible = () => {
    if (document.visibilityState === 'visible') this.wake()
  }

  private onOffline = () => {
    if (!this.stopped) this.setStatus('offline')
  }
}
