// main.ts：页面入口和"路由"。
// 用 URL 的 # 部分表示当前页面，例如 #/hosts、#/host/3、#/term/3/main。
// 好处：刷新页面会回到同一个地方；终端页刷新后会自动重新接上 tmux。

import './style.css'
import './workspace.css'
import { attachWorkspace, clearTabs, decorateBoard } from './workspace'
import { startView, clearStartDrafts } from './start'
import { api, ApiError, type Host, type User } from './api'
import { h, mount, timeAgo } from './dom'
import { terminalView } from './terminal'
import { clearComposerDrafts } from './composer'
import { attentionView } from './attention'
import { pushSettings } from './push'
import { taskDetailView, tasksView } from './tasks'
import { chatView, clearChats } from './chat'
import type { TaskTerminal } from './connection'

const app = document.getElementById('app')!
let me: User | null = null
let cleanup: (() => void) | null = null // 离开页面时要做的清理（比如关闭终端连接）
let wakeTerminal: (() => void) | null = null
let afterLogin = '#/tasks'
let version = ''

function go(hash: string) {
  if (location.hash === hash) void route()
  else location.hash = hash
}

function rememberReturnLink() {
  const path = location.hash.replace(/^#/, '').split('?')[0]
  if (/^\/term\/\d+\/[A-Za-z0-9_-]{1,64}$|^\/tasks(?:\/\d+(?:\/chat)?)?$/.test(path)) afterLogin = location.hash
}

function errorBox() {
  const el = h('div', { class: 'error', hidden: true })
  return {
    el,
    show(e: unknown) {
      el.textContent = e instanceof Error ? e.message : String(e)
      el.hidden = false
    },
    clear() {
      el.hidden = true
    },
  }
}

// 统一处理：任何请求返回 401 都回到登录页
async function guarded<T>(p: Promise<T>): Promise<T> {
  try {
    return await p
  } catch (e) {
    if (e instanceof ApiError && e.status === 401) {
      rememberReturnLink()
      clearChats()
      clearTabs()
      clearStartDrafts()
      me = null
      go('#/login')
    }
    throw e
  }
}

function hashParams(): URLSearchParams {
  const i = location.hash.indexOf('?')
  return new URLSearchParams(i >= 0 ? location.hash.slice(i + 1) : '')
}

// ---------- 首次初始化 ----------

function setupView() {
  const token = hashParams().get('token') || ''
  const err = errorBox()
  const user = h('input', { placeholder: '管理员用户名', autocomplete: 'username', value: 'admin' })
  const pw = h('input', { type: 'password', placeholder: '密码（至少 10 个字符）', autocomplete: 'new-password' })
  const pw2 = h('input', { type: 'password', placeholder: '再输一次密码', autocomplete: 'new-password' })
  const form = h(
    'form',
    {
      class: 'card narrow',
      onsubmit: async (e: Event) => {
        e.preventDefault()
        err.clear()
        if (pw.value !== pw2.value) return err.show('两次输入的密码不一致')
        try {
          me = (await api.setup(token, user.value.trim(), pw.value)).user
          go('#/hosts')
        } catch (e) {
          err.show(e)
        }
      },
    },
    h('h1', {}, '创建管理员'),
    token ? null : h('p', { class: 'hint' }, '链接里缺少令牌。请使用网关启动日志里打印的完整链接。'),
    user,
    pw,
    pw2,
    err.el,
    h('button', { type: 'submit' }, '创建并登录'),
  )
  mount(app, form)
}

// ---------- 登录 ----------

function loginView() {
  const err = errorBox()
  const user = h('input', { placeholder: '用户名', autocomplete: 'username' })
  const pw = h('input', { type: 'password', placeholder: '密码', autocomplete: 'current-password' })
  mount(
    app,
    h(
      'form',
      {
        class: 'card narrow',
        onsubmit: async (e: Event) => {
          e.preventDefault()
          err.clear()
          try {
            me = (await api.login(user.value.trim(), pw.value)).user
            const target = afterLogin
            afterLogin = '#/tasks'
            go(target)
          } catch (e) {
            err.show(e)
          }
        },
      },
      h('h1', {}, 'agentgate'),
      user,
      pw,
      err.el,
      h('button', { type: 'submit' }, '登录'),
    ),
  )
  user.focus()
}

// ---------- 主机列表 ----------

async function hostsView() {
  const err = errorBox()
  const list = h('div', { class: 'list' }, h('p', { class: 'hint' }, '加载中…'))
  let hostNames = new Map<number, string>()
  const attention = attentionView((id) => hostNames.get(id) ?? `主机 ${id}`, () => {
    me = null
    go('#/login')
  })
  const push = pushSettings()
  attention.root.append(push.section)
  cleanup = () => {
    attention.dispose()
    push.dispose()
  }

  const render = async () => {
    try {
      const hosts = await guarded(api.hosts())
      hostNames = new Map(hosts.map((host) => [host.id, host.name]))
      attention.render()
      if (hosts.length === 0) {
        mount(list, h('p', { class: 'hint' }, '还没有主机。在下面添加一台。'))
        return
      }
      mount(list, ...hosts.map((host) => hostRow(host, render, err)))
    } catch (e) {
      err.show(e)
    }
  }

  mount(
    app,
    h(
      'div',
      { class: 'page' },
      h(
        'header',
        { class: 'top' },
        h('h1', {}, '主机'),
        h('a', { class: 'task-link', href: '#/tasks' }, '任务'),
        h('span', { class: 'spacer' }),
        h('span', { class: 'hint' }, me?.username || ''),
        h(
          'button',
          {
            class: 'small secondary',
            onclick: async () => {
              await api.logout().catch(() => {})
              clearComposerDrafts()
              clearChats()
              clearTabs()
              clearStartDrafts()
              me = null
              go('#/login')
            },
          },
          '退出登录',
        ),
      ),
      err.el,
      attention.root,
      list,
      addHostForm(render),
      version ? h('small', { class: 'hint' }, `AgentGate ${version}`) : null,
    ),
  )
  await render()
}

function hostRow(host: Host, refresh: () => void, err: ReturnType<typeof errorBox>) {
  return h(
    'div',
    { class: 'row' },
    h(
      'div',
      { class: 'grow', onclick: () => go(`#/host/${host.id}`) },
      h('div', { class: 'name' }, host.name),
      h('div', { class: 'hint' }, `${host.username}@${host.address}:${host.port}`),
      h('div', { class: 'hint mono' }, host.host_key ? `指纹 ${host.host_key}` : '尚未连接过'),
    ),
    h('button', { class: 'small', onclick: () => go(`#/host/${host.id}`) }, '打开'),
    host.host_key
      ? h(
          'button',
          {
            class: 'small secondary',
            title: '主机重装系统后公钥会变，确认无误后点这里重新信任',
            onclick: async () => {
              if (!confirm(`确定要重置 ${host.name} 的主机指纹吗？只有在你确认主机重装过时才这样做。`)) return
              try {
                await guarded(api.resetHostKey(host.id))
                refresh()
              } catch (e) {
                err.show(e)
              }
            },
          },
          '重置指纹',
        )
      : null,
    h(
      'button',
      {
        class: 'small danger',
        onclick: async () => {
          if (!confirm(`删除主机 ${host.name}？（不影响主机上正在运行的程序）`)) return
          try {
            await guarded(api.deleteHost(host.id))
            refresh()
          } catch (e) {
            err.show(e)
          }
        },
      },
      '删除',
    ),
  )
}

function addHostForm(onAdded: () => void) {
  const err = errorBox()
  const name = h('input', { placeholder: '名称，例如 我的虚拟机' })
  const address = h('input', { placeholder: '地址，例如 10.1.130.42 或 127.0.0.1' })
  const port = h('input', { type: 'number', value: '22', min: '1', max: '65535' })
  const username = h('input', { placeholder: 'SSH 用户名' })
  const authType = h(
    'select',
    {},
    h('option', { value: 'password' }, '密码'),
    h('option', { value: 'key' }, '私钥'),
  )
  const password = h('input', { type: 'password', placeholder: 'SSH 密码', autocomplete: 'off' })
  const key = h('textarea', { placeholder: '粘贴私钥（-----BEGIN OPENSSH PRIVATE KEY----- …）', rows: 5, hidden: true })
  authType.addEventListener('change', () => {
    password.hidden = authType.value !== 'password'
    key.hidden = authType.value !== 'key'
  })

  return h(
    'form',
    {
      class: 'card',
      onsubmit: async (e: Event) => {
        e.preventDefault()
        err.clear()
        try {
          await guarded(
            api.createHost({
              name: name.value.trim(),
              address: address.value.trim(),
              port: Number(port.value) || 22,
              username: username.value.trim(),
              auth_type: authType.value,
              password: authType.value === 'password' ? password.value : undefined,
              private_key: authType.value === 'key' ? key.value : undefined,
            }),
          )
          ;(e.target as HTMLFormElement).reset()
          password.hidden = false
          key.hidden = true
          onAdded()
        } catch (e) {
          err.show(e)
        }
      },
    },
    h('h2', {}, '添加主机'),
    name,
    h('div', { class: 'pair' }, address, port),
    username,
    authType,
    password,
    key,
    h('p', { class: 'hint' }, '凭据会用主密钥加密后保存在网关的数据库里，不会再发回浏览器。'),
    err.el,
    h('button', { type: 'submit' }, '添加'),
  )
}

// ---------- 某台主机的 tmux 会话 ----------

async function hostView(id: number) {
  const err = errorBox()
  const list = h('div', { class: 'list' }, h('p', { class: 'hint' }, '正在连接主机，列出 tmux 会话…'))
  const newName = h('input', { value: 'main', placeholder: '会话名', pattern: '[A-Za-z0-9_\\-]{1,64}' })
  let host: Host | undefined

  mount(
    app,
    h(
      'div',
      { class: 'page' },
      h(
        'header',
        { class: 'top' },
        h('button', { class: 'small secondary', onclick: () => go('#/hosts') }, '← 主机'),
        h('h1', { id: 'host-title' }, '主机'),
      ),
      err.el,
      list,
      h(
        'form',
        {
          class: 'card',
          onsubmit: (e: Event) => {
            e.preventDefault()
            const n = newName.value.trim()
            if (!/^[A-Za-z0-9_-]{1,64}$/.test(n)) return err.show('会话名只能包含字母、数字、_ 和 -')
            go(`#/term/${id}/${n}`)
          },
        },
        h('h2', {}, '打开或新建会话'),
        h('p', { class: 'hint' }, '同名会话存在就接入，不存在就新建。在里面运行 claude、codex 等，关掉网页它们也会继续跑。'),
        h('div', { class: 'pair' }, newName, h('button', { type: 'submit' }, '打开')),
      ),
    ),
  )

  try {
    host = (await guarded(api.hosts())).find((x) => x.id === id)
    if (!host) return err.show('主机不存在')
    document.getElementById('host-title')!.textContent = host.name
    const res = await guarded(api.sessions(id))
    if (!res.tmux) {
      mount(list, h('p', { class: 'error' }, '这台主机没有安装 tmux。请先在主机上安装（sudo apt install tmux），否则断线后程序会被关掉。'))
      return
    }
    if (res.sessions.length === 0) {
      mount(list, h('p', { class: 'hint' }, '还没有 tmux 会话。在下面新建一个。'))
      return
    }
    mount(
      list,
      ...res.sessions.map((s) =>
        h(
          'div',
          { class: 'row' },
          h(
            'div',
            { class: 'grow' },
            h('div', { class: 'name mono' }, s.name),
            h(
              'div',
              { class: 'hint' },
              `${s.windows} 个窗口 · 创建于 ${timeAgo(s.created)}` + (s.attached ? ` · ${s.attached} 处正在使用` : ''),
            ),
          ),
          s.valid
            ? h('button', { class: 'small', onclick: () => go(`#/term/${id}/${s.name}`) }, '接入')
            : h('span', { class: 'hint' }, '名字含特殊字符，无法从网页接入'),
        ),
      ),
    )
  } catch (e) {
    mount(list)
    err.show(e)
  }
}

// ---------- 终端 ----------

async function termView(id: number, session: string) {
  let name = `主机 ${id}`
  const params = hashParams()
  const taskId = params.get('task')
  const role = params.get('role')
  if ((taskId !== null || role !== null) && (!taskId || !/^\d+$/.test(taskId) || (role !== 'lead' && role !== 'reviewer'))) {
    return go('#/tasks')
  }
  const task: TaskTerminal | undefined = taskId && (role === 'lead' || role === 'reviewer') ? { id: taskId, role } : undefined
  const from = params.get('from')
  let back = `#/host/${id}`
  if (from === 'attention') back = '#/hosts'
  if (from === 'tasks') back = '#/tasks'
  if (task) back = `#/tasks/${task.id}${from === 'chat' ? '/chat' : ''}`
  const currentHash = location.hash
  try {
    const host = (await guarded(api.hosts())).find((x) => x.id === id)
    if (host) name = host.name
  } catch {
    return
  }
  if (location.hash !== currentHash) return
  const v = terminalView(id, name, session, () => go(back), task)
  mount(app, v.root)
  cleanup = v.dispose
  wakeTerminal = () => {
    if (location.hash === currentHash && v.wake() === false) void route()
  }
}

// ---------- 路由 ----------

async function route() {
  cleanup?.()
  cleanup = null
  wakeTerminal = null
  const path = location.hash.replace(/^#/, '').split('?')[0] || '/'

  if (path === '/setup') return setupView()

  if (!me) {
    try {
      const st = await api.status()
      version = st.version ?? ''
      if (st.setup_needed) return setupView()
      me = st.user ?? null
    } catch (e) {
      mount(app, h('div', { class: 'card narrow error' }, '无法连接网关：' + (e as Error).message))
      return
    }
  }
  if (!me) {
    rememberReturnLink()
    return path === '/login' ? loginView() : go('#/login')
  }
  if (path === '/login') return go('#/tasks')
  if (path === '/' || path === '/tasks') {
    const controller = new AbortController()
    cleanup = () => controller.abort()
    return mount(app, startView(guarded, go, controller.signal))
  }

  let m: RegExpMatchArray | null
  const detail = path.match(/^\/tasks\/(\d+)$/)
  if (path === '/board' || detail) {
    const controller = new AbortController()
    cleanup = () => controller.abort()
    if (detail) return mount(app, taskDetailView(Number(detail[1]), guarded, controller.signal))
    const board = tasksView(guarded, go, controller.signal)
    decorateBoard(board)
    return mount(app, board)
  }
  if ((m = path.match(/^\/tasks\/(\d+)\/chat$/))) {
    const view = chatView(Number(m[1]), guarded)
    mount(app, view.root)
    const detach = attachWorkspace(view.root, Number(m[1]), guarded)
    cleanup = () => { detach(); view.dispose() }
    return
  }
  if ((m = path.match(/^\/host\/(\d+)$/))) return hostView(Number(m[1]))
  if ((m = path.match(/^\/term\/(\d+)\/([A-Za-z0-9_-]{1,64})$/))) return termView(Number(m[1]), m[2])
  return hostsView()
}

window.addEventListener('hashchange', () => void route())
navigator.serviceWorker?.addEventListener('message', (event) => {
  if (event.data?.type === 'agentgate:notification-open' && event.data.hash === location.hash) {
    wakeTerminal?.()
  }
})
void route()
