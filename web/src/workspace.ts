import { api } from './api'
import { h, mount } from './dom'
import { submissionDiffView } from './task-diff'
import { createElement, ArrowUp, PanelLeft, PanelRight, Search, Layers, SquareTerminal, RefreshCw,
  MessageSquare, Files, Server, GitPullRequest, Inbox, Clock, Archive, CheckCircle, Plus, ListChecks } from 'lucide'

export function icon(shape: typeof Search) {
  return createElement(shape, { width: '16', height: '16', 'stroke-width': '1.7', 'aria-hidden': 'true' })
}

export function brand() {
  return h('strong', { class: 'brand' }, icon(Layers), 'AgentGate')
}

export function decorateBoard(root: HTMLElement) {
  const header = root.querySelector('header')!
  header.prepend(h('a', { href: '#/tasks', class: 'task-link' }, icon(Layers), '工作区'))
  const hosts = header.querySelector('a[href="#/hosts"]')!
  hosts.replaceChildren(icon(Server), '主机')
  header.prepend(brand())
  const filters = root.querySelectorAll('.task-filters button')
  const shapes = [ListChecks, Inbox, GitPullRequest, Clock, CheckCircle, Archive]
  filters.forEach((item, i) => item.prepend(icon(shapes[i])))
  const search = root.querySelector('input[type=search]')!
  const field = h('label', { class: 'find-field' }, icon(Search))
  search.replaceWith(field)
  field.append(search)
  root.querySelector('summary')!.prepend(icon(Plus))
}

export function attachWorkspace(root: HTMLElement, id: number, guard: <T>(p: Promise<T>) => Promise<T>) {
  const controller = new AbortController()
  const signal = controller.signal
  const head = root.querySelector('.chat-head')!
  const strip = root.querySelector('.chat-strip')!
  const back = head.querySelector('a')!
  back.replaceChildren(icon(Plus), '新对话')
  head.querySelector('a:last-child')!.prepend(icon(SquareTerminal))
  const input = h('input', { type: 'search', placeholder: '搜索项目或会话', 'aria-label': '搜索项目或会话' })
  const sessions = h('aside', { class: 'sessions' }, brand(), h('label', { class: 'find-field' }, icon(Search), input))
  strip.replaceWith(sessions)
  sessions.append(strip)
  input.oninput = () => {
    for (const link of strip.querySelectorAll('a')) {
      link.hidden = !link.textContent?.toLowerCase().includes(input.value.trim().toLowerCase())
    }
  }
  function toggle(side: string, label: string, shape: typeof Search) {
    const button = h('button', { class: 'panel-toggle', title: label, 'aria-label': label, 'aria-expanded': 'true' }, icon(shape))
    button.onclick = () => {
      const closed = root.classList.toggle('hide-' + side)
      button.setAttribute('aria-expanded', String(!closed))
      if (!closed && side === 'changes') void refresh()
    }
    return button
  }
  head.prepend(toggle('sessions', '切换会话栏', PanelLeft))
  head.append(toggle('changes', '切换变更栏', PanelRight))
  const send = root.querySelector<HTMLButtonElement>('button[type=submit]')!
  send.setAttribute('aria-label', '发送')
  send.title = '发送'
  send.after(icon(ArrowUp))
  const body = h('div', {}, '加载中…')
  const reload = h('button', { class: 'secondary', onclick: refresh, title: '刷新变更', 'aria-label': '刷新变更' }, icon(RefreshCw))
  const pane = h('aside', { class: 'changes' },
    h('header', {}, h('h2', {}, '交付变更'), reload), body,
    h('a', { href: '#/tasks/' + id }, '进入任务详情与评审 →'))
  const nav = h('nav', { class: 'workspace-nav', 'aria-label': '工作区' })
  root.dataset.pane = 'chat'
  for (const [key, text] of [['sessions', '会话'], ['chat', '聊天'], ['changes', '变更']]) {
    const tab = h('button', { 'aria-pressed': String(key === 'chat') }, text)
    tab.prepend(icon(key === 'sessions' ? Layers : key === 'chat' ? MessageSquare : Files))
    tab.onclick = () => {
      root.dataset.pane = key
      for (const item of nav.children) item.setAttribute('aria-pressed', String(item === tab))
      if (key === 'changes') void refresh()
    }
    nav.append(tab)
  }
  root.append(pane, nav)
  let revision = ''
  async function refresh() {
    if (reload.disabled || signal.aborted) return
    reload.disabled = true
    try {
      const task = await guard(api.task(id, signal))
      if (signal.aborted) return
      const event = task.history.find(item => item.kind === 'submit')
      const key = String(event?.id ?? 0)
      if (revision === key) return
      revision = key
      const info = h('p', {}, [task.project, task.target, event?.revision.slice(0, 10)].filter(Boolean).join(' · '))
      if (!event) {
        mount(body, info, h('p', { class: 'hint' }, '等待主做提交变更'))
        return
      }
      const panel = submissionDiffView(id, event.id, guard, () => undefined)
      mount(body, info, panel.element)
      panel.element.open = true
    } catch (err) {
      revision = ''
      if (!signal.aborted) mount(body, h('p', { class: 'error' }, (err as Error).message))
    } finally {
      reload.disabled = false
    }
  }
  const tick = () => {
    if (!document.hidden && pane.clientWidth) void refresh()
  }
  tick()
  const timer = window.setInterval(tick, 15000)
  document.addEventListener('visibilitychange', tick, { signal })
  return () => { controller.abort(); clearInterval(timer) }
}
