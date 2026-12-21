import { api, type Host, type LeadOptions } from './api'
import { h, mount } from './dom'

type Guard = <T>(request: Promise<T>) => Promise<T>
const field = (label: string, input: HTMLElement) => h('label', { class: 'task-field' }, label, input)

export function launchForm(host: Host, guard: Guard, go: (hash: string) => void) {
  const root = h('div', { class: 'launch' })
  const title = h('input', { required: true, maxLength: 120, placeholder: '例如，修复登录后的跳转' })
  const load = async () => {
    mount(root, h('p', { role: 'status' }, '正在读取项目和 Codex 选项…'))
    try {
      const options = await guard(api.leadOptions(host.id))
      render(options)
    } catch (error) {
      mount(root, h('p', { class: 'error' }, String(error)), h('button', { type: 'button', onclick: load }, '重试'))
    }
  }
  function render({ project, models, history }: LeadOptions) {
    const model = h('select', { required: true }, ...(models ?? []).map(m =>
      h('option', { value: m.model, selected: m.isDefault }, m.model)))
    const effort = h('select', { required: true })
    const sync = () => {
      const item = models?.find(m => m.model === model.value)
      mount(effort, ...(item?.efforts ?? []).map(value => h('option', { value, selected: value === item?.defaultReasoningEffort }, value)))
    }
    model.addEventListener('change', sync)
    sync()
    const search = h('input', { type: 'search', placeholder: '按任务名或编号查找' })
    const source = h('select', {})
    const original = h('a', { class: 'task-link', hidden: true }, '打开原任务')
    const hint = h('p', { class: 'hint' })
    const submit = h('button', { type: 'submit' })
    const select = () => {
      original.hidden = !Number(source.value)
      original.href = `#/tasks/${Number(source.value)}`
      submit.textContent = original.hidden ? '新开独立主做' : '沿用对话新建任务'
      hint.textContent = original.hidden ? '创建后填写需求。主做在独立目录工作，交付后由后台评审。'
        : '复制这段对话的上下文。代码从当前项目版本开始，原任务的改动不会复制过来。'
    }
    const filter = () => {
      const q = search.value.trim().toLowerCase()
      const matches = history.filter(item => `#${item.id} ${item.title}`.toLowerCase().includes(q))
      mount(source, h('option', { value: '0' }, '使用全新对话'),
        ...matches.map(item => h('option', { value: String(item.id) }, `#${item.id} · ${item.title}`)))
      select()
      if (q && !matches.length) hint.textContent = '未找到匹配的历史任务。可以清空搜索或使用全新对话。'
    }
    search.addEventListener('input', filter)
    source.addEventListener('change', select)
    filter()
    const error = h('p', { class: 'error', role: 'alert', hidden: true })
    const form = h('form', { class: 'task-form' },
      h('strong', {}, `当前项目 · ${project}（${host.name}）`),
      history.length ? field('搜索历史任务', search) : null,
      field('主做对话', source), original, hint,
      ...(models?.length ? [field('任务名称', title),
        h('div', { class: 'launch-options' }, field('主做模型', model), field('推理强度', effort)),
        h('p', { class: 'hint' }, '选项来自本机 Codex。实际可用范围取决于账号权限。'),
        error, h('div', { class: 'task-actions' }, submit)] :
        [h('p', { class: 'error' }, '无法读取 Codex 模型，请检查登录或绑定已有终端。'),
          h('button', { type: 'button', class: 'secondary', onclick: load }, '重新读取')]))
    let last = '', key = ''
    form.addEventListener('submit', async event => {
      event.preventDefault()
      if (!models?.length || submit.disabled || !title.value.trim()) return
      const data = { title: title.value.trim(), model: model.value, effort: effort.value, source: Number(source.value) }
      if (last !== JSON.stringify(data)) {
        key = Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join('')
        last = JSON.stringify(data)
      }
      const inputs = [title, model, effort, search, source, submit]
      inputs.forEach(input => { input.disabled = true })
      error.hidden = true
      submit.textContent = '正在准备独立工作目录…'
      try {
        const result = await guard(api.launch(host.id, { ...data, key }))
        if (form.isConnected) go(`#/tasks/${result.id}`)
      } catch (err) {
        inputs.forEach(input => { input.disabled = false })
        select()
        error.hidden = false
        error.textContent = err instanceof Error ? err.message : String(err)
      }
    })
    mount(root, form)
  }
  void load()
  return root
}
