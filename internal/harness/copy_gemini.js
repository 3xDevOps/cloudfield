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
  records.forEach(({ record }, at) => {
    if (record.type !== 'user' || messages.has(record.id)) return
    const text = textOf(record)
    if (text && !text.startsWith('<session_context>')) messages.set(record.id, { id: record.id, text, at })
  })
  return [...messages.values()]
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
  const id = crypto.randomUUID()
  const lines = original.slice(0, message.at).map(({ line, record }) => {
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
