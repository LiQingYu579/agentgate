// api.ts：和 Go 网关通信的所有 HTTP 请求都在这里。

export interface User {
  id: number
  username: string
}

export interface Host {
  id: number
  name: string
  address: string
  port: number
  username: string
  auth_type: 'password' | 'key'
  host_key: string
  created_at: number
  task_automatic?: boolean
}

export interface TmuxSession {
  name: string
  windows: number
  attached: number
  created: number
  valid: boolean
  identity?: string
}

export type TaskRole = 'lead' | 'reviewer'
export type MergeState = 'merging' | 'unknown' | 'queued' | 'checking' | 'passed' | 'failed'
export interface MergePreview {
  proof?: string
  expires?: number
  blocked?: string
  target: string
  head: string
  base: string
  revision: string
  moved: boolean
  dirty: boolean
  task_dirty: boolean
  conflicts: string[]
}
export interface LeadOptions {
  projects?: { id: string; name: string; history: LeadOptions['history']; branches: { name: string; head: string }[] }[]
  claude_review?: boolean
  project: string
  models: { model: string; isDefault: boolean; defaultReasoningEffort: string; efforts: string[] }[] | null
  history: { id: number; title: string }[]
}
export type TaskSession = { name: string; identity: string }
export type TaskEventKind = 'submit' | 'changes_requested' | 'approved'
export interface TaskDelivery {
  receipt_key?: string
  state: 'pending' | 'sending' | 'sent' | 'failed' | 'unknown' | 'superseded'
  detail?: string
  turn?: string
  checked_at?: number
}

export interface TaskDispatch extends TaskDelivery {
  id: number
  note: string
  created_at?: number
}

export interface TaskReview {
  verdict?: 'pass' | 'changes' | 'unverified'
  reason?: string
  return_event?: number
  state: 'queued' | 'running' | 'completed' | 'failed'
  result?: string
  commands?: { command: string; exit_code: number }[]
  error?: string
  started_at?: number
  finished_at?: number
}

export interface TaskHandoff {
  id: number
  revision: string
  state: 'queued' | 'running' | 'passed' | 'failed' | 'superseded'
  commands?: { command: string; exit_code: number }[]
  error?: string
  submission_id?: number
  after_event: number
  queued_at?: number
  started_at?: number
  finished_at?: number
}

export interface TaskEvent {
  delivery?: TaskDelivery
  id: number
  kind: TaskEventKind
  revision: string
  note: string
  created_at: number
  review?: TaskReview
}

interface LaunchSelection {
  project_id?: string
  target?: string
  base?: string
}
interface ReviewChoice {
  rework_limit?: number
  review_agent?: 'codex' | 'manual' | 'claude'
  review_model?: string
  review_effort?: string
}

interface ArchiveIdentity { event: number; revision: string; version: number }

export interface Task extends ReviewChoice {
  archive_version?: number
  archived_at?: number
  cleaned_at?: number
  cleaning?: boolean
  project?: string
  target?: string
  rework_used?: number
  rework_stopped?: boolean
  lead_model?: string
  lead_effort?: string
  chat?: boolean
  id: number
  title: string
  host_id: number | null
  lead: TaskSession
  reviewer: TaskSession
  latest: TaskEvent | null
}

export interface ChatMessage { id: string; role: 'user' | 'assistant'; text: string }
export interface ChatPage {
  read?: boolean
  approved?: boolean
  thread: string
  status: string
  last: string
  reply: string
  cursor?: string
  messages: ChatMessage[]
}

export interface LeadStatus {
  state: 'ready' | 'busy' | 'shell' | 'unbound' | 'offline' | 'mismatch' | 'unavailable'
  detail: string
  thread?: string
  command?: string
  source_task?: number
}

export interface TaskDetail extends Task {
  merge?: { state: MergeState; commands?: TaskReview['commands']; error?: string; started_at: number; finished_at?: number }
  history: TaskEvent[]
  review_repo?: string
  can_relay?: boolean
  handoff_command?: string
  handoffs?: TaskHandoff[]
  can_dispatch?: boolean
  pending_launch?: ReviewChoice & LaunchSelection & { key: string; model: string; effort: string; source: number }
  dispatches?: TaskDispatch[]
  worktree?: TaskWorktree
  review_items?: ReviewItem[]
}

