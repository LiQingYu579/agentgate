import { ArrowUp, Folder, GitBranch, History, ListChecks, MessageSquare, PanelLeft, Search, Server, SquarePen, Terminal, GitPullRequest } from 'lucide'
import { api, type LeadOptions, type WorkbenchTask } from './api'
import { h, mount } from './dom'
import { brand, icon } from './workspace'
import { taskListStatus } from './tasks'
import { watchChats } from './chat'
import './start.css'

type Guard = <T>(request: Promise<T>) => Promise<T>

type Draft = { text: string; key?: string; signature?: string; pending?: boolean; task?: number }
const drafts = new Map<string, Draft>()
let lastProject = ''
const savedBranches = new Map<string, string>()
export function clearStartDrafts() {
  drafts.clear()
  savedBranches.clear()
  lastProject = ''
}

export function startView(guard: Guard, go: (path: string) => void, signal: AbortSignal, composeOnly = false) {
  const root = h('main', { class: 'studio' })
  const history = h('nav', { class: 'recents', 'aria-label': '最近会话' })
  const search = h('input', { type: 'search', placeholder: '搜索项目和会话', 'aria-label': '搜索项目和会话' })
  const note = h('textarea', { rows: 4, required: true, maxLength: 3000, placeholder: '给 Codex 布置开发任务…', 'aria-label': '任务要求' })
  const menu = h('button', { title: '切换侧栏', 'aria-label': '切换侧栏', onclick: () => root.classList.toggle('expanded') }, icon(PanelLeft))
  const sidebar = h('aside', {}, brand(),
    h('label', { class: 'find-field' }, icon(Search), search),
    h('button', { class: 'new-thread', onclick: () => {
      root.classList.remove('expanded')
      note.focus()
    } }, icon(SquarePen), '新对话'),
    h('a', { href: '#/board' }, icon(ListChecks), '任务看板'),
    h('h2', {}, icon(History), '最近会话'), history,
    h('a', { href: '#/hosts' }, icon(Server), '远程主机'))
  const actions = h('section', { class: 'inbox' })
  const composer = h('div', { class: 'start-box' }, '正在读取项目…')
  const main = h('section', { class: 'desk' },
    h('header', {}, menu, h('strong', {}, '新对话'), h('span', { class: 'spacer' }),
      h('a', { href: '#/board' }, icon(ListChecks), '任务看板')),
    h('div', { class: 'canvas' }, h('h1', {}, icon(Terminal), '开始工作'), composer, actions))
  root.append(sidebar, main)
  if (!composeOnly) signal.addEventListener('abort', watchChats(history, guard))
  search.oninput = () => {
    for (const row of history.querySelectorAll('a')) {
      row.hidden = !row.textContent?.toLowerCase().includes(search.value.trim().toLowerCase())
    }
  }
  let previous = ''
  async function refresh() {
    try {
      const list = await guard(api.tasks(signal))
      const key = JSON.stringify(list)
      if (signal.aborted || previous === key) return
      previous = key
      const live = list.filter(t => !t.archived_at)
      const pending = live.filter(t => taskListStatus(t).group === 'action')
      const link = (task: WorkbenchTask) => '#/tasks/' + task.id
      mount(history, ...live.map(t => h('a', {
        href: link(t) + (t.chat ? '/chat' : ''), title: t.title,
        'data-chat': t.chat && t.latest?.kind !== 'approved' ? String(t.id) : undefined,
      }, icon(t.chat ? MessageSquare : ListChecks), h('span', {},
        h('small', {}, t.project || t.lead.name, ' · #' + t.id), h('strong', {}, t.title)))))
      search.dispatchEvent(new Event('input'))
      const running = live.filter(t => taskListStatus(t).group === 'working')
      const group = (name: string, tasks: WorkbenchTask[], shape: typeof Terminal) =>
        h('section', {}, h('h2', {}, icon(shape), name + ' · ' + tasks.length),
          ...tasks.map(t => h('a', { href: link(t), title: t.title },
            h('span', {}, h('small', {}, t.project || t.lead.name, ' · #' + t.id), h('strong', {}, t.title)),
            h('small', {}, taskListStatus(t).label))))
      mount(actions, group('等你处理', pending, GitPullRequest), group('进行中', running, Terminal))
    } catch (err) {
      previous = ''
      if (!signal.aborted) mount(actions, h('p', { class: 'error' }, String(err)))
    } finally {
      if (!signal.aborted) timer = window.setTimeout(refresh, 8000)
    }
  }
  let timer = 0
  signal.addEventListener('abort', () => clearTimeout(timer))
  if (!composeOnly) void refresh()

  async function load() {
    try {
      const host = (await guard(api.hosts())).find(item => item.task_automatic)
      if (!host) {
        if (composeOnly) {
          mount(composer, h('p', { class: 'hint' }, '当前没有可派工的主机。'))
          return
        }
        mount(composer, h('a', { href: '#/hosts' }, icon(Server), '连接开发主机'),
          h('a', { href: '#/board' }, icon(Terminal), '绑定已有终端'))
        return
      }
      const options = await guard(api.leadOptions(host.id))
      if (!signal.aborted) render(host.id, options)
    } catch (err) {
      if (!signal.aborted) mount(composer, h('p', { class: 'error' }, String(err)), h('button', { onclick: load }, '重新读取'))
    }
  }
  function render(host: number, options: LeadOptions) {
    const { projects, models } = options
    if (!models?.length) throw Error('请检查主机上的 Codex 登录状态')
    const field = (title: string) => h('select', { title, 'aria-label': title, required: true })
    const project = field('项目')
    const target = field('目标分支')
    const model = field('主做模型')
    const effort = field('推理强度')
    const reviewer = field('评审方式')
    reviewer.append(new Option('人工评审', 'manual'), new Option('Codex 评审', 'codex'))
    const reviewModel = field('评审模型')
    const reviewEffort = field('评审推理强度')
    const limit = field('自动返工')
    const advanced = h('div', {class:'team-settings'})
    if (composeOnly) {
      reviewer.value = 'codex'
      if (options.claude_review) reviewer.append(new Option('Claude Code 评审', 'claude'))
      for (const m of models) reviewModel.append(new Option(m.model, m.model, false, m.isDefault))
      const syncReview = () => {
        const m = models.find(item => item.model === reviewModel.value)
        mount(reviewEffort, ...(m?.efforts ?? []).map(e => new Option(e, e, false, e === m?.defaultReasoningEffort)))
      }
      reviewModel.onchange = syncReview
      syncReview()
      for (const value of [0,1,2]) limit.append(new Option(value ? '最多 ' + value + ' 轮' : '关闭',String(value)))
      const settings = h('div', {class:'team-settings'},h('label',{},'评审模型',reviewModel),h('label',{},'评审强度',reviewEffort),h('label',{},'自动返工',limit))
      const notice = h('small', {hidden:true},'交付说明和代码差异将发送给 Anthropic 评审。')
      reviewer.onchange = () => {
        settings.hidden = reviewer.value !== 'codex'
        notice.hidden = reviewer.value !== 'claude'
        if (settings.hidden) limit.value = '0'
      }
      advanced.append(h('label',{},'主做 · Codex',model),h('label',{},'推理强度',effort),h('label',{},'评审方式',reviewer),settings,notice)
    }
    for (const item of models) model.append(new Option(item.model, item.model, false, item.isDefault))
    const syncModel = () => {
      const item = models.find(m => m.model === model.value)
      mount(effort, ...(item?.efforts ?? []).map(e => new Option(e, e, false, e === item?.defaultReasoningEffort)))
    }
    model.onchange = syncModel
    syncModel()
    for (const p of projects ?? []) project.append(new Option(p.name, p.id))
    if (projects?.some(p => p.id === lastProject)) project.value = lastProject
    const selected = () => projects?.find(p => p.id === project.value)
    const status = h('div', { role: 'status' })
    const send = h('button', { type: 'submit', title: '创建独立任务并派工', 'aria-label': '创建独立任务并派工' }, icon(ArrowUp))
    if (composeOnly) send.append('启动协作')
    let draft: Draft
    const syncDraft = () => {
      const name = project.value || options.project
      savedBranches.set(name, target.value)
      const slot = JSON.stringify([host, name, target.value])
      draft = drafts.get(slot) ?? { text: '' }
      drafts.set(slot, draft)
      note.value = draft.text
      note.readOnly = !!draft.task || !!draft.pending
      send.disabled = note.readOnly || (!!projects && !target.value)
      status.textContent = draft.pending ? '正在确认派工状态…' : ''
      if (draft.task && !draft.pending) {
        status.append(h('a', { href: '#/tasks/' + draft.task }, '打开任务 #' + draft.task + ' 核对派工'),
          h('button', { type: 'button', onclick: () => {
            drafts.delete(slot)
            syncDraft()
            note.focus()
          } }, icon(SquarePen), '另开新对话'))
      }
    }
    note.oninput = () => { draft.text = note.value }
    target.onchange = syncDraft
    const syncProject = () => {
      lastProject = project.value
      const branches = selected()?.branches ?? []
      mount(target, ...branches.map(b => new Option(b.name, b.name)))
      const saved = savedBranches.get(project.value)
      if (branches.some(b => b.name === saved)) target.value = saved!
      syncDraft()
      if (projects && !branches.length) status.textContent = '没有可用分支'
    }
    project.onchange = syncProject
    syncProject()
    const form = h('form', {}, h('div', { class: 'context-bar' }, icon(Folder), projects ? project : options.project,
      projects ? icon(GitBranch) : null, projects ? target : null),
      ...(composeOnly ? [advanced,note,send] : [h('div', { class: 'prompt' }, note, h('footer', {}, model, effort, reviewer, send))]), status)
    mount(composer, form)
    form.onsubmit = async event => {
      event.preventDefault()
      const text = note.value.trim()
      const branch = selected()?.branches.find(b => b.name === target.value)
      if (!text || send.disabled || (projects && !branch)) return
      const data = {
        title: Array.from(text.replace(/\s+/g, ' ')).slice(0, 80).join(''),
        model: model.value, effort: effort.value, source: 0,
        ...(branch ? { project_id: project.value, target: branch.name, base: branch.head } : {}),
        ...(reviewer.value === 'manual' ? { review_agent: 'manual' as const }
          : reviewer.value === 'claude' ? {review_agent:'claude' as const}
          : composeOnly ? {review_agent:'codex' as const,review_model:reviewModel.value,review_effort:reviewEffort.value,rework_limit:Number(limit.value)} : {}),
      }
      const request = JSON.stringify([data, text])
      if (draft.signature !== request || !draft.key) {
        draft.key = Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join('')
        draft.signature = request
      }
      draft.pending = true
      const controls = [project, target, model, effort, reviewer, reviewModel,reviewEffort,limit,note,send]
      controls.forEach(control => { control.disabled = true })
      status.textContent = '正在创建独立工作目录…'
      let id = 0
      try {
        const task = await guard(api.launch(host, { ...data, key: draft.key }))
        id = task.id
        draft.task = id
        if (signal.aborted) return
        status.textContent = '正在连接 Codex…'
        let lead = await guard(api.leadStatus(id))
        for (let i = 0; i < 4 && !signal.aborted && !lead.thread; i++) {
          await new Promise(resolve => setTimeout(resolve, 1500))
          if (signal.aborted) return
          lead = await guard(api.leadStatus(id))
        }
        if (signal.aborted) return
        if (!lead.thread || !['ready', 'busy'].includes(lead.state)) throw Error(lead.detail)
        status.textContent = '正在派工…'
        await guard(api.dispatchTask(id, text, lead.thread))
        draft.text = ''
        draft.task = undefined
        draft.key = undefined
        if (!signal.aborted) go('#/tasks/' + id + '/chat')
      } catch (err) {
        if (signal.aborted) return
        if (id) {
          draft.pending = false
          syncDraft()
        }
        controls.forEach(control => { control.disabled = false })
        send.disabled = !!id
        status.prepend(String(err))
      } finally {
        draft.pending = false
        if (signal.aborted) window.dispatchEvent(new Event('launchsettled'))
      }
    }
    window.addEventListener('launchsettled', syncDraft, { signal })
  }
  void load()
  return composeOnly ? composer : root
}
