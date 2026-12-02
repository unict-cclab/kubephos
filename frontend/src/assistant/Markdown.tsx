import {Fragment} from 'react'

// A small, safe Markdown renderer for Angelo's answers: paragraphs, headings, lists, code
// blocks, inline code and bold. It builds React elements and never turns text into HTML.
export function Markdown({text}: {text: string}) {
  return <>{blocks(text).map((block, index) => {
    switch (block.kind) {
      case 'code': return <pre key={index}><code>{block.text}</code></pre>
      case 'heading': return <p key={index} className="markdown-heading"><Inline text={block.text} /></p>
      case 'list': {
        const List = block.ordered ? 'ol' : 'ul'
        return <List key={index}>{block.items.map((item, position) => <li key={position}><Inline text={item} /></li>)}</List>
      }
      default: return <p key={index}>{block.text.split('\n').map((line, position) => <Fragment key={position}>{position > 0 && <br />}<Inline text={line} /></Fragment>)}</p>
    }
  })}</>
}

type Block = {kind: 'code' | 'heading' | 'paragraph'; text: string} | {kind: 'list'; ordered: boolean; items: string[]}
const fence = /^\s*```/
const listItem = /^\s*(?:[-*+]|(\d+)[.)])\s+(.*)$/
const heading = /^#{1,6}\s+(.*)$/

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
    for (; index < lines.length && lines[index].trim() && !fence.test(lines[index]) && !listItem.test(lines[index]) && !heading.test(lines[index]); index++) paragraph.push(lines[index])
    if (paragraph.length) result.push({kind: 'paragraph', text: paragraph.join('\n')})
    else index++
  }
  return result
}

function Inline({text}: {text: string}) {
  return <>{text.split(/(`[^`\n]+`|\*\*[^*\n]+\*\*)/).map((part, index) =>
    part.length > 2 && part.startsWith('`') && part.endsWith('`') ? <code key={index}>{part.slice(1, -1)}</code>
      : part.length > 4 && part.startsWith('**') && part.endsWith('**') ? <strong key={index}>{part.slice(2, -2)}</strong>
        : part)}</>
}
