// Lists the messages people sent in Gemini CLI conversation argv[1], one JSON
// line, then reads the id of one and copies the conversation up to it. Gemini
// has no command for either, so this reads the file its --acp mode loads: an
// append-only journal, where the lines before a message are the state it was
// sent into.
const fs = require('fs'), os = require('os'), path = require('path'), crypto = require('crypto')
const session = process.argv[1]
const home = path.join(process.env.GEMINI_CLI_HOME || os.homedir(), '.gemini')
const project = JSON.parse(fs.readFileSync(path.join(home, 'projects.json'), 'utf8')).projects[fs.realpathSync(process.cwd())]
if (!project) throw new Error('Gemini CLI has no conversations for this folder')
const chats = path.join(home, 'tmp', project, 'chats')

const read = (file) => fs.readFileSync(file, 'utf8').split('\n').filter((line) => line.trim()).map((line) => {
  const record = JSON.parse(line)
  if (!['id', 'sessionId', '$set', '$patch', '$rewindTo'].some((key) => key in record)) throw new Error('unknown record in ' + file)
  return { line, record }
})
const idOf = (records) => records.reduce((id, { record }) => record.$set?.sessionId ?? ('id' in record ? undefined : record.sessionId) ?? id, undefined)
const textOf = ({ content }) => typeof content === 'string' ? content
  : [content ?? []].flat().map((part) => typeof part === 'string' ? part : part.text ?? '').join('')
const sent = (records) => {
  const messages = new Map()
  let written = []
  records.forEach(({ record }, at) => {
    // Compression writes the messages it keeps again under new ids, then a
    // patch that removes the old ones. A prompt is followed by a $set.
    if (record.$patch?.removeIds) written.forEach((id) => messages.delete(id))
    if (!('id' in record)) written = []
    if (record.type !== 'user' || messages.has(record.id)) return
    const text = textOf(record)
    if (!text || text.startsWith('<session_context>')) return
    messages.set(record.id, { id: record.id, text, at })
    written.push(record.id)
  })
  return [...messages.values()]
}
// Gemini does not load a conversation without a message, which interrupted
// turns leave: it takes them back. It ignores commands and context there.
const isEmpty = (records) => {
  const left = new Map()
  for (const { record } of records) {
    if ('$rewindTo' in record) {
      const ids = [...left.keys()]
      ids.slice(Math.max(0, ids.indexOf(record.$rewindTo))).forEach((id) => left.delete(id))
    } else if (record.$patch) (record.$patch.removeIds ?? []).forEach((id) => left.delete(id))
    else if ('id' in record) left.set(record.id, (record.type === 'user' && !/^(\/|\?|<session_context>|<hook_context>|$)/.test(textOf(record).trim())) || (record.type === 'gemini' && !!(textOf(record).trim() || record.toolCalls?.length)))
  }
  return ![...left.values()].includes(true)
}
const print = (value) => fs.writeSync(1, JSON.stringify(value) + '\n')

const found = fs.readdirSync(chats).filter((name) => name.endsWith(`-${session.slice(0, 8)}.jsonl`))
  .map((name) => read(path.join(chats, name))).filter((records) => idOf(records) === session)
if (found.length !== 1) throw new Error(`Gemini CLI has ${found.length} files for this conversation`)
const [original] = found
const messages = sent(original)
print({ messages })

require('readline').createInterface({ input: process.stdin }).once('line', (chosen) => {
  const message = messages.find(({ id }) => id === chosen)
  if (!message) throw new Error('no such message')
  const kept = original.slice(0, message.at)
  if (isEmpty(kept)) {
    print({ empty: true })
    process.exit()
  }
  const id = crypto.randomUUID()
  const lines = kept.map(({ line, record }) => {
    if (record.$set?.sessionId) record.$set.sessionId = id
    else if (record.sessionId && !('id' in record)) record.sessionId = id
    else return line
    return JSON.stringify(record)
  })
  const file = path.join(chats, `session-${new Date().toISOString().slice(0, 16).replace(':', '-')}-${id.slice(0, 8)}.jsonl`)
  fs.writeFileSync(file + '.tmp', lines.join('\n') + '\n', { flag: 'wx', mode: 0o600 })
  fs.renameSync(file + '.tmp', file)
  print({ id, messages: sent(read(file)) })
  process.exit()
})
