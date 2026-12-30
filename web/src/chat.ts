import { api, ApiError, type ChatPage, type ChatMessage } from './api'
import { h, mount } from './dom'
import { copyInBrowser } from './terminal'
import { Copy, createElement } from 'lucide'

type Guard = <T>(request: Promise<T>) => Promise<T>
type State = {
  draft: string
  top: number
  follow: boolean
  seen?: string
  latest?: string
  page?: ChatPage
  sending?: boolean
  waiting?: string
  error?: string
  onReceipt?: () => void
}

// Keep text only for this signed-in tab. Late responses belong to the state
// captured at request time, never to whichever tab is currently selected.
const chats = new Map<number, State>()
export function clearChats() { chats.clear() }

function state(id: number) {
  if (!chats.has(id)) chats.set(id, { draft: '', top: 0, follow: true })
  return chats.get(id)!
}

function unread(s: State) { return !!s.latest && s.latest !== s.seen }

export function watchChats(root: HTMLElement, guard: Guard) {
  const controller = new AbortController()
  let start = 0
  function links() {
    return Array.from(root.querySelectorAll<HTMLAnchorElement>('[data-chat]'))
  }
  function mark(a: HTMLAnchorElement, s: State) {
    if (a.classList.toggle('unread', unread(s)) !== a.hasAttribute('data-unread')) {
      a.toggleAttribute('data-unread', unread(s))
      root.dispatchEvent(new Event('chatreadchange'))
    }
    a.setAttribute('aria-label', a.textContent + (unread(s) ? '，有新回复' : ''))
  }
  async function tick() {
    if (!root.isConnected || controller.signal.aborted) return
    const all = links()
    for (const a of all) mark(a, state(Number(a.dataset.chat)))
    if (!document.hidden && all.length) {
      const group = all.slice(start, start + 3)
      start = start + 3 >= all.length ? 0 : start + 3
      await Promise.all(group.map(async a => {
        const id = Number(a.dataset.chat), s = state(id)
        try {
          const info = await guard(api.chat(id, controller.signal, '', true))
          if (!a.isConnected || controller.signal.aborted || (s.page && s.page.thread !== info.thread)) return
          if (info.read) s.seen = info.reply
          s.latest = info.reply
          mark(a, s)
        } catch { /* Offline tasks can still be opened in the terminal. */ }
      }))
    }
    if (root.isConnected && !controller.signal.aborted) setTimeout(tick, all.length ? 6500 : 1500)
  }
  setTimeout(tick, 200)
  return () => controller.abort()
}

// Keep already loaded history when the sliding window advances. A gap
// (more than a page while away) must be filled via the new cursor.
export function mergeChat(old: ChatPage | undefined, page: ChatPage): ChatPage {
  if (!old || old.thread !== page.thread || !page.cursor) return page
  const first = page.messages[0]?.id
  const index = old.messages.findIndex(m => m.id === first)
  if (index < 0) return page
  return { ...page, cursor: old.cursor, messages: [...old.messages.slice(0, index), ...page.messages] }
}

