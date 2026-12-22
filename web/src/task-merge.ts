import { api, type MergeState, type TaskDetail } from './api'
import { h, mount } from './dom'

type Guard = <T>(request: Promise<T>) => Promise<T>

export const mergeLabel: Record<MergeState, string> = {
  merging: '正在合并', unknown: '合并结果待核对', queued: '已合并 · 等待复测',
  checking: '已合并 · 正在复测', failed: '已合并 · 复测未通过', passed: '已合并 · 复测通过',
}

export function previewPanel(task: TaskDetail, guard: Guard, refresh: () => Promise<void>) {
  const event = task.latest
  if (!task.target || !event || (event.kind !== 'submit' && event.kind !== 'approved')) return null
  const m = task.merge
  if (m) {
    const detail = {
      merging: '正在核对分支并执行本地合并，请勿重复操作。',
      unknown: '请在电脑核对目标分支和工作区，系统不会自动重试。',
      queued: '可离开此页，网关会在独立目录复测合并的提交。',
      checking: '检查正在后台运行，可稍后回来查看结果。',
      failed: '本地分支已更新，未自动回滚。请查看复测记录并在电脑上处理。',
      passed: '本地分支已更新，复测通过。没有推送到远端。',
    }
    return h('div', { class: 'merge-preview', role: 'status' },
      h('strong', {}, `${task.project} → ${task.target} · ${event.revision.slice(0, 12)}`),
      h('p', {}, detail[m.state]), m.error ? h('p', { class: 'error' }, m.error) : null,
      h('small', { class: 'hint' }, `操作时间 ${new Date(m.started_at * 1000).toLocaleString()}`))
  }
  const output = h('div', { role: 'status', 'aria-live': 'polite' })
  const button = h('button', { type: 'button', class: 'secondary' }, '只读合并预演')
  button.addEventListener('click', async () => {
    if (button.disabled) return
    button.disabled = true
    mount(output, h('p', { class: 'hint' }, '正在临时副本中检查合并冲突…'))
    try {
      const p = await guard(api.mergePreview(task.id, event.id, event.revision))
      if (p.target !== task.target || p.revision !== event.revision) throw new Error('预演结果已变化，请刷新任务。')
      const warnings = [
        p.moved ? '目标分支已移动，请核对新增或改写的提交。' : '',
        p.dirty ? '目标目录有未提交的改动，本次未计入。' : '',
        p.task_dirty ? '任务目录有未提交的改动，本次仅检查已交付的版本。' : '',
      ].filter(Boolean)
      const conflicts = p.conflicts.length
      mount(output,
        h('strong', { class: conflicts || warnings.length ? 'preview-warning' : 'preview-clear' },
          conflicts ? `有冲突 · ${conflicts} 个文件` : warnings.length ? '提交间无冲突，仍需核对' : '提交间无冲突'),
        ...warnings.map(note => h('p', {}, note)),
        ...(conflicts ? [h('ul', {}, ...p.conflicts.map(path => h('li', {}, h('code', {}, path))))] : []),
        h('p', { class: 'hint' }, `起点 ${p.base.slice(0, 12)} · 目标 ${p.head.slice(0, 12)} · 交付 ${p.revision.slice(0, 12)}`),
        h('small', { class: 'hint' }, `检查于 ${new Date().toLocaleTimeString()}，分支变化后请重新预演。`))
      if (event.kind !== 'approved') {
        output.append(h('p', { class: 'hint' }, '评审通过后，请重新预演再确认合并。'))
      } else if (p.blocked) {
        output.append(h('p', { class: 'preview-warning' }, p.blocked))
      } else if (!conflicts && !warnings.length && p.proof && p.expires && p.head === p.base) {
        const confirm = h('button', { type: 'button' }, '确认合并并复测')
        const action = h('div', { class: 'merge-confirm' },
          h('strong', {}, `将本地 ${task.project} / ${p.target} 更新到 ${p.revision.slice(0, 12)}`),
          h('p', {}, '只快进到已评审的提交，不推送。复测失败时保留合并结果。'),
          h('small', { class: 'hint' }, `请在 ${new Date(p.expires * 1000).toLocaleTimeString()} 前确认，过期可重新预演。`),
          confirm)
        output.append(action)
        confirm.addEventListener('click', async () => {
          if (confirm.disabled || button.disabled) return
          if (!window.confirm(`确认更新本地分支 ${task.project} / ${p.target}？\n${p.head.slice(0, 12)} → ${p.revision.slice(0, 12)}\n合并后会运行项目检查，不会推送。`)) return
          confirm.disabled = button.disabled = true
          confirm.textContent = '正在核对并合并…'
          try {
            await guard(api.confirmMerge(task.id, event.id, p))
            mount(output, h('p', {}, '已合并，正在读取复测状态…'))
          } catch (err) {
            mount(output, h('p', { class: 'error' }, err instanceof Error ? err.message : String(err)),
              h('p', {}, '请刷新核对结果后再操作。'))
          } finally {
            await refresh()
            button.disabled = false
          }
        })
      }
    } catch (err) {
      mount(output, h('p', { class: 'error' }, err instanceof Error ? err.message : String(err)))
    } finally {
      button.disabled = false
      button.textContent = '重新预演'
    }
  })
  return h('div', { class: 'merge-preview' },
    h('div', { class: 'task-actions' }, button,
      h('span', { class: 'hint' }, `对比本地 ${task.target}，不会合并或推送。`)), output)
}
