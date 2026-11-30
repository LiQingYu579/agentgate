// dom.ts：一个很小的建元素工具，代替 React 之类的框架。
// 所有文字都通过 textContent 设置，不拼 HTML 字符串，所以主机名、
// 会话名里就算有 <script> 也只会显示成文字（防 XSS）。

type Child = Node | string | null | undefined | false
type Props = Record<string, any>

export function h<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  props: Props = {},
  ...children: Child[]
): HTMLElementTagNameMap[K] {
  const el = document.createElement(tag)
  for (const [k, v] of Object.entries(props)) {
    if (v === undefined || v === null || v === false) continue
    if (k.startsWith('on') && typeof v === 'function') {
      el.addEventListener(k.slice(2).toLowerCase(), v)
    } else if (k === 'class') {
      el.className = v
    } else if (k in el && k !== 'list') {
      ;(el as any)[k] = v
    } else {
      el.setAttribute(k, v === true ? '' : String(v))
    }
  }
  for (const c of children) {
    if (c === null || c === undefined || c === false) continue
    el.append(typeof c === 'string' ? document.createTextNode(c) : c)
  }
  return el
}

export function mount(root: HTMLElement, ...nodes: Node[]) {
  root.replaceChildren(...nodes)
}

export function timeAgo(unix: number): string {
  if (!unix) return ''
  const s = Math.max(0, Date.now() / 1000 - unix)
  if (s < 60) return '刚刚'
  if (s < 3600) return `${Math.floor(s / 60)} 分钟前`
  if (s < 86400) return `${Math.floor(s / 3600)} 小时前`
  return `${Math.floor(s / 86400)} 天前`
}
