import { api, type Host, type Task, type TaskDetail, type TaskEvent, type TaskEventKind, type TaskHandoff, type TaskReview, type TaskRole, type TaskSession } from './api'
import { h, mount } from './dom'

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

function stage(task: Task): string {
  switch (task.latest?.kind) {
    case 'submit': return task.latest.review ? reviewText[task.latest.review.state] : '等评审'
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

export function tasksView(guard: Guard, go: (hash: string) => void) {
  const err = errorLine()
  const list = h('section', { class: 'list', 'aria-label': '任务列表' }, h('p', { class: 'hint' }, '正在加载任务…'))
  const create = h('div')
  const root = h('div', { class: 'page' }, heading('#/hosts', '← 主机', '任务'), err, list, create)
  void guard(api.tasks()).then((tasks) => {
    mount(list, ...tasks.map((task) => h('a', { class: 'row task-row', href: `#/tasks/${task.id}` },
      h('span', { class: 'name' }, task.title), h('span', { class: 'hint' }, stage(task)))))
    if (tasks.length === 0) mount(list, h('p', { class: 'hint' }, '还没有任务。'))
  }).catch((error) => { mount(list); showError(err, error) })
  void guard(api.hosts()).then((hosts) => mount(create, newTaskForm(hosts, guard, go)))
    .catch((error) => showError(err, error))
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
    try {
      const result = await guard(api.sessions(Number(host.value), signal))
      if (signal.aborted) return
      sessions = result.sessions.flatMap((item) => item.valid && item.identity ? [{ name: item.name, identity: item.identity }] : [])
      for (const picker of [lead, reviewer]) {
        mount(picker, h('option', { value: '' }, '选择会话'),
          ...sessions.map((session) => h('option', { value: session.identity }, session.name)))
      }
      lead.disabled = reviewer.disabled = sessions.length === 0
      submit.disabled = sessions.length < 2
      if (sessions.length < 2) {
        help.textContent = sessions.length === 1
          ? '当前有 1 个可用会话，可以直接接回。要创建评审任务，再开一个会话。'
          : '当前没有可绑定的会话。请先在主机页打开两个 tmux 会话。'
        mount(existing, ...result.sessions.filter((session) => session.valid).map((session) =>
          h('a', { class: 'task-link', href: `#/term/${host.value}/${encodeURIComponent(session.name)}?from=tasks` }, `接回 ${session.name}`)),
          h('a', { class: 'task-link', href: `#/host/${host.value}` }, '打开主机会话列表'))
      } else {
        help.textContent = ''
      }
    } catch (error) {
      if (signal.aborted) return
      help.textContent = ''
      showError(err, error)
    }
  }
  host.addEventListener('change', listSessions)
  reload.addEventListener('click', listSessions)
  const form = h('form', { class: 'card' }, h('h2', {}, '新建任务'), field('任务名称', title), field('主机', host),
    field('主做会话', lead), field('评审会话', reviewer), help, existing, err,
    h('div', { class: 'task-actions' }, submit, reload))
  form.addEventListener('submit', async (event) => {
    event.preventDefault()
    if (submit.disabled) return
    err.hidden = true
    const main = sessions.find((session) => session.identity === lead.value)
    const review = sessions.find((session) => session.identity === reviewer.value)
    if (!main || !review || main === review) return showError(err, '请选择两个不同的会话。')
    host.disabled = lead.disabled = reviewer.disabled = reload.disabled = submit.disabled = true
    try {
      const result = await guard(api.createTask({ title: title.value.trim(), host_id: Number(host.value), lead: main, reviewer: review }))
      if (form.isConnected) go(`#/tasks/${result.id}`)
    } catch (error) {
      showError(err, error)
      host.disabled = lead.disabled = reviewer.disabled = reload.disabled = submit.disabled = false
    }
  })
  void listSessions()
  return form
}

function roleCard(task: Task, role: TaskRole, text: string) {
  const session = task[role]
  const href = `#/term/${task.host_id}/${encodeURIComponent(session.name)}?task=${task.id}&role=${role}`
  return h('div', { class: 'row' },
    h('div', { class: 'task-role' }, h('strong', {}, text), h('span', { class: 'hint mono' }, session.name)),
    task.host_id ? h('a', { href, class: 'task-link' }, `打开${text}终端`) : h('span', { class: 'hint' }, '主机已删除'))
}

function handoffForm(task: Task, guard: Guard, refresh: () => Promise<void>, reviewRepo?: string, canRelay?: boolean) {
  if (task.latest?.kind === 'approved' || reviewPending(task.latest?.review)) return null
  const reviewing = task.latest?.kind === 'submit'
  const rev = h('input', { required: !reviewing, maxLength: 64, spellcheck: false, autocomplete: 'off', class: 'mono',
    pattern: '[a-fA-F0-9]{40}|[a-fA-F0-9]{64}', placeholder: '在仓库里运行 git rev-parse HEAD' })
  const note = h('textarea', { rows: 4, maxLength: 3000 })
  const err = errorLine()
  const actions: TaskEventKind[] = reviewing ? ['changes_requested', 'approved'] : ['submit']
  const buttons = actions.map((kind) => h('button', { type: 'submit', value: kind }, eventText[kind]))
  if (reviewing && canRelay) {
    buttons.push(h('button', { type: 'submit', value: 'deliver' }, '发回修改并通知主做'))
  }
  if (!reviewing && reviewRepo) {
    buttons.push(h('button', { type: 'submit', value: 'auto_submit' }, '提交并自动评审'))
  }
  const form = h('form', { class: 'card' }, h('h2', {}, reviewing ? '记录评审结果' : '交给评审'),
    reviewing ? null : field('完整 Git 提交号', rev),
    field(reviewing ? '评审意见（通过时可留空）' : '改动与验证说明', note), err,
    !reviewing && reviewRepo ? h('p', { class: 'hint' }, `自动评审仓库 ${reviewRepo} · Codex 将检查指定提交`) : null,
    h('div', { class: 'task-actions' }, ...buttons))
  form.addEventListener('submit', async (event) => {
    event.preventDefault()
    if (buttons.some((button) => button.disabled)) return
    err.hidden = true
    const value = (event.submitter as HTMLButtonElement | null)?.value
    const kind = (value === 'auto_submit' ? 'submit' : value === 'deliver' ? 'changes_requested' : value) as TaskEventKind
    if (!actions.includes(kind)) return
    if (kind !== 'approved' && !note.value.trim()) return showError(err, '请填写交付或评审说明。')
    buttons.forEach((button) => { button.disabled = true })
    try {
      await guard(api.taskEvent(task.id, { after: task.latest?.id ?? 0,
        kind, revision: reviewing ? '' : rev.value.trim(), note: note.value.trim(), automatic: value === 'auto_submit',
        deliver: value === 'deliver' }))
      await refresh()
    } catch (error) {
      buttons.forEach((button) => { button.disabled = false })
      showError(err, error)
    }
  })
  return form
}

function reviewResult(review: TaskReview) {
  const title = review.state === 'completed' ? '自动评审报告' : reviewText[review.state]
  return h('div', { class: 'task-review' }, h('strong', {}, title),
    review.result ? h('p', { class: 'task-note' }, review.result) : null,
    review.error ? h('p', { class: 'error' }, review.error) : null,
    review.commands?.length ? h('details', {}, h('summary', {}, '实际命令及退出码'),
      h('ul', {}, ...review.commands.map((entry) => h('li', { class: 'mono' }, `${entry.exit_code} · ${entry.command}`)))) : null)
}

function deliveryStatus(delivery: NonNullable<TaskEvent['delivery']>) {
  const label = {
    pending: '待发送', sending: '正在发送', sent: '已送达主做 Codex',
    failed: '发送失败', unknown: '送达状态待确认', superseded: '已由新提交结束投递',
  }[delivery.state]
  return delivery.detail ? `${label} · ${delivery.detail}` : label
}

function historyRow(event: TaskEvent) {
  return h('li', {}, h('strong', {}, eventText[event.kind]), ' · ',
    h('time', { class: 'hint', dateTime: new Date(event.created_at * 1000).toISOString() },
      new Date(event.created_at * 1000).toLocaleString()),
    h('div', { class: 'hint mono' }, event.revision),
    event.note ? h('p', { class: 'task-note' }, event.note) : null,
    event.delivery ? h('p', { class: 'hint', role: 'status', 'data-delivery': event.id }, deliveryStatus(event.delivery)) : null,
    event.review ? reviewResult(event.review) : null)
}

function dispatchSection(task: TaskDetail, guard: Guard, refresh: () => Promise<void>) {
  const history = task.dispatches ?? []
  if (!task.can_dispatch && history.length === 0) return null
  const last = history[0]
  let form: HTMLFormElement | null = null
  if (task.can_dispatch && (!last || last.state === 'failed')) {
    const note = h('textarea', { rows: 4, required: true, maxLength: 3000 })
    note.value = last?.note ?? ''
    const submit = h('button', { type: 'submit' }, '交给主做')
    const error = errorLine()
    form = h('form', {},
      field('任务要求', note),
      h('p', { class: 'hint' }, '需求和交付命令会一起送到主做 Codex。'),
      error, h('div', { class: 'task-actions' }, submit))
    form.addEventListener('submit', async (event) => {
      event.preventDefault()
      if (submit.disabled) return
      if (!note.value.trim()) return showError(error, '请填写任务要求。')
      error.hidden = true
      submit.disabled = true
      try {
        await guard(api.dispatchTask(task.id, note.value.trim()))
        await refresh()
      } catch (err) {
        submit.disabled = false
        showError(error, err)
      }
    })
  }
  return h('section', { class: 'card', 'aria-label': '主做派工' }, h('h2', {}, '主做派工'), form,
    history.length ? h('ol', { class: 'task-history' }, ...history.map((attempt) =>
      h('li', {},
        h('strong', { role: 'status' }, deliveryStatus(attempt)),
        h('p', { class: 'task-note' }, attempt.note)))) : null)
}

function leadHandoff(task: TaskDetail) {
  if (!task.handoff_command && !task.handoffs?.length) return null
  const command = task.handoff_command
  const input = h('textarea', { rows: 3, readOnly: true, spellcheck: false, class: 'mono' })
  if (command) {
    input.value = command
    input.addEventListener('click', () => input.select())
  }
  return h('section', { class: 'card' }, h('h2', {}, '主做自动交付'),
    command ? h('p', { class: 'hint' }, '让主做 Codex 在完成 Git 提交后运行下面的命令。自测通过后会自动开始独立评审。') : null,
    command ? field('交付命令', input) : null,
    ...((task.handoffs ?? []).map((job) => h('div', { class: 'task-review' },
      h('strong', { role: 'status' }, handoffText[job.state]),
      h('div', { class: 'hint mono' }, job.revision),
      job.error ? h('p', { class: 'error' }, job.error) : null,
      job.commands?.length ? h('details', {}, h('summary', {}, '实际自测命令及退出码'),
        h('ul', {}, ...job.commands.map((entry) => h('li', { class: 'mono' }, `${entry.exit_code} · ${entry.command}`)))) : null))))
}

export function taskDetailView(id: number, guard: Guard) {
  const root = h('div', { class: 'page' }, heading('#/tasks', '← 任务', '正在加载…'))
  let timer: ReturnType<typeof setTimeout> | undefined
  let loading = false
  let rendered = ''
  let manualForm: HTMLFormElement | null = null
  let lastRound: number | undefined
  const refresh = async () => {
    if (loading) return
    loading = true
    clearTimeout(timer)
    try {
      const task = await guard(api.task(id))
      const latest = task.latest
      const active = task.handoffs?.find((job) => job.state === 'queued' || job.state === 'running')
      const dispatch = task.dispatches?.[0]
      const shouldPoll = task.handoff_command || active || reviewPending(latest?.review) ||
        latest?.delivery?.state === 'pending' || latest?.delivery?.state === 'sending' ||
        dispatch?.state === 'pending' || dispatch?.state === 'sending'
      if (shouldPoll) {
        timer = setTimeout(() => { if (root.isConnected) void refresh() }, 3000)
      }
      const key = JSON.stringify(task)
      if (key === rendered) return
      rendered = key
      const header = heading('#/tasks', '← 任务', task.title)
      const round = latest?.id ?? 0
      if (round !== lastRound || (manualForm === null && !reviewPending(latest?.review))) {
        manualForm = handoffForm(task, guard, refresh, task.review_repo, task.can_relay)
        lastRound = round
      }
      const automatic = leadHandoff(task)
      const assignment = dispatchSection(task, guard, refresh)
      const reload = h('button', { class: 'small secondary', type: 'button', onclick: () => void refresh() }, '刷新')
      header.append(h('span', { class: 'spacer' }), reload)
      mount(root, header,
        h('section', { class: 'card', 'aria-label': '任务进度' },
          h('strong', { role: 'status' }, active ? handoffText[active.state] :
            !latest && dispatch?.state === 'sent' ? '等主做交付' : stage(task)),
          latest ? h('span', { class: 'hint mono' }, latest.revision) : null,
          roleCard(task, 'lead', '主做'), roleCard(task, 'reviewer', '评审')),
        ...(assignment ? [assignment] : []),
        ...(automatic ? [automatic] : []),
        ...(manualForm ? [manualForm] : []),
        h('section', { class: 'card' }, h('h2', {}, '交接记录'),
          task.history.length ? h('ol', { class: 'task-history' }, ...task.history.map(historyRow)) :
            h('p', { class: 'hint' }, '暂无交接记录。')))
    } catch (error) {
      // A transient polling failure should not replace a visible form or draft.
      if (rendered) {
        timer = setTimeout(() => { if (root.isConnected) void refresh() }, 6000)
        return
      }
      const line = errorLine()
      showError(line, error)
      mount(root, heading('#/tasks', '← 任务', '任务'), line,
        h('button', { class: 'small secondary', type: 'button', onclick: () => void refresh() }, '重试'))
    } finally {
      loading = false
    }
  }
  void refresh()
  return root
}
