// connection.ts：让浏览器和网关之间的终端连接"断了能自己接回来"。
//
// 手机锁屏几秒钟浏览器就会断开 WebSocket，所以重连是常态，不是意外。
// 每次重连，网关都会重新执行 tmux new-session -A 接回同一个会话，
// tmux 会把当前屏幕完整重画一遍，所以我们只需要先清屏再接收即可。

export type Status = 'connecting' | 'open' | 'reconnecting' | 'offline' | 'ended' | 'error'

export interface Handlers {
  onData(data: Uint8Array): void
  onReady(): void // 网关已经接上 tmux（每次重连都会触发）
  onStatus(s: Status, detail?: string): void
  onLatency?(ms: number): void
}

const PING_EVERY = 20_000
const PONG_TIMEOUT = 8_000

export class TermConnection {
  private ws: WebSocket | null = null
  private gen = 0 // 每建一条新连接加一，旧连接迟到的回调直接忽略
  private attempt = 0
  private timer: number | undefined
  private pingTimer: number | undefined
  private pongDeadline: number | undefined
  private stopped = false
  status: Status = 'connecting'

  constructor(
    private hostId: number,
    private session: string,
    private size: () => { cols: number; rows: number },
    private h: Handlers,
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

  // 键盘输入：以二进制帧发送 UTF-8 字节。断线期间的输入直接丢弃，
  // 以免重连后在不知道屏幕状态的情况下执行（第二阶段再做"安全补发"）。
  send(data: string | Uint8Array) {
    if (this.status !== 'open' || this.ws?.readyState !== WebSocket.OPEN) return false
    this.ws.send(typeof data === 'string' ? new TextEncoder().encode(data) : data)
    return true
  }

  resize(cols: number, rows: number) {
    if (this.ws?.readyState === WebSocket.OPEN) this.ws.send(JSON.stringify({ t: 'resize', cols, rows }))
  }

  // 用户手动点"重试"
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
    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:'
    const q = new URLSearchParams({ session: this.session, cols: String(cols), rows: String(rows) })
    const ws = new WebSocket(`${proto}//${location.host}/api/hosts/${this.hostId}/terminal?${q}`)
    ws.binaryType = 'arraybuffer'
    this.ws = ws
    this.setStatus(this.attempt === 0 ? 'connecting' : 'reconnecting')

    ws.onmessage = (e) => {
      if (gen !== this.gen) return
      if (typeof e.data !== 'string') {
        this.h.onData(new Uint8Array(e.data as ArrayBuffer))
        return
      }
      const m = JSON.parse(e.data)
      switch (m.t) {
        case 'ready': {
          this.attempt = 0
          this.setStatus('open')
          this.h.onReady()
          // 连上的这段时间窗口大小可能变了，再报一次
          const s = this.size()
          this.resize(s.cols, s.rows)
          this.startPing(ws, gen)
          break
        }
        case 'pong':
          clearTimeout(this.pongDeadline)
          this.h.onLatency?.(Math.max(0, Date.now() - m.ts))
          break
        case 'exit':
          // tmux 退出或被 detach：这是正常结束，不再自动重连
          this.stopped = true
          this.drop()
          this.setStatus('ended', `会话已结束（退出码 ${m.code}）`)
          break
        case 'error':
          // 连接主机失败（密码错、指纹变了等）：自动重连没有意义，等用户处理
          this.stopped = true
          this.drop()
          this.setStatus('error', m.message)
          break
      }
    }

    ws.onclose = (ev) => {
      if (gen !== this.gen) return
      this.ws = null
      clearInterval(this.pingTimer)
      if (this.stopped) return
      // 握手阶段就被拒绝且是第一次：很可能是登录过期（401），去检查一下
      if (ev.code === 1006 && this.attempt === 0) void this.checkLogin()
      this.scheduleReconnect()
    }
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

  // 指数退避：0.5s、1s、2s……最多 15s，再加随机抖动，避免很多标签页同时冲上来。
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

  // 心跳：定期 ping，收不到 pong 就认为连接已死（常见于切换 Wi-Fi/4G），主动重连。
  private startPing(ws: WebSocket, gen: number) {
    clearInterval(this.pingTimer)
    const ping = () => {
      if (gen !== this.gen || ws.readyState !== WebSocket.OPEN) return
      ws.send(JSON.stringify({ t: 'ping', ts: Date.now() }))
      clearTimeout(this.pongDeadline)
      this.pongDeadline = window.setTimeout(() => {
        if (gen === this.gen) ws.close()
      }, PONG_TIMEOUT)
    }
    ping()
    this.pingTimer = window.setInterval(ping, PING_EVERY)
  }

  // 页面回到前台或网络恢复：如果连接不在了，立刻重连，不用等退避计时器。
  private wake = () => {
    if (this.stopped) return
    if (this.ws?.readyState === WebSocket.OPEN) {
      // 连接看起来还在，但可能已经死了：发个 ping 探一下
      this.ws.send(JSON.stringify({ t: 'ping', ts: Date.now() }))
      const gen = this.gen
      const ws = this.ws
      clearTimeout(this.pongDeadline)
      this.pongDeadline = window.setTimeout(() => {
        if (gen === this.gen) ws.close()
      }, 2500)
      return
    }
    if (this.ws?.readyState === WebSocket.CONNECTING) return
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
