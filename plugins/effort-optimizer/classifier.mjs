export const LEVELS = ['low', 'medium', 'high', 'xhigh', 'max']

export const NAMES = {
  low: 'Low',
  medium: 'Medium',
  high: 'High',
  xhigh: 'Extra high',
  max: 'Max',
}

export function norm(s) {
  const t = String(s || '').toLowerCase().replace(/[^a-z]/g, '')
  if (t === 'extrahigh' || t === 'xhigh') return 'xhigh'
  return t
}

export function asLevel(v) {
  if (typeof v !== 'string') return ''
  const t = norm(v)
  return LEVELS.includes(t) ? t : ''
}

export function cleanWhy(raw) {
  return String(raw || '')
    .replace(/\s*[—–]\s*/g, ', ')
    .replace(/\bship(s|ped|ping)?\b/gi, 'publish')
    .replace(/\s+/g, ' ')
    .trim()
    .replace(/^["'`\s]+|["'`\s.]+$/g, '')
    .slice(0, 90)
}

/**
 * Clamps a requested effort level to what the target model family supports in agy.
 */
export function clampLevelForModel(level, modelId = '') {
  const lvl = asLevel(level)
  if (!lvl) return ''
  const id = String(modelId || '').toLowerCase()

  if (/gpt-oss-120b/.test(id)) return 'medium'
  if (/neon|hydrogen/.test(id)) {
    return lvl === 'max' ? 'xhigh' : lvl
  }
  if (/carbon|argon|flash|claude/.test(id)) {
    return lvl === 'xhigh' || lvl === 'max' ? 'high' : lvl
  }
  return lvl === 'max' ? 'xhigh' : lvl
}

const BEN_FRAMEWORK = `Ask these four questions in this order and stop at the first yes:

1. Will the person go back and forth with the assistant on this, or is it a simple task? Then low.
   Examples: brainstorming options, quick rewrites (friendlier, shorter), sorting or tagging items, short summaries, rough first drafts or outlines, small tweaks to something already made, simple questions.
2. Would a hidden mistake cost money, a client, trust or a wrong decision? Then high.
   Examples: checking numbers across sources, open-ended analysis with no set path (why did churn go up), reviewing a contract for risk, fact-checking, going through long documents, verifying and testing work made at a lower level, building or fixing a skill.
3. Is the person handing off a long, hard and critical job and walking away, with no time to answer questions? All three must be true. Then xhigh.
   Examples: a full research report from a year of calls and tickets, reviewing a 50 page agreement before signing, an investor pitch deck as the best one shot. Answer max only when the prompt asks for the deepest possible work and says it is critical; otherwise xhigh.
4. Everything else is medium: everyday writing, repurposing content, meeting summaries with decisions and next steps, standard reports in a set format, quick research before a call. If you are not sure, medium.

A task being long does not make it high. Rule-following work stays low or medium.
A prompt that has the assistant change code, files, data or a database, or run a job of many steps, is never low.
In code work: diagnosing a bug, explaining how code behaves, or reviewing a diff is at least medium; an architecture decision, security work, or a data or database migration is high.
If the prompt only approves, answers a question, or says to go on with earlier work (yes, go, ok, do it, option 2), judge the work it starts: read the assistant's last reply to see what that work is.`

export function buildStandalonePrompt(text, lastReply, now) {
  return `You pick the effort level an AI assistant should use for one prompt. Effort sets how much time, reading and checking the assistant spends, and how many decisions it makes alone. It is not how smart the assistant is.

${BEN_FRAMEWORK}

The person's own level for this chat: ${now || 'unknown'}

Assistant's last reply (first 1200 characters, for context):
<reply>
${lastReply || '(none, this is the first prompt)'}
</reply>

The new prompt:
<prompt>
${String(text || '').slice(0, 4000)}
</prompt>

Reply with JSON only: {"level": "low|medium|high|xhigh|max", "why": "the reason in under 12 plain words"}`
}

export function buildOrchestratorPrompt(text, lastReply, currentPlanner, currentExecutor) {
  return `You pick two effort levels for an Orchestrator setup (Planner + Executor) on one prompt.
- "planner" sets how deeply the Planner model inspects, reasons, and designs the plan.
- "executor" sets how deeply the Executor model thinks while editing files, running commands, and implementing steps.

For "planner", ${BEN_FRAMEWORK}

For "executor":
- If planner is low, executor is low.
- If the task is mostly mechanical edits, boilerplate, running commands, or following an explicit checklist/plan, executor is low or medium (even when planner is high).
- If implementation requires tricky debugging, multi-file invariants, security-sensitive edits, or database/data migrations, executor is high (or xhigh only when critical and handed off).

Current levels for this chat: Planner=${currentPlanner || 'unknown'}, Executor=${currentExecutor || 'unknown'}

Assistant's last reply (first 1200 characters, for context):
<reply>
${lastReply || '(none, this is the first prompt)'}
</reply>

The new prompt:
<prompt>
${String(text || '').slice(0, 4000)}
</prompt>

Reply with JSON only: {"planner": "low|medium|high|xhigh|max", "executor": "low|medium|high|xhigh|max", "why": "the reason in under 12 plain words"}`
}

export function parseStandalonePick(raw) {
  const m = /\{[\s\S]*\}/.exec(String(raw || ''))
  if (!m) return null
  try {
    const j = JSON.parse(m[0])
    const level = asLevel(j.level)
    if (!level) return null
    return { level, why: cleanWhy(typeof j.why === 'string' ? j.why : '') }
  } catch {
    return null
  }
}

export function parseOrchestratorPick(raw) {
  const m = /\{[\s\S]*\}/.exec(String(raw || ''))
  if (!m) return null
  try {
    const j = JSON.parse(m[0])
    const planner = asLevel(j.planner)
    const executor = asLevel(j.executor)
    if (!planner || !executor) return null
    return {
      planner,
      executor,
      why: cleanWhy(typeof j.why === 'string' ? j.why : ''),
    }
  } catch {
    return null
  }
}
