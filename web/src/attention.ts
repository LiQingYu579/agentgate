import { api, ApiError, type Waiting } from './api'
import { h, mount } from './dom'

const REASONS: Record<Waiting['kind'], string> = {
  permission: '等待确认权限',
  question: '等待回答问题',
  auth: '等待登录',
}

export function attentionView(hostName: (id: number) => string, onExpired: () => void) {
  const summary = h('p', { class: 'hint attention-summary', role: 'status' }, '正在检查…')
  const rows = h('div', { class: 'list attention-list' })
  const root = h('section', { class: 'card attention', 'aria-labelledby': 'attention-title' },
    h('h2', { id: 'attention-title' }, '等我回复'), summary, rows)
  const controller = new AbortController()
  let latest: Waiting[] | null = null
  let timer: number | undefined
  let running = false
  let fingerprint = ''

  const render = () => {
    if (!latest) return
    const labels = latest.map((item) => hostName(item.host_id))
    const signature = JSON.stringify([latest, labels])
    if (fingerprint === signature) return
    fingerprint = signature
    summary.textContent = latest.length ? `${latest.length} 个 Codex 窗格需要你` : '目前没有待处理的 Codex 会话。'
    mount(rows, ...latest.map((item, i) =>
      h('div', { class: 'attention-row' },
        h('div', { class: 'attention-details' },
          h('div', { class: 'name' }, item.session),
          h('div', { class: 'hint' }, `${labels[i]} · tmux ${item.window}.${item.index}`),
          h('div', { class: 'attention-reason' }, REASONS[item.kind]),
        ),
        h('a', {
          class: 'attention-open',
          href: `#/term/${item.host_id}/${encodeURIComponent(item.session)}?from=attention` +
            (item.task_id && item.role ? `&task=${item.task_id}&role=${item.role}` : ''),
        }, '接入终端'),
      ),
    ))
  }

  const refresh = async () => {
    clearTimeout(timer)
    if (running || controller.signal.aborted || document.hidden) return
    running = true
    try {
      latest = await api.attention(controller.signal)
      if (!controller.signal.aborted) render()
    } catch (error) {
      if (controller.signal.aborted) return
      if (error instanceof ApiError && error.status === 401) {
        onExpired()
        return
      }
      fingerprint = ''
      latest = null
      mount(rows)
      summary.textContent = '暂时无法获取等待状态，正在重试。'
    } finally {
      running = false
      if (!controller.signal.aborted && !document.hidden) timer = window.setTimeout(refresh, 3000)
    }
  }
  document.addEventListener('visibilitychange', refresh)
  window.addEventListener('online', refresh)
  void refresh()

  return {
    root, render,
    dispose() {
      controller.abort()
      clearTimeout(timer)
      document.removeEventListener('visibilitychange', refresh)
      window.removeEventListener('online', refresh)
    },
  }
}
