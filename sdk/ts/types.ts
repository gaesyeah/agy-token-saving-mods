export type EffortLevel = string

export type HookEventName =
  | 'SessionStart'
  | 'PreInvocation'
  | 'PostInvocation'
  | 'PreToolUse'
  | 'PostToolUse'
  | 'Stop'

export type LogLevel = 'debug' | 'info' | 'warn' | 'error'

export type NoticeTone = 'info' | 'freeze' | 'warn' | 'success' | 'error'

export interface ModsPaths {
  home: string
  geminiDir: string
  agyDir: string
  configDir: string
  modsDir: string
  logsDir: string
  stateDir: string
  repoRoot: string
}

export interface ModsConfig {
  effortOrder: string[]
  roles: Record<
    string,
    {
      models?: string[]
      preferPatterns: string[]
      preferEffort: string
      fallback: string[]
    }
  >
  orchestrator: {
    executorHints: string[]
  }
  cacheAlarm: {
    bustTokens: number
    hotWindowSec?: number
  }
  catalog: {
    cacheHours: number
  }
  helper: {
    agentName: string
    timeoutMs: number
  }
  logging: {
    level: LogLevel | string
    maxBytes: number
    keepBytes: number
  }
  prices: Array<{
    pattern: string
    name: string
    input: number
    output: number
    cacheRead: number
  }>
}

export interface ModStore {
  get<T = unknown>(key: string): Promise<T | undefined>
  set(key: string, value: unknown): Promise<void>
  all(): Promise<Record<string, unknown>>
  patch(obj: Record<string, unknown>): Promise<Record<string, unknown>>
}

export interface ModelStep {
  stepIndex: number
  createdAt?: string
  model: string
  inputTokens: number
  cacheReadTokens: number
  outputTokens: number
  thinkingTokens: number
  content: string
}

export interface TranscriptSummary {
  userInputs: Array<{ stepIndex: number; text: string }>
  modelSteps: ModelStep[]
  lastUser: { stepIndex: number; text: string } | null
  lastAssistant: string
  lastModel: ModelStep | null
  previousModel: ModelStep | null
  distinctModels: string[]
}

export interface ModsUsage {
  input_tokens?: number
  output_tokens?: number
  cache_read_tokens?: number
  cache_creation_input_tokens?: number
  thinking_tokens?: number
}

export interface SpendRow {
  mod: string
  model: string
  calls: number
  in: number
  out: number
  usd: number
}

export interface ScreenStatus {
  rawLines: string[]
  modelLabel: string
  isOrchestrator: boolean
  plannerLabel?: string
  variantBadge?: string
  stale?: boolean
}

export interface ScreenSnapshot {
  lines: string[]
  cols: number
  rows: number
  status: ScreenStatus
}

export interface ModelsCatalog {
  fetchedAt: number
  families: Record<string, string[]>
  discoveredLevels?: string[]
}

export interface HookEvent {
  hookEventName: HookEventName
  conversationId?: string
  workspacePaths?: string[]
  transcriptPath?: string
  artifactDirectoryPath?: string
  modelName?: string
  lastUserInput?: string
  cwd?: string
  invocationNum?: number
  initialNumSteps?: number
  executionNum?: number
  terminationReason?: string
  continuationActive?: boolean
  [key: string]: unknown
}

export interface HookResult {
  injectSteps?: Array<Record<string, unknown>>
  terminationBehavior?: '' | 'terminate' | 'force_continue'
  decision?: 'allow' | 'deny' | 'ask' | 'force_ask' | string
  reason?: string
  permissionOverrides?: string[]
  overwrite?: Record<string, unknown>
  overwriteResult?: string
}

export interface CommandInput {
  command: string
  args: string[]
  rawArgs: string
  event?: HookEvent
}

export interface CommandResult {
  handled: boolean
  markdown: string
  title?: string
}

export interface DispatchMeta {
  lsAddress?: string
  csrfToken?: string
}

export interface PTYLeaseAPI {
  readonly leaseId: string
  readScreen(): Promise<ScreenSnapshot | null>
  setInputBuffering(enabled: boolean): Promise<void>
  promptBar(text: string, acceptKeys: string[], timeoutMs?: number): Promise<{ ok: boolean; key: string }>
  sendKeys(data: string): Promise<void>
  waitReady(timeoutMs?: number): Promise<boolean>
  waitForScreen(contains: string[], timeoutMs?: number): Promise<{ matched: boolean; snapshot?: ScreenSnapshot }>
  release(): Promise<void>
}

export interface ModLoggerAPI {
  log(level: LogLevel, msg: string): Promise<void>
  debug(msg: string): Promise<void>
  info(msg: string): Promise<void>
  warn(msg: string): Promise<void>
  error(msg: string): Promise<void>
}

export interface ModContextAPI {
  readonly paths: ModsPaths
  config(): Promise<ModsConfig>
  switches(): Promise<Record<string, unknown>>
  readSwitches(): Promise<Record<string, unknown>>
  writeSwitches(set: Record<string, unknown>): Promise<void>
  log(input: { file: string; level?: LogLevel; line: string }): Promise<void>
  modLogger(modName: string): ModLoggerAPI
  append(input: { path: string; text: string }): Promise<void>
  ledger(row: Record<string, unknown>): Promise<void>
  store(modName: string): ModStore
  chatState(modName: string, conversationId: string): ModStore
  spent(input: { mod: string; model: string; usage: ModsUsage }): Promise<void>
  spend(): Promise<{ today: SpendRow[]; week: SpendRow[] }>
  parseTranscript(filePath?: string): Promise<TranscriptSummary>
  modelsCatalog(opts?: { refresh?: boolean; backgroundRefresh?: boolean }): Promise<ModelsCatalog>
  clampEffort(level: string, modelId?: string): Promise<string>
  modelComplete(input: {
    mod: string
    role?: string
    fallback?: string
    candidates?: string[]
    prompt: string
    timeoutMs?: number
  }): Promise<{ ok: boolean; model: string; text: string; usage?: ModsUsage; error?: string }>
  sys: {
    openUrl(target: string): Promise<void>
    copyClipboard(text: string): Promise<void>
  }
  pty: {
    isAvailable(): Promise<boolean>
    readScreen(): Promise<ScreenSnapshot | null>
    notify(input: { tone: NoticeTone; text: string; durationMs?: number }): Promise<void>
    tryAcquire(owner: string): Promise<PTYLeaseAPI | null>
    setBypass(input: { mod: string; conversationId: string; hash: string; didSwitch: boolean }): Promise<void>
    consumeBypass(input: { mod: string; conversationId: string; hash: string }): Promise<{ matched: boolean; didSwitch: boolean }>
  }
  userMarkdown(markdown: string, systemText?: string): Record<string, unknown>
}

export type HookHandler = (ctx: ModContextAPI, event: HookEvent) => Promise<HookResult | void> | HookResult | void
export type CommandHandler = (ctx: ModContextAPI, input: CommandInput) => Promise<CommandResult | string> | CommandResult | string

export interface ModRegistrar {
  name: string
  on(eventName: HookEventName, handler: HookHandler): void
  command(name: string, handler: CommandHandler): void
}
