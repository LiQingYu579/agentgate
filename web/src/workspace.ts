import { api } from './api'
import { h, mount } from './dom'
import { submissionDiffView } from './task-diff'

export function attachWorkspace(root: HTMLElement, id: number, guard: <T>(p: Promise<T>) => Promise<T>) {
  const controller = new AbortController()
  const signal = controller.signal
  const body = h('div', {}, '加载中…')
  const reload = h('button', { class: 'secondary', onclick: refresh }, '刷新')
  const pane = h('aside', { class: 'changes' },
    h('header', {}, h('h2', {}, '交付变更'), reload), body,
    h('a', { href: '#/tasks/' + id }, '进入任务详情与评审 →'))
  const nav = h('nav', { class: 'workspace-nav', 'aria-label': '工作区' })
  root.dataset.pane = 'chat'
  for (const [key, text] of [['sessions', '会话'], ['chat', '聊天'], ['changes', '变更']]) {
    const tab = h('button', { 'aria-pressed': String(key === 'chat') }, text)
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