export interface ReviewComment {
  path: string
  line: number
  revision: string
  side: 'base' | 'submission'
  body: string
}

export interface ReviewItem extends ReviewComment {
  id: number
  feedback_id: number
  resolved_by?: number
  reply_status?: 'addressed' | 'open' | 'disagrees'
  reply_note?: string
}

export type DiffComparison = 'base' | 'previous'

export interface TaskWorktree {
  directory: string
  branch: string
  base: string
  ready: boolean
}

export interface DiffFile {
  path: string
  old_path?: string
  added: number
  deleted: number
  binary?: boolean
}

export interface SubmissionDiff {
  base?: string
  revision: string
  files: DiffFile[]
  patch?: string
  truncated?: boolean
  previous?: string
}

export interface WorkbenchTask extends Task {
  merge_state?: MergeState
  review_state?: TaskReview['state']
  review_verdict?: TaskReview['verdict']
  delivery_state?: TaskDelivery['state']
  dispatch_state?: TaskDispatch['state']
  handoff_state?: TaskHandoff['state']
}

export interface Waiting {
  host_id: number
  session: string
  pane: string
  window: number
  index: number
  kind: 'permission' | 'question' | 'auth'
  since: string
  task_id?: number
  role?: TaskRole
}

export class ApiError extends Error {
  constructor(public status: number, message: string) {
    super(message)
  }
}

async function request<T>(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
  const headers: Record<string, string> = {}
  if (method !== 'GET') headers['X-Agentgate'] = '1' // 网关要求的防 CSRF 请求头
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  const resp = await fetch(path, {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
    credentials: 'same-origin',
    signal,
  })
  let data: any = {}
  try {
    data = await resp.json()
  } catch {
    if (resp.ok && method === 'GET') throw Error('网关响应不完整，请重试')
  }
  if (!resp.ok) throw new ApiError(resp.status, data?.error || `请求失败（${resp.status}）`)
  return data as T
}

// 切网时旧连接可能长时间没有结果。仅限制状态读取，写请求由调用方核对回执。
async function readStatus<T>(path: string, parent?: AbortSignal): Promise<T> {
  const controller = new AbortController()
  const cancel = () => controller.abort()
  if (parent?.aborted) cancel()
  else parent?.addEventListener('abort', cancel, { once: true })
  const timer = setTimeout(cancel, 15000)
  try {
    return await request<T>('GET', path, undefined, controller.signal)
  } finally {
    clearTimeout(timer)
    parent?.removeEventListener('abort', cancel)
  }
}

