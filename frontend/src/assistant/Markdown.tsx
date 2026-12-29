import {Fragment, useContext} from 'react'
import {AnswerLinksContext, follow, split} from './answerLinks'

// A small, safe Markdown renderer for Angelo's answers: paragraphs, headings, lists, tables,
// rules, code blocks, inline code and bold. It builds React elements and never turns text
// into HTML. The moments and services it names lead to the charts, see answerLinks. Tables look like the other KubePhos tables and scroll sideways in their frame.
export function Markdown({text}: {text: string}) {
  return <>{blocks(text).map((block, index) => {
    switch (block.kind) {
      case 'code': return <pre key={index}><code>{block.text}</code></pre>
      case 'heading': return <p key={index} className="markdown-heading"><Inline text={block.text} /></p>
      case 'rule': return <hr key={index} />
      case 'list': {
        const List = block.ordered ? 'ol' : 'ul'
        return <List key={index}>{block.items.map((item, position) => <li key={position}><Inline text={item} /></li>)}</List>
      }
      case 'table': return <div key={index} className="markdown-table" tabIndex={0} role="region" aria-label="Table"><table>
        <thead><tr>{block.header.map((cell, column) => <th key={column} scope="col" data-align={block.align[column]}><Inline text={cell} /></th>)}</tr></thead>
        <tbody>{block.rows.map((row, position) => <tr key={position}>{row.map((cell, column) => <td key={column} data-align={block.align[column]}><Inline text={cell} /></td>)}</tr>)}</tbody>
      </table></div>
      default: return <p key={index}>{block.text.split('\n').map((line, position) => <Fragment key={position}>{position > 0 && <br />}<Inline text={line} /></Fragment>)}</p>
    }
  })}</>
}

type Align = 'center' | 'right' | undefined
type Block = {kind: 'code' | 'heading' | 'paragraph'; text: string} | {kind: 'rule'} | {kind: 'list'; ordered: boolean; items: string[]}
  | {kind: 'table'; header: string[]; align: Align[]; rows: string[][]}
const fence = /^\s*```/
const listItem = /^\s*(?:[-*+]|(\d+)[.)])\s+(.*)$/
const heading = /^#{1,6}\s+(.*)$/
const rule = /^\s*(?:-{3,}|\*{3,}|_{3,})\s*$/
const tableDivider = /^\s*\|?\s*:?-{3,}:?\s*(?:\|\s*:?-{3,}:?\s*)*\|?\s*$/

// A table starts with a row of cells and the divider under it.
const tableAt = (lines: string[], index: number) => lines[index].includes('|') && tableDivider.test(lines[index + 1] ?? '')

function cells(line: string): string[] {
  return line.trim().replace(/^\|/, '').replace(/(?<!\\)\|$/, '').split(/(?<!\\)\|/).map(cell => cell.trim().replace(/\\\|/g, '|'))
}

// Every row gets the header's columns; a column keeps the alignment its divider asks for.
function table(header: string[], divider: string, body: string[][]): Block {
  const align = cells(divider).map((cell): Align => cell.startsWith(':') && cell.endsWith(':') ? 'center' : cell.endsWith(':') ? 'right' : undefined)
  return {kind: 'table', header, align, rows: body.map(row => header.map((_, column) => row[column] ?? ''))}
}

export function blocks(text: string): Block[] {
  const lines = text.replace(/\r\n/g, '\n').split('\n')
  const result: Block[] = []
  let index = 0
  while (index < lines.length) {
    const line = lines[index]
    if (fence.test(line)) {
      const body: string[] = []
      for (index++; index < lines.length && !fence.test(lines[index]); index++) body.push(lines[index])
      index++
      result.push({kind: 'code', text: body.join('\n')})
      continue
    }
    if (tableAt(lines, index)) {
      const [header, divider] = [cells(line), lines[index + 1]]
      const body: string[][] = []
      for (index += 2; index < lines.length && lines[index].includes('|'); index++) body.push(cells(lines[index]))
      result.push(table(header, divider, body))
      continue
    }
    if (rule.test(line)) {
      result.push({kind: 'rule'})
      index++
      continue
    }
    const item = listItem.exec(line)
    if (item) {
      const ordered = item[1] !== undefined
      const items: string[] = []
      for (let next: RegExpExecArray | null = item; next && (next[1] !== undefined) === ordered; next = listItem.exec(lines[++index] ?? '')) items.push(next[2])
      result.push({kind: 'list', ordered, items})
      continue
    }
    const title = heading.exec(line)
    if (title) {
      result.push({kind: 'heading', text: title[1]})
      index++
      continue
    }
    const paragraph: string[] = []
    for (; index < lines.length && lines[index].trim() && !fence.test(lines[index]) && !tableAt(lines, index) && !rule.test(lines[index]) && !listItem.test(lines[index]) && !heading.test(lines[index]); index++) paragraph.push(lines[index])
    if (paragraph.length) result.push({kind: 'paragraph', text: paragraph.join('\n')})
    else index++
  }
  return result
}

function Inline({text}: {text: string}) {
  return <>{text.split(/(`[^`\n]+`|\*\*[^*\n]+\*\*)/).map((part, index) =>
    part.length > 2 && part.startsWith('`') && part.endsWith('`') ? <code key={index}><Linked text={part.slice(1, -1)} /></code>
      : part.length > 4 && part.startsWith('**') && part.endsWith('**') ? <strong key={index}><Linked text={part.slice(2, -2)} /></strong>
        : <Linked key={index} text={part} />)}</>
}

function Linked({text}: {text: string}) {
  const links = useContext(AnswerLinksContext)
  if (!links) return text
  return <>{split(text, links).map(({text, target}, index) => target
    ? <button key={index} type="button" className="link-button answer-link" title={links.name ? `Show in ${links.name}` : 'Show on the charts'} onClick={() => follow(links, target)}>{text}</button>
    : text)}</>
}