function bubble(m: ChatMessage) {
  const parts: (string | HTMLElement)[] = []
  let start = 0
  const fences = /^```([^\r\n`]*)\r?\n([\s\S]*?)^```[ \t]*\r?$/gm
  for (const match of m.text.matchAll(fences)) {
    const code = match[2]
    const feedback = h('small', { role: 'status' })
    const copy = h('button', { title: '复制代码', 'aria-label': '复制代码' }, createElement(Copy, { width: '15', height: '15' }))
    copy.onclick = async () => {
      try {
        await navigator.clipboard.writeText(code)
        feedback.textContent = '已复制'
      } catch {
        feedback.textContent = copyInBrowser(code) ? '已复制' : '请手动选择代码复制'
      }
    }
    parts.push(m.text.slice(start, match.index), h('section', { class: 'code-sample' },
      h('header', {}, match[1].trim(), feedback, copy), h('pre', {}, h('code', {}, code))))
    start = match.index! + match[0].length
  }
  parts.push(m.text.slice(start))
  return h('article', { class: 'chat-message ' + m.role },
    h('strong', {}, m.role === 'user' ? '你' : '主做 Codex'), h('div', {}, ...parts))
}

export function chatView(id: number, guard: Guard) {
  const s = state(id)
  const controller = new AbortController(), signal = controller.signal
  const strip = h('nav', { class: 'chat-strip', 'aria-label': '切换任务' })
  const title = h('a', { href: `#/tasks/${id}` }, `任务 #${id}`)
  const terminal = h('a', { hidden: true }, '原终端')
  const status = h('span', { class: 'hint', role: 'status' }, '正在核对主做对话…')
  const error = h('div', { class: 'error', role: 'alert', hidden: true })
  const input = h('textarea', { rows: 2, value: s.draft, maxLength: 6000,
    placeholder: '给主做补充要求或提问', 'aria-label': '给主做发消息',
    oninput: () => { s.draft = input.value; buttons() } })
  const send = h('button', { type: 'submit', disabled: true }, '发送')
  const older = h('button', { class: 'secondary', hidden: true, onclick: previous }, '加载更早的消息')
  const messages = h('div', { class: 'chat-messages' })
  const log = h('section', { class: 'chat-log', 'aria-label': '对话记录' }, older, messages)
  const jump = h('button', { class: 'secondary chat-jump', hidden: true, onclick: () => {
    log.scrollTop = log.scrollHeight
    remember()
  } }, '回到最新 ↓')
  const root = h('main', { class: 'chat-page' },
    h('header', { class: 'chat-head' }, h('a', { href: '#/tasks' }, '← 任务列表'), title, terminal),
    strip, log, jump,
    h('form', { class: 'chat-compose', onsubmit: submit }, status, error,
      h('div', {}, input, send)))
  let ready = false, done = false, loading = false, first = true, timer = 0, initialized = false
  const stopWatch = watchChats(strip, guard)

  function buttons() {
    const allowed = ready && !done && !s.sending && !s.waiting && s.page?.status === 'idle' && !!s.page.last
    send.disabled = !allowed || !s.draft.trim()
    input.readOnly = done || !!s.sending
    send.textContent = s.sending ? '发送中' : '发送'
    error.hidden = !s.error
    error.textContent = s.error || ''
    if (ready && s.page) {
      const label = done ? '已通过，只读' : s.sending || s.waiting ? '等待主做接收' :
        s.page.status === 'idle' ? '可以发送' : '主做处理中，可先写草稿'
      status.textContent = `${label} · 对话 ${s.page.thread.slice(-8)}`
    }
  }

  let marking = false
  async function acknowledge() {
    const page = s.page
    if (!page?.reply || marking || !s.follow || document.hidden || !document.hasFocus?.() ||
        !ready || signal.aborted || !unread(s) || !log.clientHeight || getComputedStyle(log).visibility === 'hidden') return
    marking = true
    try {
      await guard(api.markChatRead(id, page.thread, page.reply))
      if (!signal.aborted && s.latest === page.reply) s.seen = page.reply
    } catch { /* Retry after the next successful chat refresh. */ }
    finally { marking = false }
  }
  window.addEventListener('focus', acknowledge, { signal })
  function remember() {
    s.top = log.scrollTop
    s.follow = log.scrollHeight - log.clientHeight - s.top < 32
    void acknowledge()
    jump.hidden = s.follow
    jump.textContent = unread(s) ? '有新回复 ↓' : '回到最新 ↓'
  }
  log.addEventListener('scroll', remember)

  function draw(page: ChatPage, prepend = false) {
    const height = log.scrollHeight
    const changed = first || JSON.stringify(page.messages) !== JSON.stringify(s.page?.messages)
    s.page = page
    s.latest = page.reply
    if (page.read) s.seen = page.reply
    older.hidden = !page.cursor
    if (changed) mount(messages, ...page.messages.map(bubble))
    if (prepend) log.scrollTop += log.scrollHeight - height
    else if (changed) log.scrollTop = s.follow ? log.scrollHeight : s.top
    remember()
    first = false
    buttons()
  }

  async function previous() {
    const page = s.page
    if (!page?.cursor || loading) return
    loading = older.disabled = true
    window.clearTimeout(timer)
    try {
      const part = await guard(api.chat(id, signal, page.cursor))
      if (signal.aborted || part.thread !== page.thread) return
      const ids = new Set(page.messages.map(m => m.id))
      draw({ ...page, cursor: part.cursor, messages: [...part.messages.filter(m => !ids.has(m.id)), ...page.messages] }, true)
    } catch (e) {
      if (!signal.aborted) { s.error = (e as Error).message; buttons() }
    } finally {
      loading = older.disabled = false
      if (!signal.aborted) timer = window.setTimeout(refresh, 3000)
    }
  }

  async function refresh() {
    window.clearTimeout(timer)
    if (signal.aborted || !initialized || loading) return
    if (!document.hidden && !s.sending) {
      loading = true
      try {
        const page = await guard(api.chat(id, signal))
        if (signal.aborted) return
        if (s.page && s.page.thread !== page.thread) throw Error('收件对话已变化，请回任务页核对')
        done ||= Boolean(page.approved)
        if (s.waiting && page.last !== s.waiting) s.waiting = undefined
        ready = true
        draw(mergeChat(s.page, page))
      } catch (e) {
        if (signal.aborted) return
        ready = false
        status.textContent = (e as Error).message + ' · 将自动重试'
        buttons()
      } finally { loading = false }
    }
    if (!signal.aborted) timer = window.setTimeout(refresh, done ? 15000 : 3000)
  }

  async function submit(e: Event) {
    e.preventDefault()
    const page = s.page
    if (signal.aborted || send.disabled || !page || s.sending) return
    const text = s.draft.trim()
    const key = Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join('')
    s.sending = true
    s.error = ''
    buttons()
    try {
      await guard(api.sendChat(id, { thread: page.thread, after: page.last, text, key }))
      s.waiting = page.last
      s.draft = ''
      s.follow = true
    } catch (e) {
      s.error = e instanceof ApiError ? e.message : '未收到回执，请先核对原终端。不会自动重发。'
    } finally {
      s.sending = false
      s.onReceipt?.()
    }
  }

  async function tasks() {
    try {
      const list = await guard(api.tasks(signal))
      if (signal.aborted) return
      const task = list.find(t => t.id === id)
      if (!task?.chat || !task.host_id) throw Error('请先在任务页给独立主做派工')
      done = task.latest?.kind === 'approved'
      title.textContent = task.title + ' · 详情'
      terminal.href = `#/term/${task.host_id}/${encodeURIComponent(task.lead.name)}?task=${id}&role=lead&from=chat`
      terminal.hidden = false
      mount(strip, h('h2', {}, '项目与会话'), ...list.filter(t => t.chat && !t.archived_at || t.id === id).map(t =>
        h('a', { href: `#/tasks/${t.id}/chat`, 'aria-current': t.id === id ? 'page' : undefined,
          'data-chat': t.id === id || t.latest?.kind === 'approved' ? undefined : String(t.id) },
          h('small', {}, t.project || '任务', ' · #' + t.id), h('span', {}, t.title))))
      strip.querySelector<HTMLElement>('[aria-current]')?.scrollIntoView({ inline: 'nearest', block: 'nearest' })
      initialized = true
      if (s.page) draw(s.page)
      void refresh()
    } catch (e) {
      if (!signal.aborted) {
        status.textContent = (e as Error).message
        if (!(e instanceof ApiError) || e.status >= 500) timer = window.setTimeout(tasks, 5000)
      }
    }
  }
  function resize() {
    root.style.height = (window.visualViewport?.height || window.innerHeight) + 'px'
    if (s.follow) log.scrollTop = log.scrollHeight
  }
  resize()
  s.onReceipt = () => { input.value = s.draft; buttons(); if (initialized) void refresh() }
  window.visualViewport?.addEventListener('resize', resize)
  const wake = () => {
    if (!document.hidden && !loading && initialized) void refresh()
  }
  document.addEventListener('visibilitychange', wake, { signal })
  window.addEventListener('online', wake, { signal })
  window.addEventListener('pageshow', wake, { signal })
  buttons()
  void tasks()
  return { root, dispose() {
    s.onReceipt = undefined
    controller.abort()
    stopWatch()
    clearTimeout(timer)
    window.visualViewport?.removeEventListener('resize', resize)
  } }
}
