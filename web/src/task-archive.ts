import { api, type TaskDetail } from './api'
import { h, mount } from './dom'

type Guard = <T>(request: Promise<T>) => Promise<T>

export function archivePanel(task: TaskDetail, guard: Guard, refresh: () => Promise<void>) {
  const event = task.latest
  if (event?.kind !== 'approved' || task.merge?.state !== 'passed') return null
  const archived = Boolean(task.archived_at)
  const work = task.worktree
  const identity = { event: event.id, revision: event.revision, version: task.archive_version ?? 0 }
  const result = h('div', { role: 'status', 'aria-live': 'polite' })
  const actions = h('div', { class: 'task-actions' })
  const toggle = h('button', { type: 'button', class: 'secondary' }, archived ? '取消归档' : '归档任务')
  const check = h('button', { type: 'button', class: 'secondary' }, '检查能否清理')
  let busy = false
  async function run(action: () => Promise<void>) {
    if (busy) return
    busy = toggle.disabled = check.disabled = true
    try {
      await action()
    } catch (err) {
      mount(result, h('p', { class: 'error' }, err instanceof Error ? err.message : '请刷新并核对任务状态。'))
      await refresh()
    } finally {
      busy = toggle.disabled = check.disabled = false
    }
  }
  toggle.addEventListener('click', () => run(async () => {
    await guard(api.archive(task.id, { ...identity, archive: !archived }))
    await refresh()
  }))
  if (!task.cleaning) actions.append(toggle)
  if (archived && !task.cleaning && !task.cleaned_at && work?.ready) {
    actions.append(check)
    check.addEventListener('click', () => run(async () => {
      mount(result, h('p', {}, '正在检查本地文件、分支和会话…'))
      const p = await guard(api.checkCleanup(task.id, identity))
      if (!p.proof || !p.expires || p.directory !== work.directory || p.branch !== work.branch) {
        throw new Error('工作目录已变化，请刷新后重新检查。')
      }
      const remove = h('button', { type: 'button', class: 'secondary archive-remove' }, '确认清理工作目录')
      mount(result, h('p', {}, '检查通过。仅移除下面的任务目录，保留分支、提交和评审记录。两分钟内有效。'),
        h('code', {}, p.directory), remove)
      remove.addEventListener('click', () => {
        if (busy || remove.disabled || !window.confirm(`确认移除任务 #${task.id} 的工作目录？\n${p.directory}\n保留分支 ${p.branch} 和交付记录。取消归档不会还原目录。`)) return
        remove.disabled = true
        return run(async () => {
          await guard(api.cleanup(task.id, { ...identity, proof: p.proof, expires: p.expires, confirm: true }))
          mount(result, h('p', {}, '工作目录已清理。'))
          await refresh()
        })
      })
    }))
  }
  return h('section', { class: 'task-archive', 'aria-label': '归档与清理' },
    h('strong', {}, archived ? '已归档' : '任务归档'),
    h('p', { class: 'hint' }, task.cleaning ? '正在清理或结果待核对。如果长时间没有更新，请在电脑上核对工作目录。' :
      task.cleaned_at ? '工作目录已清理，分支和交付记录已保留。取消归档仅改变列表分组。' :
        !archived ? '归档后可在任务列表的「已归档」中找到。不会结束会话或删除文件。' :
          work?.ready ? '可选清理独立工作目录。请先保存工作并退出主做终端，清理时不要同时编辑。' : '未找到工作目录或原项目，请在电脑上核对。'),
    actions, result)
}
