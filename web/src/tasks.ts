import { api, ApiError, type Host, type ReviewComment, type ReviewItem, type Task, type TaskDetail, type TaskEvent, type TaskEventKind, type TaskHandoff, type TaskReview, type TaskRole, type TaskSession, type WorkbenchTask } from './api'
import { h, mount } from './dom'
import { formatReviewReport } from './review-report'
import { referenceLabel, submissionDiffView } from './task-diff'
import { launchForm } from './task-launch'
import { archivePanel } from './task-archive'
import { mergeLabel, previewPanel } from './task-merge'
import { watchChats } from './chat'

type Guard = <T>(request: Promise<T>) => Promise<T>

const eventText: Record<TaskEventKind, string> = {
  submit: '提交评审',
  changes_requested: '发回修改',
  approved: '评审通过',
}

const reviewText: Record<TaskReview['state'], string> = {
  queued: '自动评审排队中', running: '自动评审中', completed: '自动评审结果待确认', failed: '自动评审未完成',
}

const handoffText: Record<TaskHandoff['state'], string> = {
  queued: '主做自测排队中', running: '主做自测中', passed: '自测通过，已交给评审',
  failed: '主做自测失败', superseded: '自测已由新的交接取代',
}

function reviewPending(review?: TaskReview) {
  return review?.state === 'queued' || review?.state === 'running'
}

function reviewLabel(state: TaskReview['state'], verdict?: TaskReview['verdict']) {
  if (state !== 'completed') return reviewText[state]
  if (verdict === 'pass') return '评审建议通过 · 等你确认'
  if (verdict === 'changes') return '评审建议修改 · 等你处理'
  return '未验证 · 请人工复核'
}

function stage(task: Task): string {
  switch (task.latest?.kind) {
    case 'submit': return task.latest.review ? reviewLabel(task.latest.review.state, task.latest.review.verdict) : '等评审'
    case 'changes_requested': return '等主做修改'
    case 'approved': return '评审通过'
    default: return '等主做提交'
  }
}

function errorLine() {
  return h('p', { class: 'error', role: 'alert', hidden: true })
}

function showError(line: HTMLElement, err: unknown) {
  line.textContent = err instanceof Error ? err.message : String(err)
  line.hidden = false
}

function heading(back: string, label: string, title: string) {
  return h('header', { class: 'top' }, h('a', { class: 'task-link', href: back }, label), h('h1', {}, title))
}

function field(text: string, input: HTMLElement) {
  return h('label', { class: 'task-field' }, text, input)
}

const workbenchGroups = [
  { id: 'action', title: '等你处理' },
  { id: 'working', title: '进行中' },
  { id: 'done', title: '已完成' },
  { id: 'archived', title: '已归档' },
] as const

export function taskListStatus(task: WorkbenchTask): { group: typeof workbenchGroups[number]['id']; label: string } {
  const kind = task.latest?.kind
  if (task.archived_at) return { group: 'archived', label: task.cleaning ? '清理待核对' : task.cleaned_at ? '已清理目录' : '已归档' }
  const state = task.merge_state
  if (state) return {
    group: state === 'passed' ? 'done' : state === 'unknown' || state === 'failed' ? 'action' : 'working',
    label: mergeLabel[state],
  }
  if (kind === 'approved' && task.target) return { group: 'action', label: '评审通过 · 待核对合并' }
  if (kind === 'approved') return { group: 'done', label: stage(task) }
  if (!task.host_id) return { group: 'action', label: '主机不可用' }
  if (kind === 'submit') {
    const review = task.review_state
    return {
      group: review === 'running' || review === 'queued' ? 'working' : 'action',
      label: review ? reviewLabel(review, task.review_verdict) : '等手动评审',
    }
  }
  if (task.handoff_state) {
    return { group: task.handoff_state === 'failed' ? 'action' : 'working', label: handoffText[task.handoff_state] }
  }
  const delivery = kind === 'changes_requested' ? task.delivery_state : task.dispatch_state
  if (delivery === 'failed' || delivery === 'unknown') {
    return { group: 'action', label: delivery === 'failed' ? '发送失败' : '需核对送达状态' }
  }
  if (delivery === 'pending' || delivery === 'sending') return { group: 'working', label: '等主做接收' }
  if (delivery === 'sent') {
    return { group: 'working', label: kind === 'changes_requested' ? '等主做修改' : '等主做交付' }
  }
  return { group: 'action', label: kind === 'changes_requested' ? '等转达评审意见' : '等派工或提交' }
}

