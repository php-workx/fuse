export const decisions = ['SAFE', 'CAUTION', 'APPROVAL', 'BLOCKED', 'unknown'] as const;
export const sources = ['hook', 'run', 'codex-shell', 'mcp-proxy', 'shell', 'tui', 'web', 'unknown'] as const;
export const agents = ['claude', 'codex', 'manual', 'unknown'] as const;
export const analyses = ['complete', 'incomplete', 'unknown_simple', 'unknown'] as const;
export const policies = ['primary', 'default', 'last_known_good', 'invalid', 'unknown'] as const;
export const evidenceCodes = ['known_safe','user_policy','builtin_rule','hardcoded_block','known_risk','sensitive_redirect','unknown_command',
  'dynamic_executable','dynamic_target','dynamic_payload','dynamic_context','unsupported_shell_dialect','parse_error','wrapper_incomplete',
  'inspection_missing','inspection_truncated','inspection_unavailable','inspection_unsupported','file_inspected','analysis_budget_exhausted',
  'inline_incomplete','binary_identity_unverified'] as const;
export type TimeRange = '24h' | '7d' | '30d';
export type Counts = Record<string, number>;
type Judge = { evaluated: number; comparable: number; agreed: number; errors: number; applied: number; latency_samples: number; average_latency_ms: number };
export type Summary = {
  from: string; until: string; as_of: string; stale: boolean;
  total: number; approval_required: number; observed_approvals: number; observed_denials: number; dry_run: number;
  by_decision: Counts; by_effective_decision: Counts; by_source: Counts; by_agent: Counts; by_analysis_status: Counts; by_policy_state: Counts;
  by_source_agent: Counts; approval_by_source_agent: Counts; analysis_by_source_agent: Counts;
  buckets: {start: string; count: number}[]; unknown_bucket: number; judge: Judge;
};

const invalid = () => new Error('Invalid summary response');
export function record(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw invalid();
  return value as Record<string, unknown>;
}
export function count(value: unknown): number {
  if (typeof value !== 'number' || !Number.isSafeInteger(value) || value < 0) throw invalid();
  return value;
}
export function date(value: unknown): string {
  if (typeof value !== 'string' || value.length > 40 || !Number.isFinite(Date.parse(value))) throw invalid();
  return value;
}
export function counts(value: unknown, labels: readonly string[], maximum: number): Counts {
  const values = record(value);
  const items = Object.entries(values);
  if (items.length > labels.length) throw invalid();
  return Object.fromEntries(items.map(([key, n]) => {
    if (!labels.includes(key) || count(n) > maximum) throw invalid();
    return [key, count(n)];
  }));
}
function totalCounts(value: Counts): number { return Object.values(value).reduce((a,b) => a+b, 0); }
function checkedJudge(value: unknown, total: number): Judge {
  const obj = record(value);
  const evaluated = count(obj.evaluated), comparable = count(obj.comparable), agreed = count(obj.agreed);
  const errors = count(obj.errors), applied = count(obj.applied), latency_samples = count(obj.latency_samples);
  const average_latency_ms = obj.average_latency_ms;
  if (evaluated > total || comparable > evaluated || agreed > comparable || errors > evaluated || applied > evaluated ||
      latency_samples > evaluated || typeof average_latency_ms !== 'number' || !Number.isFinite(average_latency_ms) || average_latency_ms < 0) throw invalid();
  return {evaluated, comparable, agreed, errors, applied, latency_samples, average_latency_ms};
}
export const pairs = sources.flatMap(source => agents.map(agent => `${source}/${agent}`));
export const analysisPairs = pairs.flatMap(pair => analyses.map(analysis => `${pair} / ${analysis}`));

export function decodeSummary(value: unknown): Summary {
  const v = record(value);
  const total = count(v.total), from = date(v.from), until = date(v.until), as_of = date(v.as_of);
  if (Date.parse(until) <= Date.parse(from) || typeof v.stale !== 'boolean') throw invalid();
  const by_decision = counts(v.by_decision, decisions, total);
  const by_effective_decision = counts(v.by_effective_decision, decisions, total);
  const by_source = counts(v.by_source, sources, total), by_agent = counts(v.by_agent, agents, total);
  const by_analysis_status = counts(v.by_analysis_status, analyses, total), by_policy_state = counts(v.by_policy_state, policies, total);
  const by_source_agent = counts(v.by_source_agent, pairs, total);
  const approval_by_source_agent = counts(v.approval_by_source_agent, pairs, total);
  const analysis_by_source_agent = counts(v.analysis_by_source_agent, analysisPairs, total);
  const approval_required = count(v.approval_required), observed_approvals = count(v.observed_approvals);
  const observed_denials = count(v.observed_denials), dry_run = count(v.dry_run), unknown_bucket = count(v.unknown_bucket);
  if ([by_decision, by_effective_decision, by_source, by_agent, by_analysis_status, by_policy_state, by_source_agent, analysis_by_source_agent].some(map => totalCounts(map) !== total) ||
      approval_required > (by_effective_decision.APPROVAL ?? 0) || totalCounts(approval_by_source_agent) !== approval_required ||
      observed_approvals + observed_denials > total || dry_run > total || unknown_bucket > total) throw invalid();
  if (!Array.isArray(v.buckets) || v.buckets.length > 100) throw invalid();
  const buckets = v.buckets.map(raw => { const item = record(raw); return { start: date(item.start), count: count(item.count) }; });
  if (buckets.reduce((sum, item) => sum + item.count, unknown_bucket) !== total ||
      buckets.some((item,index) => index > 0 && Date.parse(item.start) <= Date.parse(buckets[index-1]?.start ?? ""))) throw invalid();
  return { from, until, as_of, stale: v.stale, total, approval_required, observed_approvals, observed_denials, dry_run, by_decision,
    by_effective_decision, by_source, by_agent, by_analysis_status, by_policy_state, by_source_agent, approval_by_source_agent,
    analysis_by_source_agent, buckets, unknown_bucket, judge: checkedJudge(v.judge,total) };
}