export const api = {
  status: () => request<{ setup_needed: boolean; user?: User; version?: string }>('GET', '/api/status'),
  setup: (token: string, username: string, password: string) =>
    request<{ user: User }>('POST', '/api/setup', { token, username, password }),
  login: (username: string, password: string) => request<{ user: User }>('POST', '/api/login', { username, password }),
  logout: () => request<{}>('POST', '/api/logout'),
  hosts: () => request<Host[]>('GET', '/api/hosts'),
  attention: (signal: AbortSignal) => request<Waiting[]>('GET', '/api/attention', undefined, signal),
  tasks: (signal?: AbortSignal) => readStatus<WorkbenchTask[]>('/api/tasks', signal),
  task: (id: number, signal?: AbortSignal) => readStatus<TaskDetail>(`/api/tasks/${id}`, signal),
  chat: (id: number, signal: AbortSignal, cursor = '', preview = false) =>
    readStatus<ChatPage>(`/api/tasks/${id}/chat?${preview ? 'preview=1' : 'cursor=' + encodeURIComponent(cursor)}`, signal),
  markChatRead: (id: number, thread: string, reply: string) =>
    request<boolean>('POST', `/api/tasks/${id}/chat/read`, { thread, reply }),
  sendChat: (id: number, data: {thread: string; after: string; text: string; key: string}) =>
    request<{turn: string}>('POST', `/api/tasks/${id}/chat`, data),
  submissionDiff: (task: number, submission: number, compare: DiffComparison, file?: number) => request<SubmissionDiff>('GET',
    `/api/tasks/${task}/submissions/${submission}/diff?compare=${compare}${file === undefined ? '' : `&file=${file}`}`),
  decideReviewItem: (task: number, item: number, submission: number, resolved: boolean) =>
    request<{resolved: boolean}>('POST', `/api/tasks/${task}/review-items/${item}`, { submission_id: submission, resolved }),
  leadStatus: (id: number) => request<LeadStatus>('GET', `/api/tasks/${id}/lead-status`),
  leadOptions: (id: number) => request<LeadOptions>('GET', `/api/hosts/${id}/lead-options`),
  launch: (id: number, data: ReviewChoice & LaunchSelection & { title: string; key: string; model: string; effort: string; source: number }) =>
    request<{ id: number }>('POST', `/api/hosts/${id}/launch`, data),
  dispatchTask: (id: number, note: string, thread: string) => request<{ id: number }>('POST', `/api/tasks/${id}/dispatch`, { note, thread }),
  feedbackDelivery: (id: number, event: number, key: string, action: 'retry' | 'check') =>
    request<{ ok: boolean }>('POST', `/api/tasks/${id}/feedback-delivery`, { event, receipt_key: key, action }),
  confirmMerge: (id: number, event: number, p: MergePreview) =>
    request<{ merged: boolean }>('POST', `/api/tasks/${id}/merge`, {
      event, revision: p.revision, target: p.target, head: p.head, expires: p.expires, proof: p.proof, confirm: true,
    }),
  archive: (id: number, data: ArchiveIdentity & { archive: boolean }) =>
    request<{ archived: boolean }>('POST', `/api/tasks/${id}/archive`, data),
  checkCleanup: (id: number, data: ArchiveIdentity) =>
    request<{ directory: string; branch: string; proof: string; expires: number }>('POST', `/api/tasks/${id}/cleanup`, data),
  cleanup: (id: number, data: ArchiveIdentity & { confirm: true; proof: string; expires: number }) =>
    request<{ cleaned: boolean }>('POST', `/api/tasks/${id}/cleanup`, data),
  mergePreview: (id: number, event: number, revision: string) =>
    request<MergePreview>('POST', `/api/tasks/${id}/merge-preview`, { event, revision }),
  prepareWorktree: (id: number) => request<TaskWorktree>('POST', `/api/tasks/${id}/worktree`),
  createTask: (data: { title: string; host_id: number; lead: TaskSession; reviewer?: TaskSession }) =>
    request<{ id: number }>('POST', '/api/tasks', data),
  stopRework: (id: number) => request<{ stopped: boolean }>('POST', `/api/tasks/${id}/stop-rework`, {}),
  taskEvent: (id: number, data: { after: number; kind: TaskEventKind; revision: string; note: string; automatic?: boolean; deliver?: boolean; comments?: ReviewComment[] }) =>
    request<TaskEvent>('POST', `/api/tasks/${id}/events`, data),
  pushConfig: (signal: AbortSignal) => request<{ enabled: boolean; public_key?: string }>('GET', '/api/push/config', undefined, signal),
  pushStatus: (endpoint: string, signal: AbortSignal) => request<{ active: boolean }>('POST', '/api/push/device', { endpoint }, signal),
  pushEnable: (subscription: PushSubscriptionJSON, signal: AbortSignal) => request<{}>('PUT', '/api/push/device', subscription, signal),
  pushDisable: (endpoint: string, signal: AbortSignal) => request<{}>('DELETE', '/api/push/device', { endpoint }, signal),
  createHost: (h: {
    name: string
    address: string
    port: number
    username: string
    auth_type: string
    password?: string
    private_key?: string
  }) => request<Host>('POST', '/api/hosts', h),
  deleteHost: (id: number) => request<{}>('DELETE', `/api/hosts/${id}`),
  resetHostKey: (id: number) => request<{}>('DELETE', `/api/hosts/${id}/hostkey`),
  sessions: (id: number, signal?: AbortSignal) =>
    request<{ tmux: boolean; sessions: TmuxSession[] }>('GET', `/api/hosts/${id}/sessions`, undefined, signal),
}
