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
  function render({ project, projects, models, history, claude_review }: LeadOptions) {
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
    const reviewer = h('select', {},
      h('option', { value: 'codex' }, 'Codex · 独立评审'),
      h('option', { value: 'manual' }, '人工评审'),
      h('option', { value: 'claude', disabled: !claude_review }, claude_review ? 'Claude Code · 仅看差异' : 'Claude Code · 未配置'))
    const reviewModel = h('select', {}, h('option', { value: '' }, '使用网关默认模型'),
      ...(models ?? []).map(m => h('option', { value: m.model }, m.model)))
    const reviewEffort = h('select', {})
    const limit = h('select', {},
      h('option', { value: '0' }, '关闭 · 由我决定'),
      h('option', { value: '1' }, '最多 1 轮'),
      h('option', { value: '2' }, '最多 2 轮'))
    const reworkHint = h('p', { class: 'hint' })
    limit.addEventListener('change', updateReviewer)
    const reviewOptions = h('div', { class: 'launch-options' },
      field('评审模型', reviewModel), field('评审推理强度', reviewEffort))
    const reviewHint = h('p', { class: 'hint' })
    const syncReview = () => {
      const item = models?.find(m => m.model === reviewModel.value)
      mount(reviewEffort, ...(item ? item.efforts.map(value =>
        h('option', { value, selected: value === item.defaultReasoningEffort }, value))
        : [h('option', { value: '' }, '网关默认')]))
      updateReviewer()
    }
    function updateReviewer() {
      reviewOptions.hidden = reviewer.value !== 'codex'
      if (reviewOptions.hidden) limit.value = '0'
      reworkHint.hidden = !Number(limit.value)
      reworkHint.textContent = '发现问题时，主做可自动改代码、提交并再次评审，会消耗模型额度。缺少检查记录时暂停，最终由你确认。'
      limit.disabled = reviewOptions.hidden
      reviewEffort.disabled = reviewOptions.hidden || !reviewModel.value
      reviewHint.textContent = reviewer.value === 'manual' ? '自测通过后等你查看改动并决定，无需调用评审模型。'
        : reviewer.value === 'claude' ? '将任务名称、交付说明、复审意见和代码差异发送给 Anthropic。仅看差异，不运行测试。'
        : '自测通过后由独立 Codex 检查提交。评审模型可与主做不同，返工沿用本次选择。'
    }
    reviewer.addEventListener('change', updateReviewer)
    reviewModel.addEventListener('change', syncReview)
    syncReview()
    const original = h('a', { class: 'task-link', hidden: true }, '打开原任务')
    const hint = h('p', { class: 'hint' })
    const submit = h('button', { type: 'submit' })
    const projectInput = h('select', { required: true },
      ...(projects ?? []).map(p => h('option', { value: p.id }, p.name)))
    const target = h('select', { required: true })
    const base = h('small', { class: 'hint', role: 'status' })
    const selectedProject = () => projects?.find(p => p.id === projectInput.value)
    const selectedBranch = () => selectedProject()?.branches.find(b => b.name === target.value)
    const select = () => {
      original.hidden = !Number(source.value)
      original.href = `#/tasks/${Number(source.value)}`
      submit.textContent = original.hidden ? '新开独立主做' : '沿用对话新建任务'
      hint.textContent = original.hidden ? '创建后填写需求。主做在独立目录工作，交付后按下方设置评审。'
        : '复制这段对话的上下文。代码从所选分支的起点开始，原任务的改动不会复制过来。'
    }
    const filter = () => {
      const q = search.value.trim().toLowerCase()
      const matches = (projects ? selectedProject()?.history ?? [] : history).filter(item => `#${item.id} ${item.title}`.toLowerCase().includes(q))
      mount(source, h('option', { value: '0' }, '使用全新对话'),
        ...matches.map(item => h('option', { value: String(item.id) }, `#${item.id} · ${item.title}`)))
      select()
      if (q && !matches.length) hint.textContent = '未找到匹配的历史任务。可以清空搜索或使用全新对话。'
    }
    search.addEventListener('input', filter)
    source.addEventListener('change', select)
    const updateBranch = () => {
      const branch = selectedBranch()
      submit.disabled = !!projects && !branch
      base.textContent = branch ? `起点 ${branch.head.slice(0, 12)} · 新任务在独立分支工作，不会直接改动 ${branch.name}。`
        : '没有可用的本地目标分支，请检查项目或切换到其他项目。'
    }
    const updateProject = () => {
      search.value = ''
      mount(target, ...(selectedProject()?.branches ?? []).map(b => h('option', { value: b.name }, b.name)))
      updateBranch()
      filter()
    }
    projectInput.addEventListener('change', updateProject)
    target.addEventListener('change', updateBranch)
    updateProject()
    const error = h('p', { class: 'error', role: 'alert', hidden: true })
    const form = h('form', { class: 'task-form' },
      ...(projects ? [field('项目', projectInput), field('目标分支', target), base]
        : [h('strong', {}, `当前项目 · ${project}（${host.name}）`)]),
      (projects ? projects.some(p => p.history.length) : history.length) ? field('搜索历史任务', search) : null,
      field('主做对话', source), original, hint,
      ...(models?.length ? [field('任务名称', title),
        h('div', { class: 'launch-options' }, field('主做模型', model), field('推理强度', effort)),
        h('p', { class: 'hint' }, '选项来自本机 Codex。实际可用范围取决于账号权限。'),
        field('评审方式', reviewer), reviewOptions, reviewHint,
        h('div', {}, field('自动返工', limit), reworkHint),
        !claude_review ? h('small', { class: 'hint' }, '这台网关尚未配置 Claude Code 评审程序或专用密钥。') : null,
        error, h('div', { class: 'task-actions' }, submit)] :
        [h('p', { class: 'error' }, '无法读取 Codex 模型，请检查登录或绑定已有终端。'),
          h('button', { type: 'button', class: 'secondary', onclick: load }, '重新读取')]))
    let last = '', key = ''
    form.addEventListener('submit', async event => {
      event.preventDefault()
      if (!models?.length || submit.disabled || !title.value.trim()) return
      const review = reviewer.value === 'manual' || reviewer.value === 'claude'
        ? { review_agent: reviewer.value as 'manual' | 'claude' }
        : reviewModel.value ? { review_agent: 'codex' as const, review_model: reviewModel.value, review_effort: reviewEffort.value } : {}
      const branch = selectedBranch()
      if (projects && !branch) return
      const selection = branch ? { project_id: projectInput.value, target: branch.name, base: branch.head } : {}
      const data = { ...selection, ...review, ...(Number(limit.value) ? { rework_limit: Number(limit.value) } : {}), title: title.value.trim(), model: model.value, effort: effort.value, source: Number(source.value) }
      if (last !== JSON.stringify(data)) {
        key = Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join('')
        last = JSON.stringify(data)
      }
      const inputs = [projectInput, target, title, model, effort, search, source, reviewer, reviewModel, reviewEffort, limit, submit]
      inputs.forEach(input => { input.disabled = true })
      error.hidden = true
      submit.textContent = '正在准备独立工作目录…'
      try {
        const result = await guard(api.launch(host.id, { ...data, key }))
        if (form.isConnected) go(`#/tasks/${result.id}`)
      } catch (err) {
        inputs.forEach(input => { input.disabled = false })
        select()
        updateReviewer()
        error.hidden = false
        error.textContent = err instanceof Error ? err.message : String(err)
      }
    })
    mount(root, form)
  }
  void load()
  return root
}
