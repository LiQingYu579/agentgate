
import { h } from './dom'

// Reports are model output. Format the supported Markdown as DOM text and keep
// link labels without following targets from temporary review worktrees.
function inline(text: string): (string | HTMLElement)[] {
  const nodes: (string | HTMLElement)[] = []
  const tokens = /`([^`\n]+)`|\*\*(.+?)\*\*|\[([^\]\n]+)\]\((?:[^()\n]|\([^()\n]*\))*\)/g
  let start = 0
  for (const match of text.matchAll(tokens)) {
    const index = match.index
    if (start < index) nodes.push(text.slice(start, index))
    if (match[1]) nodes.push(h('code', {}, match[1]))
    else if (match[2]) nodes.push(h('strong', {}, ...inline(match[2])))
    else nodes.push(h('span', { class: 'report-reference' }, ...inline(match[3])))
    start = index + match[0].length
  }
  if (start < text.length) nodes.push(text.slice(start))
  return nodes
}

const listItem = /^(\d+\.|[-*+])\s+(.+)$/
const heading = /^(?:#{1,6}\s+(.+)|\*\*([^*]+)\*\*)$/
const fence = /^(\x60{3,}|~{3,})/
const tableRule = /^\|?\s*:?-{3,}:?\s*(?:\|\s*:?-{3,}:?\s*)+\|?$/

function cells(line: string): string[] {
  // An escaped pipe belongs to the cell, as does a pipe inside inline code.
  const clean = line.trim().replace(/^\||\|$/g, '')
  return (clean.match(/(?:\\\||\x60[^\x60]*\x60|[^|])+/g) ?? [])
    .map((cell) => cell.trim().replace(/\\\|/g, '|'))
}

export function formatReviewReport(report: string) {
  const body = h('div', { class: 'review-report' })
  const lines = report.split(/\r?\n/).map((line) => line.trimEnd())
  let index = 0
  const startsBlock = (at: number) => !lines[at]?.trim() || heading.test(lines[at].trim()) ||
    listItem.test(lines[at].trimStart()) || fence.test(lines[at].trimStart()) || tableRule.test(lines[at + 1] ?? '')
  while (index < lines.length) {
    const line = lines[index++].trim()
    if (!line) continue
    const title = heading.exec(line)
    const code = fence.exec(line)
    const item = listItem.exec(line)
    if (title) {
      body.append(h('h4', {}, ...inline(title[1] ?? title[2])))
    } else if (code) {
      const block: string[] = []
      const end = new RegExp('^' + code[1][0] + '{' + code[1].length + ',}\\s*$')
      while (index < lines.length && !end.test(lines[index].trim())) block.push(lines[index++])
      if (index < lines.length) index++
      body.append(h('pre', {}, h('code', {}, block.join('\n'))))
    } else if (line.includes('|') && tableRule.test(lines[index] ?? '')) {
      index++
      const labels = cells(line)
      const table = h('table', {}, h('thead', {}, h('tr', {}, ...labels.map((label) => h('th', { scope: 'col' }, ...inline(label))))))
      const rows = h('tbody')
      while (index < lines.length && lines[index].includes('|') && lines[index].trim()) {
        const row = cells(lines[index])
        if (row.length !== labels.length) break
        index++
        rows.append(h('tr', {}, ...row.map((cell) => h('td', {}, ...inline(cell)))))
      }
      table.append(rows)
      body.append(h('div', { class: 'review-table' }, table))
    } else if (item) {
      const ordered = item[1].endsWith('.')
      const list = ordered ? h('ol', { start: Number(item[1].slice(0, -1)) }) : h('ul')
      let entry: RegExpExecArray | null = item
      while (entry) {
        const paragraph = [entry[2]]
        while (index < lines.length && !startsBlock(index)) paragraph.push(lines[index++].trim())
        list.append(h('li', {}, ...inline(paragraph.join(' '))))
        entry = listItem.exec(lines[index]?.trimStart() ?? '')
        if (!entry || entry[1].endsWith('.') !== ordered) break
        index++
      }
      body.append(list)
    } else {
      const paragraph = [line]
      while (index < lines.length && !startsBlock(index)) paragraph.push(lines[index++].trim())
      body.append(h('p', {}, ...inline(paragraph.join('\n'))))
    }
  }
  return body
}
