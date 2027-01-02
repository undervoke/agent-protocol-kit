// Compacts or renames the running Claude Code session when message.CompactIdle or
// session.Host.Rename asks for it with a file, and keeps the usage of its context
// in a file for session.Host.ContextUsage. A request through the inbox would reach
// the model wherever this plugin does not run.
import type { EngineInterface, Register } from 'claude-code'

type Answer = { outcome: string; reason: string }

// compact settles nothing when /clear or /resume put another conversation in
// this process: nobody asked for its summary.
async function compact($: EngineInterface, session: string): Promise<Answer | undefined> {
  const { state } = await $.session.info()
  // Nothing may be awaited between this and the compaction.
  if ((await $.session.id()) !== session) return
  if (state?.status !== 'idle') {
    const doing = state?.waitingFor ? `waiting: ${state.waitingFor}` : state?.status ?? 'in an unknown state'
    return { outcome: 'refused', reason: `Claude Code is ${doing}` }
  }
  try {
    const { skip } = await $.session.compact()
    if (skip !== undefined) return { outcome: 'cancelled', reason: skip }
    return { outcome: 'completed', reason: 'Claude Code compacted the session' }
  } catch (error) {
    const reason = error instanceof Error ? error.message : String(error)
    const outcome = reason.includes('compacts between turns') ? 'refused'
      : /(Not enough|No) messages to compact/.test(reason) ? 'nothing_to_compact' : 'failed'
    return { outcome, reason }
  }
}

async function settle($: EngineInterface, session: string, id: string) {
  const answer = await compact($, session)
  // The answer belongs in the transcript of the session that was asked.
  if (!answer || (await $.session.id()) !== session) return
  // The model never reads a system row, and one without text is not drawn.
  await $.session.append({ message: { type: 'system', name: 'agent-protocol-kit.compacted', content: [], data: { id, ...answer } } })
}

// rename waits for the end of a turn by itself. The command would do so in the
// queue of this process, where /clear or /resume can put another conversation
// before it runs.
async function rename($: EngineInterface, session: string, title: string): Promise<Answer> {
  for (;;) {
    const { state } = await $.session.info()
    // Nothing may be awaited between this and the command.
    if ((await $.session.id()) !== session) return { outcome: 'refused', reason: 'Claude Code left the session before its turn ended' }
    if (state?.status === 'idle' || state?.waitingFor === 'dialog open') break
    await $.clock.sleep(500)
  }
  try {
    const { text } = await $.command.run({ command: 'rename', args: title })
    return { outcome: 'renamed', reason: text ?? '' }
  } catch (error) {
    return { outcome: 'refused', reason: error instanceof Error ? error.message : String(error) }
  }
}

// answer leaves the file for Rename, or removes it when nobody waits for it.
async function answer($: EngineInterface, path: string, content: Answer) {
  await $.fs.write(`${path}.new`, JSON.stringify(content))
  await $.fs.rename(`${path}.new`, path)
  await $.clock.sleep(5000)
  await $.fs.remove(path).catch(() => {})
}

// A request is <session>.<id>.json. Whoever removes the file has it: this
// process, another one with the session open, or the one who asked taking it
// back.
async function take($: EngineInterface, session: string, id: string, path: string, log: (error: unknown) => void) {
  const { until, title } = JSON.parse(await $.fs.read(path))
  if ((await $.clock.now()) > until) return // whoever asked takes it back
  await $.fs.remove(path)
  if (title === undefined) return settle($, session, id)
  // Not awaited, so that the next request is taken while this one waits.
  rename($, session, title).then(content => answer($, path.replace(/json$/, 'answer'), content)).catch(log)
}

async function root($: EngineInterface) {
  return `${(await $.env.get('CLAUDE_CONFIG_DIR')) || `${await $.env.get('HOME')}/.claude`}/apk`
}

// look has a directory for each kind of request, because an earlier version of
// this plugin compacts for whatever it finds in the first.
async function look($: EngineInterface, kind: 'compact' | 'rename') {
  const directory = `${await root($)}/${kind}`
  const session = await $.session.id()
  for (const { name } of await $.fs.list(directory).catch(() => [])) {
    if (!name.startsWith(`${session}.`) || !name.endsWith('.json')) continue
    const log = (error: unknown) => $.ui.log(`agent-protocol-kit: ${name}: ${error}`, { to: 'debug' })
    await take($, session, name.slice(session.length + 1, -'.json'.length), `${directory}/${name}`, log).catch(log)
  }
}

// measure estimates nothing at the provider. Only after the first answer does
// Claude Code know whether a model gets a smaller window than its own.
// The usage does not tell of the variable, and Claude Code ignores it where it
// waits for the limit of the model, which it calls auto.
async function measure($: EngineInterface) {
  const { context } = await $.session.usage({ breakdown: 'summary' })
  const { tokens: used, window, breakdown } = context
  if (!breakdown) return
  const settled = used !== undefined || breakdown.autocompactSource !== 'model-default'
  const override = breakdown.autocompactSource === 'auto' ? undefined : await $.env.get('CLAUDE_AUTOCOMPACT_PCT_OVERRIDE')
  return {
    percent: Number.parseFloat(override ?? '') || 0, // as Claude Code reads it
    model: await $.session.model(), used, window, autoCompact: breakdown.isAutoCompactEnabled,
    ...(settled && { compactWindow: breakdown.rawMaxTokens, compactsAt: breakdown.autoCompactThreshold }),
  }
}

// keep writes the file when something changed. Another process with the session
// open can end and remove it, so its absence counts as a change.
async function keep($: EngineInterface) {
  const session = await $.session.id()
  const usage = await measure($)
  // /clear or /resume can have put another conversation in this process.
  if (!usage || (await $.session.id()) !== session) return
  const path = `${await root($)}/usage/${session}.json`
  const text = JSON.stringify(usage)
  if ((await $.fs.read(path).catch(() => '')) === text) return
  await $.fs.write(`${path}.new`, text)
  await $.fs.rename(`${path}.new`, path)
}

export const register: Register = on => {
  on('session.start', async ($, e, next) => {
    if (e.isInteractive) {
      $.clock.every(500, () => look($, 'compact'))
      $.clock.every(500, () => look($, 'rename'))
      $.clock.every(2000, () => keep($).catch(error => $.ui.log(`agent-protocol-kit: usage: ${error}`, { to: 'debug' })))
    }
    return next(e)
  })
  on('session.end', async ($, e, next) => {
    await $.fs.remove(`${await root($)}/usage/${e.sessionId}.json`).catch(() => {})
    return next(e)
  })
}
