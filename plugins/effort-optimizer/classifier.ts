import { EffortScale } from './effort-scale.ts'

const BEN_FRAMEWORK = `Ask these four questions in this order and stop at the first yes:

1. Will the person go back and forth with the assistant on this, or is it a simple task? Then low.
   Examples: brainstorming options, quick rewrites (friendlier, shorter), sorting or tagging items, short summaries, rough first drafts or outlines, small tweaks to something already made, simple questions.
2. Would a hidden mistake cost money, a client, trust or a wrong decision, OR does the prompt demand rigorous multi-part conceptual/analytical synthesis (e.g. formal philosophy, scientific/legal critique, explicit adversarial self-objections, or strict methodological rigor)? Then high.
   Examples: checking numbers across sources, open-ended analysis with no set path (why did churn go up), reviewing a contract for risk, fact-checking, going through long documents, verifying and testing work made at a lower level, building or fixing a skill, deep philosophical or theoretical investigations comparing schools rigorously.
3. Is the person handing off a long, hard and critical job (or exhaustive multi-part treatise/audit with strict completion criteria) and walking away, with no time to answer questions? All three must be true. Then xhigh.
   Examples: a full research report from a year of calls and tickets, reviewing a 50 page agreement before signing, an investor pitch deck as the best one shot, an exhaustive multi-part treatise with adversarial objections and formal rigor. Answer max only when the prompt asks for the deepest possible work and says it is critical; otherwise xhigh.
4. Everything else is medium: everyday writing, repurposing content, meeting summaries with decisions and next steps, standard reports in a set format, quick research before a call. If you are not sure, medium.

A task being long alone does not make it high, EXCEPT when paired with strict analytical rigor, critical stakes, or formal evaluation criteria. Simple rule-following formatting stays low or medium.
A prompt that has the assistant change code, files, data or a database, or run a job of many steps, is never low.
In code work: diagnosing a bug, explaining how code behaves, or reviewing a diff is at least medium; an architecture decision, security work, concurrency/consistency invariants, or a data/database migration is high.
If the prompt only approves, answers a question, or says to go on with earlier work (yes, go, ok, do it, option 2), judge the work it starts: read the assistant's last reply to see what that work is.`

/**
 * Samples long prompts cleanly (head + tail) and judges effort levels dynamically against EffortScale.
 */
export class EffortClassifier {
  private readonly scale: EffortScale

  constructor(scale: EffortScale = new EffortScale()) {
    this.scale = scale
  }

  static samplePrompt(text: string, maxChars = 4000): string {
    const s = String(text || '')
    if (s.length <= maxChars || maxChars < 400) return s
    const headLen = Math.floor(maxChars * 0.6)
    const tailLen = Math.floor(maxChars * 0.375)
    const omitted = s.length - headLen - tailLen
    return `${s.slice(0, headLen)}\n\n[... ${omitted} chars omitted ...]\n\n${s.slice(-tailLen)}`
  }

  static cleanWhy(raw: string): string {
    return String(raw || '')
      .replace(/\s*[—–]\s*/g, ', ')
      .replace(/\bship(s|ped|ping)?\b/gi, 'publish')
      .replace(/\s+/g, ' ')
      .trim()
      .replace(/^["'`\s]+|["'`\s.]+$/g, '')
      .slice(0, 90)
  }

  buildStandalonePrompt(text: string, lastReply: string, now: string): string {
    const levelEnum = this.scale.allLevels().join('|')
    return `You pick the effort level an AI assistant should use for one prompt. Effort sets how much time, reading and checking the assistant spends, and how many decisions it makes alone. It is not how smart the assistant is.

${BEN_FRAMEWORK}

The person's own level for this chat: ${now || 'unknown'}

Assistant's last reply (first 1200 characters, for context):
<reply>
${lastReply || '(none, this is the first prompt)'}
</reply>

The new prompt:
<prompt>
${EffortClassifier.samplePrompt(text, 4000)}
</prompt>

Reply with JSON only: {"level": "${levelEnum}", "why": "the reason in under 12 plain words"}`
  }

  buildOrchestratorPrompt(
    text: string,
    lastReply: string,
    currentPlanner: string,
    currentExecutor: string,
  ): string {
    const levelEnum = this.scale.allLevels().join('|')
    return `You pick two effort levels for an Orchestrator setup (Planner + Executor) on one prompt.
- "planner" sets how deeply the Planner model inspects, reasons, and designs the plan.
- "executor" sets how deeply the Executor model thinks while editing files, running commands, and implementing steps.

For "planner", ${BEN_FRAMEWORK}

For "executor":
- If planner is low, executor is low.
- If the task is plan-only / forbids editing files, or consists mostly of mechanical edits, boilerplate, or following a clear checklist, executor is low or medium (even when planner is high).
- If implementation actually executes changes requiring tricky debugging, multi-file invariants, security-sensitive edits, concurrency/financial consistency, or database/data migrations, executor is high (or xhigh only when critical and handed off).

Current levels for this chat: Planner=${currentPlanner || 'unknown'}, Executor=${currentExecutor || 'unknown'}

Assistant's last reply (first 1200 characters, for context):
<reply>
${lastReply || '(none, this is the first prompt)'}
</reply>

The new prompt:
<prompt>
${EffortClassifier.samplePrompt(text, 4000)}
</prompt>

Reply with JSON only: {"planner": "${levelEnum}", "executor": "${levelEnum}", "why": "the reason in under 12 plain words"}`
  }

  parseStandalonePick(raw: string): { level: string; why: string } | null {
    const m = /\{[\s\S]*\}/.exec(String(raw || ''))
    if (!m) return null
    try {
      const j = JSON.parse(m[0]) as { level?: unknown; why?: unknown }
      const level = this.scale.normalize(j.level)
      if (!level) return null
      return { level, why: EffortClassifier.cleanWhy(typeof j.why === 'string' ? j.why : '') }
    } catch {
      return null
    }
  }

  parseOrchestratorPick(raw: string): { planner: string; executor: string; why: string } | null {
    const m = /\{[\s\S]*\}/.exec(String(raw || ''))
    if (!m) return null
    try {
      const j = JSON.parse(m[0]) as { planner?: unknown; executor?: unknown; why?: unknown }
      const planner = this.scale.normalize(j.planner)
      const executor = this.scale.normalize(j.executor)
      if (!planner || !executor) return null
      return {
        planner,
        executor,
        why: EffortClassifier.cleanWhy(typeof j.why === 'string' ? j.why : ''),
      }
    } catch {
      return null
    }
  }
}