function workbench(tasks: WorkbenchTask[], search: HTMLInputElement, filters: HTMLElement) {
  const entries = tasks.map((task) => ({ task, ...taskListStatus(task) }))
  const sections = workbenchGroups.flatMap(({ id, title }) => {
    const group = entries.filter((entry) => entry.group === id)
    if (group.length === 0) return []
    const rows = h('div', { class: 'list' }, ...group.map(({ task, label }) =>
      h('div', { class: 'task-list-entry' }, h('a', { class: 'row task-row', href: `#/tasks/${task.id}` },
        h('span', { class: 'task-role' }, h('span', { class: 'name' }, h('span', { class: 'task-number' }, '#' + task.id + ' '), task.title),
          projectLabel(task), h('span', { class: 'hint', title: task.lead.name },
            task.lead_model || (task.chat ? 'Codex' : task.lead.name),
            task.latest?.created_at ? ' · ' + new Date(task.latest.created_at * 1000).toLocaleString('zh-CN') : '')),
        h('span', { class: 'workbench-status' }, label)),
      task.chat ? h('a', { class: 'chat-open', 'data-chat': id === 'done' || id === 'archived' ? undefined : String(task.id), href: `#/tasks/${task.id}/chat` }, '聊天') : null)))
    const details = id === 'done' || id === 'archived' ? disclosure(title, 'workbench-' + id, rows) : null
    const heading = details?.querySelector('summary') ?? h('h2')
    const section = h('section', { class: 'workbench-group', 'data-group': id }, details ?? heading, details ? null : rows)
    const items = group.map(({ task, label }, index) => ({
      row: rows.children[index] as HTMLElement,
      number: '#' + task.id,
      text: ['#' + task.id, task.title, task.project, task.target, task.lead.name, task.lead_model, label].join(' ').toLowerCase(),
    }))
    return [{ section, id, title, heading, details, items }]
  })
  const empty = h('p', { class: 'hint', role: 'status' }, '没有匹配的任务。')
  function update() {
    const words = search.value.toLowerCase().split(/\s+/).filter(Boolean)
    const selected = filters.querySelector('[aria-pressed="true"]')?.getAttribute('data-filter') || 'all'
    const counts = new Map<string, number>()
    let total = 0
    let unreadCount = 0
    for (const { section, id, heading, title, details, items } of sections) {
      let count = 0
      for (const { row, text, number } of items) {
        const matches = words.every(word => /^#\d+$/.test(word) ? word === number : text.includes(word))
        const unread = matches && !!row.querySelector('[data-unread]')
        if (matches) count++
        if (unread) unreadCount++
        row.hidden = selected === 'unread' ? !unread : !matches
      }
      total += count
      counts.set(id, count)
      const visible = selected === 'unread' ? items.filter(item => !item.row.hidden).length : count
      section.hidden = !visible || (selected !== 'all' && selected !== 'unread' && selected !== id)
      heading.textContent = title + '（' + visible + '）'
      if (details && !section.hidden && (words.length || selected === id)) details.open = true
    }
    counts.set('all', total)
    counts.set('unread', unreadCount)
    empty.hidden = !!counts.get(selected)
    for (const button of filters.querySelectorAll('button')) {
      button.querySelector('span')!.textContent = String(counts.get(button.dataset.filter!) ?? 0)
    }
  }
  return { nodes: [...sections.map(item => item.section), empty], update }
}

function refreshOnReturn(signal: AbortSignal | undefined, refresh: () => void) {
  if (!signal) return
  const wake = () => { if (!document.hidden) refresh() }
  document.addEventListener('visibilitychange', wake, { signal })
  window.addEventListener('pageshow', wake, { signal })
  window.addEventListener('online', wake, { signal })
}

export function tasksView(guard: Guard, go: (hash: string) => void, signal?: AbortSignal) {
  const err = errorLine()
  const list = h('section', { class: 'list', 'aria-label': '任务列表' })
  const createBody = h('div')
  const stopWatching = watchChats(list, guard)
  signal?.addEventListener('abort', stopWatching)
  const create = disclosure('新建任务', 'create-task', createBody)
  const search = h('input', { type: 'search', placeholder: '搜索任务、编号、项目或分支', 'aria-label': '搜索任务' })
  const filters = h('div', { class: 'task-filters', role: 'group', 'aria-label': '任务状态' })
  let update = () => {}
  list.addEventListener('chatreadchange', () => update())
  for (const { id, title } of [{ id: 'all', title: '全部' }, { id: 'unread', title: '未读' }, ...workbenchGroups]) {
    const button = h('button', { type: 'button', 'data-filter': id, 'aria-pressed': String(id === 'all') }, h('b', {}, title), h('span'))
    button.onclick = () => {
      for (const item of filters.children) item.setAttribute('aria-pressed', String(item === button))
      update()
    }
    filters.append(button)
  }
  search.addEventListener('input', () => update())
  const sync = h('span', { class: 'hint sync-time' }, '正在加载…')
  let lastSync = ''
  const header = heading('#/hosts', '← 主机', '任务')
  header.append(h('span', { class: 'spacer' }), sync)
  const board = h('div', { class: 'task-board', hidden: true }, filters, h('div', { class: 'list' }, search, list))
  const root = h('div', { class: 'page task-page' }, header, err,
    h('section', { class: 'card' }, create), board)
  const loadHosts = async () => {
    mount(createBody, h('p', { class: 'hint' }, '正在读取主机…'))
    try {
      const hosts = await guard(api.hosts())
      if (root.isConnected) mount(createBody, newTaskForm(hosts, guard, go))
    } catch (error) {
      const line = errorLine()
      showError(line, error)
      mount(createBody, line, h('button', { type: 'button', class: 'secondary', onclick: loadHosts }, '重试'))
    }
  }
  create.addEventListener('toggle', () => {
    if (create.open && !createBody.hasChildNodes()) void loadHosts()
  })
  let rendered = ''
  let loading = false, again = false
  let timer: ReturnType<typeof setTimeout> | undefined
  const refresh = async () => {
    if (loading) { again = true; return }
    loading = true
    clearTimeout(timer)
    try {
      if (rendered && document.hidden) return
      const tasks = await guard(api.tasks(signal))
      if (signal?.aborted || !root.isConnected) return
      err.hidden = true
      lastSync = new Date().toLocaleTimeString('zh-CN', { hour12: false })
      sync.textContent = tasks.length ? '已同步 ' + lastSync : '还没有任务'
      const key = JSON.stringify(tasks)
      if (key === rendered) return
      if (!rendered && tasks.length === 0) create.open = true
      rendered = key
      const opened = new Set(Array.from(list.querySelectorAll<HTMLDetailsElement>('details[open]'), node => node.dataset.disclosure))
      board.hidden = !tasks.length
      const view = workbench(tasks, search, filters)
      mount(list, ...view.nodes)
      update = view.update
      update()
      for (const node of list.querySelectorAll<HTMLDetailsElement>('details[data-disclosure]')) {
        if (opened.has(node.dataset.disclosure)) node.open = true
      }
    } catch (error) {
      if (signal?.aborted) return
      sync.textContent = lastSync ? '上次同步 ' + lastSync : ''
      showError(err, error)
      if (rendered) err.prepend('刷新失败，当前显示上次结果。')
    } finally {
      loading = false
      if (!signal?.aborted && root.isConnected) {
        timer = setTimeout(() => { if (root.isConnected) void refresh() }, again ? 0 : 5000)
        again = false
      }
    }
  }
  refreshOnReturn(signal, refresh)
  signal?.addEventListener('abort', () => clearTimeout(timer))
  void refresh()
  return root
}

function newTaskForm(hosts: Host[], guard: Guard, go: (hash: string) => void) {
  if (!hosts.length) return h('p', { class: 'hint' }, '请先在「主机」添加一台运行 tmux 的主机。')
  const title = h('input', { required: true, maxLength: 120 })
  const host = h('select', { required: true }, ...hosts.map((item) =>
    h('option', { value: String(item.id) }, item.name)))
  const lead = h('select', { required: true })
  const reviewer = h('select', { required: true })
  const err = errorLine()
  const help = h('p', { class: 'hint', role: 'status' })
  const existing = h('div', { class: 'task-actions', 'aria-label': '现有终端' })
  const submit = h('button', { type: 'submit', disabled: true }, '创建任务')
  const reload = h('button', { class: 'small secondary', type: 'button' }, '刷新会话')
  let sessions: TaskSession[] = []
  let loading: AbortController | undefined
  const selectedHost = () => hosts.find((item) => item.id === Number(host.value))
  const reviewerLabel = h('span')
  const reviewerField = h('label', { class: 'task-field' }, reviewerLabel, reviewer)

  const listSessions = async () => {
    loading?.abort()
    loading = new AbortController()
    const signal = loading.signal
    sessions = []
    lead.disabled = reviewer.disabled = submit.disabled = true
    mount(lead)
    mount(reviewer)
    mount(existing)
    err.hidden = true
    help.textContent = '正在读取现有 tmux 会话…'
    const automatic = Boolean(selectedHost()?.task_automatic)
    reviewer.required = !automatic
    reviewerLabel.textContent = automatic ? '评审会话（可选）' : '评审会话'
    try {
      const result = await guard(api.sessions(Number(host.value), signal))
      if (signal.aborted) return
      sessions = result.sessions.flatMap((item) => item.valid && item.identity ? [{ name: item.name, identity: item.identity }] : [])
      const options = () => sessions.map((session) => h('option', { value: session.identity }, session.name))
      mount(lead, h('option', { value: '' }, '选择会话'), ...options())
      mount(reviewer, h('option', { value: '' }, automatic ? '由后台 Codex 自动评审' : '选择会话'), ...options())
      if (automatic && sessions.length === 1) lead.value = sessions[0].identity
      lead.disabled = reviewer.disabled = sessions.length === 0
      const minimum = automatic ? 1 : 2
      submit.disabled = sessions.length < minimum
      if (sessions.length < minimum) {
        help.textContent = sessions.length === 1
          ? '当前有 1 个可用会话，可以直接接回。要创建评审任务，再开一个会话。'
          : automatic ? '请先在主机页打开一个主做会话。'
            : '当前没有可绑定的会话。请先在主机页打开两个 tmux 会话。'
        mount(existing, ...result.sessions.filter((session) => session.valid).map((session) =>
          h('a', { class: 'task-link', href: `#/term/${host.value}/${encodeURIComponent(session.name)}?from=tasks` }, `接回 ${session.name}`)),
          h('a', { class: 'task-link', href: `#/host/${host.value}` }, '打开主机会话列表'))
      } else {
        help.textContent = automatic ? '只选主做会话即可。交付检查通过后，后台 Codex 会接手评审。' : ''
      }
    } catch (error) {
      if (signal.aborted) return
      help.textContent = ''
      showError(err, error)
    }
  }
  host.addEventListener('change', listSessions)
  reload.addEventListener('click', listSessions)
  const form = h('form', { class: 'task-form' }, field('任务名称', title), field('主机', host),
    field('主做会话', lead), reviewerField, help, existing, err,
    h('div', { class: 'task-actions' }, submit, reload))
  form.addEventListener('submit', async (event) => {
    event.preventDefault()
    if (submit.disabled) return
    err.hidden = true
    const main = sessions.find((session) => session.identity === lead.value)
    const review = sessions.find((session) => session.identity === reviewer.value)
    if (!main) return showError(err, '请选择主做会话。')
    if ((!review && !selectedHost()?.task_automatic) || main === review) {
      return showError(err, '请选择与主做不同的评审会话。')
    }
    host.disabled = lead.disabled = reviewer.disabled = reload.disabled = submit.disabled = true
    try {
      const result = await guard(api.createTask({ title: title.value.trim(), host_id: Number(host.value), lead: main, reviewer: review }))
      if (form.isConnected) go(`#/tasks/${result.id}`)
    } catch (error) {
      showError(err, error)
      host.disabled = lead.disabled = reviewer.disabled = reload.disabled = submit.disabled = false
    }
  })
  const automatic = hosts.find(item => item.task_automatic)
  if (!automatic) {
    void listSessions()
    return form
  }
  const manual = disclosure('绑定已有终端或其他主机', 'bind-existing', form)
  manual.addEventListener('toggle', () => {
    if (manual.open && !loading) void listSessions()
  })
  const launch = launchForm(automatic, guard, go)
  const mode = h('select', {},
    h('option', { value: 'codex' }, 'Codex · 新开独立主做'),
    h('option', { value: 'terminal' }, '其他 CLI 或已有终端 · 手动绑定'))
  const hint = h('p', { class: 'hint', hidden: true }, '请先在主机终端打开对应工具。其他 CLI 需手动交接，任务聊天和自动派工仅支持 Codex。')
  manual.hidden = true
  mode.addEventListener('change', () => {
    launch.hidden = mode.value === 'terminal'
    manual.hidden = hint.hidden = !launch.hidden
    manual.open = launch.hidden
  })
  return h('div', {}, field('主做工具', mode), launch, hint, manual)
}

function roleCard(task: Task, role: TaskRole, text: string) {
  const session = task[role]
  if (!session.name) {
    return h('div', { class: 'row' }, h('div', { class: 'task-role' },
      h('strong', {}, '独立评审'), h('span', { class: 'hint' }, '需要手动复核时，可从主机选择另一个会话。')),
      task.host_id ? h('a', { class: 'task-link', href: `#/host/${task.host_id}` }, '打开主机会话') : null)
  }
  const href = `#/term/${task.host_id}/${encodeURIComponent(session.name)}?task=${task.id}&role=${role}`
  return h('div', { class: 'row' },
    h('div', { class: 'task-role' }, h('strong', {}, text), h('span', { class: 'hint mono' }, session.name)),
    task.host_id ? h('a', { href, class: 'task-link' }, `打开${text}终端`) : h('span', { class: 'hint' }, '主机已删除'))
}

function handoffForm(task: TaskDetail, guard: Guard, refresh: () => Promise<void>, hasPendingLineNote: () => boolean) {
  if (task.latest?.kind === 'approved' || reviewPending(task.latest?.review)) return null
  const reviewing = task.latest?.kind === 'submit'
  const rev = h('input', { required: !reviewing, maxLength: 64, spellcheck: false, autocomplete: 'off', class: 'mono',
    pattern: '[a-fA-F0-9]{40}|[a-fA-F0-9]{64}', placeholder: '在仓库里运行 git rev-parse HEAD' })
  const note = h('textarea', { name: 'review_note', rows: 4, maxLength: 3000 })
  const err = errorLine()
  const comments: ReviewComment[] = []
  const drafts = h('ul', { class: 'task-history review-drafts', hidden: true, 'aria-label': '随本轮发回的逐行意见' })
  let submitting = false, saved = false
  const renderDrafts = () => {
    drafts.hidden = comments.length === 0
    mount(drafts, ...comments.map((comment, index) => h('li', {},
      h('strong', {}, referenceLabel(comment)),
      h('p', { class: 'task-note' }, comment.body),
      h('button', { type: 'button', class: 'small secondary', onclick: () => {
        if (submitting) return
        comments.splice(index, 1)
        renderDrafts()
      } }, '移除'))))
  }
  const actions: TaskEventKind[] = reviewing ? ['changes_requested', 'approved'] : ['submit']
  const buttons = actions.map((kind) => h('button', { type: 'submit', value: kind,
    class: reviewing && kind === 'changes_requested' ? 'secondary' : undefined }, eventText[kind]))
  if (reviewing && task.can_relay) {
    buttons.push(h('button', { type: 'submit', value: 'deliver', class: 'secondary' }, '发回修改并通知主做'))
  }
  if (!reviewing && task.review_repo) {
    const automatic = h('button', { type: 'submit', value: 'auto_submit' }, '提交并自动评审')
    if (task.reviewer.name) buttons.push(automatic)
    else {
      buttons[0].classList.add('secondary')
      buttons.unshift(automatic)
    }
  }
  const form = h('form', { class: 'task-form' },
    reviewing ? h('p', { class: 'hint' }, '本次操作针对 ', h('code', { class: 'mono' }, task.latest!.revision))
      : field('完整 Git 提交号', rev),
    reviewing ? drafts : null, field(reviewing ? '补充评审意见' : '改动与验证说明', note), err,
    !reviewing && task.review_repo ? h('p', { class: 'hint' }, `自动评审仓库 ${task.review_repo} · ${task.review_agent === 'claude' ? 'Claude Code' : 'Codex'} 将检查指定提交`) : null,
    h('div', { class: 'task-actions' }, ...buttons))
  form.addEventListener('submit', async (event) => {
    event.preventDefault()
    if (submitting) return
    err.hidden = true
    const value = (event.submitter as HTMLButtonElement | null)?.value
    const kind = (value === 'auto_submit' ? 'submit' : value === 'deliver' ? 'changes_requested' : value) as TaskEventKind
    if (!actions.includes(kind)) return
    if (reviewing && hasPendingLineNote()) return showError(err, '请先回到代码改动，加入或取消正在编辑的逐行意见。')
    if (kind === 'approved' && comments.length) return showError(err, '请先发回或移除已加入的逐行意见。')
    if (kind !== 'approved' && !note.value.trim() && !comments.length) return showError(err, '请填写交付说明或评审意见。')
    submitting = true
    note.readOnly = rev.readOnly = true
    buttons.forEach((button) => { button.disabled = true })
    try {
      await guard(api.taskEvent(task.id, { after: task.latest?.id ?? 0,
        kind, revision: reviewing ? '' : rev.value.trim(), note: note.value.trim(), automatic: value === 'auto_submit',
        deliver: value === 'deliver', comments: comments.length ? comments : undefined }))
      saved = true
      await refresh()
    } catch (error) {
      submitting = false
      note.readOnly = rev.readOnly = false
      buttons.forEach((button) => { button.disabled = false })
      if (value === 'deliver' && error instanceof ApiError && error.status === 409) {
        showError(err, '请刷新并核对交接记录。若意见尚未保存且仍是同一提交，可点「发回修改」保存后手动转达。')
      } else {
        showError(err, error)
      }
    }
  })
  return {
    element: form,
    draftText: () => saved ? '' : [rev.value, note.value, ...comments.map(c => referenceLabel(c) + '\n' + c.body)]
      .filter(text => text.trim()).join('\n\n'),
    addComment(comment: ReviewComment) {
      if (!reviewing || !form.isConnected || submitting) return '当前评审不可编辑，请刷新后核对。'
      if (comments.length >= 12) return '每轮最多提交 12 条逐行意见。'
      comments.push(comment)
      renderDrafts()
      return undefined
    },
  }
}

function reviewItemText(item: ReviewItem) {
  return h('div', { class: 'task-note' },
    h('strong', {}, `#${item.id} ${referenceLabel(item)}`), h('p', { class: 'task-note' }, item.body))
}

const replyLabels = { addressed: '主做称已处理', open: '主做尚未处理', disagrees: '主做不同意' }

function reviewItemsPanel(task: TaskDetail, submission: TaskEvent | undefined, editable: boolean, guard: Guard, refresh: () => Promise<void>) {
  const items = (task.review_items ?? []).filter((item) => !item.resolved_by || item.resolved_by === submission?.id)
  if (!items.length) return null
  return h('section', { class: 'task-review review-items' }, h('h3', {}, '逐条复审'),
    editable && items.some(item => !item.resolved_by)
      ? h('p', {}, '先核对修改，逐条点「确认已解决」，再点「评审通过」。有遗漏可继续发回修改。') : null,
    h('ul', { class: 'task-history' }, ...items.map((item) => {
      const error = errorLine()
      const decision = editable && submission && h('button', { type: 'button', class: 'small secondary', onclick: async () => {
        if (!decision) return
        decision.disabled = true
        error.hidden = true
        try {
          await guard(api.decideReviewItem(task.id, item.id, submission.id, !item.resolved_by))
          await refresh()
        } catch (err) {
          showError(error, err)
        } finally {
          decision.disabled = false
        }
      } }, item.resolved_by ? '撤回确认' : '确认已解决')
      return h('li', {}, reviewItemText(item),
        h('p', { class: 'hint task-note' }, item.reply_status ? replyLabels[item.reply_status] : '等待主做回应',
          item.reply_note ? ` · ${item.reply_note}` : null),
        h('p', { class: 'hint' }, item.resolved_by ? '你已确认解决' : submission ? '待你确认' : '等待再次交付'), decision, error)
    })))
}

function commandResults(commands: TaskReview['commands'], label: string, key: string) {
  if (!commands?.length) return null
  return disclosure(label, key, h('ul', { class: 'task-command-list' },
    ...commands.map(({ command, exit_code: code }) => h('li', {},
      h('span', { class: code === 0 ? 'task-command-ok' : 'error' }, code === 0 ? '通过 · 0' : `退出码 ${code}`),
      h('code', {}, command)))))
}

function disclosure(title: string, key: string, ...children: (HTMLElement | null)[]) {
  return h('details', { class: 'task-disclosure', 'data-disclosure': key }, h('summary', {}, title), ...children)
}

function reviewResult(review: TaskReview, id: number) {
  const title = review.state === 'completed' ? '自动评审报告' : reviewText[review.state]
  return h('section', { class: 'task-review' }, h('h3', {}, title),
    review.return_event ? h('p', { class: 'hint' }, '本轮意见已自动发回，送达状态见交接记录。') : null,
    review.result ? formatReviewReport(review.result) : null,
    review.error ? h('p', { class: 'error' }, review.error) : null,
    commandResults(review.commands, '评审执行的命令及退出码', `review-${id}`))
}

function deliveryStatus(delivery: NonNullable<TaskEvent['delivery']>) {
  const label = {
    pending: '待发送', sending: '正在发送', sent: '主做 Codex 已接收',
    failed: '发送失败', unknown: '送达状态待确认', superseded: '已由新提交结束投递',
  }[delivery.state]
  const receipt = delivery.turn ? ` · 回合 ${delivery.turn.slice(0, 8)}` : ''
  return label + receipt + (delivery.detail ? ` · ${delivery.detail}` : '')
}

function feedbackProgress(task: TaskDetail, attempt: TaskHandoff | undefined, guard: Guard, refresh: () => Promise<void>) {
  const event = task.latest
  if (event?.kind !== 'changes_requested') return null
  const delivery = event.delivery
  if (!delivery) return h('p', { class: 'hint' }, '意见已保存，请手动转达给主做。')
  const key = delivery.receipt_key ?? ''
  const retry = delivery.state === 'failed'
  const check = delivery.state === 'unknown' && key !== ''
  const error = errorLine()
  const controls = task.can_relay && !attempt && (retry || check)
    ? h('button', { class: 'small secondary', type: 'button', onclick: async () => {
      controls!.disabled = true
      error.hidden = true
      try {
        await guard(api.feedbackDelivery(task.id, event.id, key, retry ? 'retry' : 'check'))
        await refresh()
      } catch (err) {
        showError(error, err)
        await refresh()
      } finally {
        controls!.disabled = false
      }
    } }, retry ? '重试投递' : '核对原对话回执') : null
  return h('div', { class: 'task-note' },
    h('p', { class: 'hint', role: 'status' }, '意见已保存 · ', deliveryStatus(delivery)),
    delivery.state === 'unknown' ? h('p', { class: 'hint' }, '请核对原对话，避免重复返工。') : null,
    controls, error)
}

function historyRow(event: TaskEvent, current: boolean, diffFor: (id: number) => HTMLElement, items: ReviewItem[]) {
  const date = new Date(event.created_at * 1000)
  const content = disclosure(`${eventText[event.kind]} · ${event.revision.slice(0, 7)} · ${date.toLocaleString()}`, `event-${event.id}`,
    h('div', { class: 'hint mono' }, event.revision),
    event.note ? h('p', { class: 'task-note' }, event.note) : null,
    ...items.filter((item) => item.feedback_id === event.id).map(reviewItemText),
    event.delivery ? h('p', { class: 'hint', role: 'status', 'data-delivery': event.id }, deliveryStatus(event.delivery)) : null,
    event.kind === 'submit' && !current ? diffFor(event.id) : null)
  if (event.review && !current) {
    const review = event.review
    const openReport = () => {
      if (!content.open) return
      content.append(reviewResult(review, event.id))
      content.removeEventListener('toggle', openReport)
    }
    content.addEventListener('toggle', openReport)
  }
  return h('li', {}, content)
}

function leadCheck(task: TaskDetail, guard: Guard, onTarget?: (thread: string) => void) {
  let attempts = 0
  let scheduled: ReturnType<typeof setTimeout> | undefined
  const result = h('div', { role: 'status' })
  const retry = h('button', { type: 'button', class: 'small secondary', onclick: () => void check() }, '重新检查')
  const terminal = h('a', { class: 'task-link', target: '_blank', rel: 'noopener',
    href: `#/term/${task.host_id}/${encodeURIComponent(task.lead.name)}?task=${task.id}&role=lead` }, '打开主做终端')
  const check = async () => {
    if (retry.disabled) return
    if (scheduled !== undefined) clearTimeout(scheduled)
    retry.disabled = true
    onTarget?.('')
    mount(result, h('strong', {}, '正在检查主做…'))
    try {
      const status = await guard(api.leadStatus(task.id))
      const queued = status.state === 'busy'
      const usable = status.state === 'ready' || queued
      if (task.lead.name.startsWith('ag-') && !usable && attempts++ < 4 && !task.latest) {
        scheduled = setTimeout(() => { if (result.isConnected) void check() }, 2000)
      }
      if (usable && status.thread) onTarget?.(status.thread)
      const origin = status.source_task && status.source_task !== task.id ? `任务 #${status.source_task} 的历史对话` : '对话'
      const help = status.command ? '打开主做终端，点「接回主做」。接回后回到这里重新检查。'
        : queued && onTarget ? '可以先派工，等对话空闲后发送。' : ''
      mount(result, h('strong', {}, status.detail),
        h('p', { class: 'hint' }, task.lead.name, status.thread ? ` · ${origin} ${status.thread.slice(0, 8)}` : '', help ? ` · ${help}` : ''))
    } catch {
      mount(result, h('strong', {}, '暂时无法检查主做，请重试或打开终端核对。'))
    } finally {
      retry.disabled = false
    }
  }
  void check()
  return h('div', { class: 'lead-check' }, result, h('div', { class: 'task-actions' }, retry, terminal))
}

interface RequirementDraft { text?: string; sending?: boolean }

function dispatchSection(task: TaskDetail, guard: Guard, refresh: () => Promise<void>, draft: RequirementDraft) {
  const pending = task.pending_launch
  const host = task.host_id
  if (pending && host && task.can_dispatch) {
    const error = errorLine()
    const retry = h('button', { type: 'button' }, '重试启动主做')
    retry.addEventListener('click', async () => {
      if (retry.disabled) return
      retry.disabled = true
      error.hidden = true
      try {
        await guard(api.launch(host, { ...pending, title: task.title }))
        await refresh()
      } catch (err) {
        showError(error, err)
      } finally {
        retry.disabled = false
      }
    })
    return h('div', {}, h('p', { role: 'status' }, '主做尚未绑定。重试会沿用这个任务和原来的启动选项。'), error, retry)
  }
  const history = task.dispatches ?? []
  if (!task.can_dispatch && history.length === 0) return null
  const last = history[0]
  let form: HTMLFormElement | null = null
  if (task.can_dispatch && (!last || last.state === 'failed')) {
    const note = h('textarea', { rows: 4, required: true, maxLength: 3000 })
    note.value = draft.text ?? last?.note ?? ''
    note.readOnly = !!draft.sending
    note.addEventListener('input', () => { draft.text = note.value })
    const submit = h('button', { type: 'submit', disabled: true }, '交给主做')
    let thread = ''
    const status = leadCheck(task, guard, (id) => {
      thread = id
      submit.disabled = !!draft.sending || !thread
    })
    const error = errorLine()
    form = h('form', { 'aria-label': '主做派工' },
      status,
      field('任务要求', note),
      h('p', { class: 'hint' }, '需求和交付命令会一起送到主做 Codex。'),
      error, h('div', { class: 'task-actions' }, submit))
    form.addEventListener('submit', async (event) => {
      event.preventDefault()
      if (submit.disabled || !thread || draft.sending) return
      if (!note.value.trim()) return showError(error, '请填写任务要求。')
      error.hidden = true
      draft.sending = note.readOnly = true
      submit.disabled = true
      try {
        await guard(api.dispatchTask(task.id, note.value.trim(), thread))
        delete draft.text
        draft.sending = false
        await refresh()
      } catch (err) {
        draft.sending = note.readOnly = false
        submit.disabled = !thread
        showError(error, err)
      }
    })
  }
  return h('div', {}, form,
    history.length ? disclosure('派工记录', 'dispatch', h('ol', { class: 'task-history' }, ...history.map((attempt) =>
      h('li', {},
        h('strong', { role: 'status' }, deliveryStatus(attempt)),
        h('p', { class: 'task-note' }, attempt.note))))) : null)
}

function handoffCommand(command?: string) {
  if (!command) return null
  const input = h('textarea', { rows: 3, readOnly: true, spellcheck: false, class: 'mono' })
  input.value = command
  input.addEventListener('click', () => input.select())
  return disclosure('交付命令', 'handoff-command',
    h('p', { class: 'hint' }, '手动交给主做时，将此命令随需求发送。主做完成 Git 提交后执行。'),
    field('本轮交付命令', input))
}

function projectLabel(task: Task) {
  if (!task.project) return null
  return h('span', { class: 'task-project' }, task.project, task.target ? ` → ${task.target}` : '')
}

function worktreeDetails(task: TaskDetail) {
  const workspace = task.worktree
  if (!workspace) return null
  if (task.cleaned_at) return h('p', { class: 'hint' }, '保留分支 ', h('code', {}, workspace.branch))
  return disclosure(`工作目录 · ${workspace.branch}`, 'worktree',
    h('p', { class: 'hint' }, '起点 ', h('code', { title: workspace.base }, workspace.base.slice(0, 12))),
    workspace.ready ? h('p', { class: 'task-note mono' }, workspace.directory) :
      h('p', { class: 'hint' }, '派工时会自动准备这个任务的独立目录。'))
}

function prepareWorktree(task: TaskDetail, guard: Guard, refresh: () => Promise<void>) {
  if (!task.worktree || task.worktree.ready || (task.latest && task.latest.kind !== 'changes_requested')) return null
  const error = errorLine()
  const prepare = h('button', { type: 'button', class: 'secondary', onclick: async () => {
    prepare.disabled = true
    error.hidden = true
    try {
      await guard(api.prepareWorktree(task.id))
      await refresh()
    } catch (err) {
      showError(error, err)
    } finally {
      prepare.disabled = false
    }
  } }, '准备独立工作目录')
  return h('div', {}, prepare, error)
}

function elapsed(from: number, to: number) {
  const seconds = Math.max(0, Math.floor(to - from))
  if (seconds < 60) return `${seconds} 秒`
  const minutes = Math.floor(seconds / 60)
  if (minutes < 60) return `${minutes} 分 ${seconds % 60} 秒`
  return `${Math.floor(minutes / 60)} 小时 ${minutes % 60} 分`
}

function timing(label: string, from?: number, to?: number, running = false) {
  if (!from || (!to && !running)) return null
  const value = elapsed(from, to ?? Date.now() / 1000)
  return h('span', { class: 'task-timing', 'data-since': running && !to ? from : undefined },
    label, ' ', h('span', { class: 'task-timing-value' }, value))
}

function reworkPanel(task: TaskDetail, guard: Guard, refresh: () => Promise<void>) {
  const limit = task.rework_limit ?? 0
  const used = task.rework_used ?? 0
  const current = task.latest
  if (current?.kind === 'approved') return null
  const review = current?.review
  const automatic = current?.kind === 'changes_requested' &&
    task.history.some(event => event.review?.return_event === current.id)
  const completed = review?.state === 'completed'
  if (!limit && !completed) return null
  const error = errorLine()
  const stop = h('button', { type: 'button', class: 'small secondary', onclick: async () => {
    stop.disabled = true
    try {
      await guard(api.stopRework(task.id))
      await refresh()
    } catch (err) { showError(error, err) }
    finally { stop.disabled = false }
  } }, '关闭后续自动返工')
  const paused = task.rework_stopped || used >= limit
  const note = task.rework_stopped ? '已关闭后续自动返工'
    : used >= limit ? '已达上限，不再自动发回'
    : review?.verdict === 'changes' ? '本轮未自动发回，请核对意见和交付状态'
    : '关闭后不再自动发回，已发起的轮次继续处理'
  return h('section', { class: `task-rework ${completed ? review.verdict ?? 'unverified' : ''}` },
    completed ? h('p', {}, review.reason || '旧报告没有可核对的结论，请查看报告和执行记录。') : null,
    automatic ? h('p', {}, h('strong', {}, '本轮自动返工要求'), ' ', current.note) : null,
    limit ? h('div', { class: 'task-rework-actions' },
      h('strong', {}, `自动返工 ${used} / ${limit} 轮`),
      !paused ? stop : null) : null,
    limit ? h('small', { class: 'hint' }, note) : null, error)
}

function roleSummary(task: Task) {
  if (!task.lead_model) return null
  const review = task.review_agent === 'manual' ? '人工评审'
    : task.review_agent === 'claude' ? 'Claude Code · 仅看差异'
    : task.review_model ? `Codex · ${task.review_model} · ${task.review_effort}` : 'Codex · 网关默认'
  return h('div', { class: 'task-agents' },
    h('div', {}, h('strong', {}, '主做启动'), `Codex · ${task.lead_model} · ${task.lead_effort}`),
    h('div', {}, h('strong', {}, '评审方式'), review))
}

function taskProgress(task: TaskDetail, attempt?: TaskHandoff, submission?: TaskEvent) {
  const { latest } = task
  const dispatch = task.dispatches?.[0]
  const returned = latest?.kind === 'changes_requested' ? latest :
    task.history.find((event) => event.kind === 'changes_requested' && event.id < (submission?.id ?? 0))
  const delivery = returned ? returned.delivery : dispatch
  const sentAt = delivery?.state === 'sent' ? delivery.checked_at : undefined
  const active = attempt?.state === 'running' || attempt?.state === 'queued'
  const review = submission?.review
  const waiting = !submission && !attempt?.queued_at
  const stages = [
    timing(returned ? '意见投递' : '派工排队', returned?.created_at ?? dispatch?.created_at, sentAt, waiting &&
      (delivery?.state === 'pending' || delivery?.state === 'sending')),
    timing(returned ? '等主做修改' : '等主做交付', sentAt, attempt?.queued_at, waiting && !attempt),
    timing('自测排队', attempt?.queued_at, attempt?.started_at ?? attempt?.finished_at, attempt?.state === 'queued'),
    timing('网关自测', attempt?.started_at, attempt?.finished_at, attempt?.state === 'running'),
    review ? timing('评审排队', submission?.created_at, review.started_at ?? review.finished_at, review.state === 'queued') : null,
    timing('独立评审', review?.started_at, review?.finished_at, review?.state === 'running'),
  ].filter((node) => node !== null)
  const status = task.merge ? mergeLabel[task.merge.state] : attempt && (active || attempt.state === 'failed') ? handoffText[attempt.state] :
    waiting && returned ? (delivery?.state === 'sent' ? '等主做修改' : '评审意见已保存') :
    waiting && delivery && delivery.state !== 'sent' && delivery.state !== 'superseded' ? deliveryStatus(delivery) :
    latest ? stage(task) : dispatch?.state === 'sent' ? '等主做交付' :
      task.can_dispatch ? '等你派工' : '等主做提交'
  const revision = active || attempt?.state === 'failed' ? attempt.revision : latest?.revision
  return h('div', { class: 'task-status' },
    h('h2', { role: 'status' }, status),
    revision ? h('p', { class: 'task-revision' }, h('code', {}, revision)) : null,
    returned && submission ? h('p', { class: 'hint' }, '返工已交付 · 上一版 ', h('code', {}, returned.revision.slice(0, 12)),
      returned.delivery?.turn ? ` · 主做回合 ${returned.delivery.turn.slice(0, 8)}` : '') : null,
    stages.length ? h('div', { class: 'task-timings', 'aria-label': '各阶段耗时' }, ...stages) : null,
    attempt?.error ? h('p', { class: 'error' }, attempt.error) : null)
}

export function taskDetailView(id: number, guard: Guard, signal?: AbortSignal, fromChat = false) {
  const requirement: RequirementDraft = {}
  const savedDrafts: HTMLElement[] = []
  const preserve = (source: string, value: string) => {
    if (!value.trim()) return
    savedDrafts.unshift(h('section', { class: 'card task-saved-draft' },
      h('strong', { role: 'status' }, `任务已更新，已保留${source}草稿`),
      h('p', { class: 'hint' }, '请核对新进度。草稿仅在本页保留，离开前请复制需要的内容。'),
      h('textarea', { readOnly: true, rows: 3, value, 'aria-label': '上一轮草稿（仅供复制）' })))
  }
  const detailHeading = (title: string) => fromChat ? heading(`#/tasks/${id}/chat`, '← 对话', title) : heading('#/tasks', '← 任务', title)
  const root = h('div', { class: 'page' }, detailHeading('正在加载…'))
  let timer: ReturnType<typeof setTimeout> | undefined
  let loading = false
  let refreshRequested = false
  let rendered = ''
  let manualForm: ReturnType<typeof handoffForm> = null
  let lastRevision = ''
  let lastRound: number | undefined
  let editableSubmission: number | undefined
  const diffPanels = new Map<number, ReturnType<typeof submissionDiffView>>()
  const diffFor = (submission: number) => {
    let panel = diffPanels.get(submission)
    if (!panel) {
      panel = submissionDiffView(id, submission, guard, (comment) => {
        if (submission !== editableSubmission || !manualForm) {
          return '当前评审不可编辑，请刷新后核对这次交付。'
        }
        return manualForm.addComment(comment)
      })
      diffPanels.set(submission, panel)
    }
    panel.setEditable(submission === editableSubmission)
    return panel.element
  }
  const stale = h('p', { class: 'error', role: 'status', hidden: true }, '暂未获取最新状态，正在重试。')
  const refresh = async (background = false) => {
    if (loading) {
      refreshRequested = true
      return
    }
    loading = true
    clearTimeout(timer)
    try {
      const schedule = (delay: number) => {
        timer = setTimeout(() => { if (root.isConnected) void refresh(true) }, delay)
      }
      if (background && document.hidden) {
        schedule(3000)
        return
      }
      const task = await guard(api.task(id, signal))
      if (signal?.aborted) return
      if (requirement.sending) {
        schedule(3000)
        return
      }
      const latest = task.latest
      const submission = latest?.kind === 'submit' ? latest : latest?.kind === 'approved'
        ? task.history.find((entry) => entry.kind === 'submit' && entry.revision === latest.revision) : undefined
      const attempt = task.handoffs?.find((job) => submission
        ? job.submission_id === submission.id
        : job.after_event === (latest?.id ?? 0) && job.state !== 'superseded')
      const active = attempt?.state === 'running' || attempt?.state === 'queued'
      const dispatch = task.dispatches?.[0]
      const shouldPoll = task.cleaning || (task.merge && ['merging', 'queued', 'checking'].includes(task.merge.state)) || task.handoff_command || active || reviewPending(latest?.review) ||
        latest?.delivery?.state === 'pending' || latest?.delivery?.state === 'sending' || latest?.delivery?.state === 'sent' || latest?.delivery?.state === 'unknown' ||
        dispatch?.state === 'pending' || dispatch?.state === 'sending'
      if (shouldPoll) {
        schedule(3000)
      } else if (latest?.kind === 'submit' || latest?.kind === 'changes_requested' || (latest?.kind === 'approved' && task.target && !task.merge)) {
        schedule(5000)
      } else {
        schedule(15000)
      }
      stale.hidden = true
      const key = JSON.stringify(task)
      if (key === rendered) {
        for (const node of root.querySelectorAll<HTMLElement>('[data-since]')) {
          node.querySelector('.task-timing-value')!.textContent = elapsed(Number(node.dataset.since), Date.now() / 1000)
        }
        return
      }
      rendered = key
      const header = detailHeading(task.title)
      const round = latest?.id ?? 0
      if (lastRound !== undefined && lastRound !== round) {
        const text = [manualForm?.draftText(), diffPanels.get(lastRound)?.pendingText()].filter(Boolean).join('\n\n')
        preserve(lastRevision ? `提交 ${lastRevision.slice(0, 12)} 的` : '上一轮', text)
      }
      if (!task.can_dispatch || task.pending_launch || (dispatch && dispatch.state !== 'failed')) {
        preserve('派工', requirement.text ?? '')
        delete requirement.text
      }
      lastRevision = latest?.revision ?? ''
      if (round !== lastRound || (manualForm === null && !reviewPending(latest?.review))) {
        manualForm = handoffForm(task, guard, refresh, () => diffPanels.get(round)?.hasPendingNote() ?? false)
        lastRound = round
      }
      editableSubmission = latest?.kind === 'submit' && !reviewPending(latest.review) && manualForm ? latest.id : undefined
      const reload = h('button', { class: 'small secondary', type: 'button', onclick: () => void refresh() }, '刷新')
      header.append(h('span', { class: 'spacer' }), reload)
      const focused = document.activeElement
      const opened = new Set(Array.from(root.querySelectorAll<HTMLDetailsElement>('details[open]'), (node) => node.dataset.disclosure))
      const sections = [header, stale, ...savedDrafts,
        h('section', { class: 'card task-current', 'aria-label': '任务进度' },
          taskProgress(task, attempt, submission), projectLabel(task), reworkPanel(task, guard, refresh), roleSummary(task),
          task.chat ? h('a', { class: 'chat-open', href: `#/tasks/${task.id}/chat` }, '主做聊天') : null,
          task.can_relay && (latest?.kind === 'changes_requested' || (!latest && dispatch && dispatch.state !== 'failed'))
            ? leadCheck(task, guard) : null,
          feedbackProgress(task, attempt, guard, refresh),
          previewPanel(task, guard, refresh),
          commandResults(task.merge?.commands, '合并后复测命令及退出码', 'merge-checks'),
          archivePanel(task, guard, refresh),
          worktreeDetails(task),
          dispatchSection(task, guard, refresh, requirement),
          commandResults(attempt?.commands, '交付检查及退出码', `check-${attempt?.id}`),
          submission ? diffFor(submission.id) : null,
          reviewItemsPanel(task, submission, editableSubmission !== undefined, guard, refresh),
          latest?.kind === 'submit' ? manualForm?.element : null,
          submission?.review ? reviewResult(submission.review, submission.id) : null),
        task.pending_launch || task.cleaned_at ? null : h('section', { class: 'card task-tools' },
          roleCard(task, 'lead', '主做'),
          disclosure('手动交接', 'tools',
            roleCard(task, 'reviewer', '评审'),
            prepareWorktree(task, guard, refresh),
            handoffCommand(task.handoff_command),
            latest?.kind !== 'submit' && (!task.worktree || task.worktree.ready) ? manualForm?.element ?? null : null))]
      if (task.history.length) {
        sections.push(h('section', { class: 'card' },
          disclosure(`交接记录（${task.history.length} 条）`, 'history',
            h('ol', { class: 'task-history' },
              ...task.history.map((event) => historyRow(event, event.id === submission?.id, diffFor, task.review_items ?? []))))))
      }
      const earlierChecks = task.handoffs?.filter((job) => job.id !== attempt?.id && job.state !== 'passed') ?? []
      if (earlierChecks.length) {
        sections.push(h('section', { class: 'card' }, disclosure('其他交付检查', 'other-checks',
          ...earlierChecks.map((job) => h('div', { class: 'task-review' },
            h('strong', {}, handoffText[job.state]), h('p', { class: 'hint mono' }, job.revision),
            job.error ? h('p', { class: 'error' }, job.error) : null,
            commandResults(job.commands, '交付检查及退出码', `check-${job.id}`))))))
      }
      mount(root, ...sections.filter(section => section !== null))
      for (const node of root.querySelectorAll<HTMLDetailsElement>('details[data-disclosure]')) {
        node.open = opened.has(node.dataset.disclosure)
      }
      if (focused instanceof HTMLElement && root.contains(focused)) focused.focus({ preventScroll: true })
    } catch (error) {
      if (signal?.aborted) return
      // A transient polling failure should not replace a visible form or draft.
      if (rendered) {
        stale.textContent = '暂未获取最新状态，正在重试。'
        stale.hidden = false
        timer = setTimeout(() => { if (root.isConnected) void refresh(true) }, 6000)
        return
      }
      const line = errorLine()
      showError(line, error)
      mount(root, detailHeading('任务'), line,
        h('button', { class: 'small secondary', type: 'button', onclick: () => void refresh() }, '重试'))
    } finally {
      loading = false
      if (refreshRequested && !signal?.aborted && root.isConnected) {
        refreshRequested = false
        void refresh()
      }
    }
  }
  refreshOnReturn(signal, refresh)
  signal?.addEventListener('abort', () => clearTimeout(timer))
  void refresh()
  return root
}
