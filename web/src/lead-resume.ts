import { api } from './api'
import { h, mount } from './dom'

const commandPattern = /^(?:codex resume|bash \/[A-Za-z0-9_./-]+\/scripts\/resume-lead\.sh) [a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}$/

// Never send a newline, switch sessions or interrupt a running program.
export function leadResume(task: number, send: (command: string) => boolean) {
  const body = h('div', { role: 'status' })
  const panel = h('div', { class: 'lead-resume', hidden: true }, body)
  let checking = false
  const show = (text: string) => mount(body, h('span', {}, text))
  const open = async () => {
    if (checking) return
    panel.hidden = !panel.hidden
    if (panel.hidden) return
    checking = true
    show('正在核对主做终端…')
    try {
      const status = await api.leadStatus(task)
      const command = status.command
      if (status.state !== 'shell' || !command || !commandPattern.test(command) || !status.source_task) {
        show(status.detail)
        return
      }
      const source = status.source_task === task ? '本任务原对话' : `沿用任务 #${status.source_task} 的历史对话`
      const fill = h('button', { type: 'button', onclick: async () => {
        if (checking || panel.hidden || fill.disabled) return
        checking = true
        fill.disabled = true
        try {
          const again = await api.leadStatus(task)
          if (!panel.isConnected || panel.hidden || again.state !== 'shell' || again.command !== command ||
              again.source_task !== status.source_task || !send(command)) {
            show('终端或对话已变化，未填入。请关闭后重新检查。')
            return
          }
          show('已填入，请核对命令后按 Enter。接回后返回任务页点「重新检查」。')
        } catch {
          show('复查失败，未填入。请关闭后重新检查。')
        } finally {
          checking = false
        }
      } }, '填入接回命令')
      mount(body, h('strong', {}, `${source} · ${status.thread?.slice(0, 8)}`),
        h('div', {}, '确认终端显示 $ 且输入行为空。填入后由你按 Enter 执行。'), fill)
    } catch {
      show('无法检查主做。请确认本任务已启用投递。')
    } finally {
      checking = false
    }
  }
  return [h('button', { type: 'button', onclick: open }, '接回主做'), panel]
}
