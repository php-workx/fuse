import { agents, analyses, count, date, decisions, evidenceCodes, record, sources } from './summary';

export type EventRecord = {
  id:number; timestamp:string; decision:string; effective_decision:string; structural_decision:string;
  source:string; agent:string; profile:string; mode:string; observed_response:string;
  analysis_status:string; policy_state:string; minimum_decision:string; analysis_reason_codes:string[];
  analysis_subcommands:number; analysis_inputs:number;
};
export type EventWindow = {from:string;until:string};
export type EventPage = { events: EventRecord[]; next_before?: number; window?:EventWindow };
export type RevealedText = { command:string; reason:string; cwd:string; workspace:string; complete:boolean };
function label(value: unknown, allowed: readonly string[]): string {
  if (typeof value !== 'string' || !allowed.includes(value)) throw new Error('Invalid event metadata');
  return value;
}
function reasonCodes(value: unknown): string[] {
  if (value === undefined) return [];
  if (!Array.isArray(value) || value.length > 128 || !value.every(code => typeof code === 'string' && (evidenceCodes as readonly string[]).includes(code))) throw new Error('Invalid evidence');
  return value as string[];
}
export function decodeEvent(value: unknown): EventRecord {
  const v=record(value);
  const id=count(v.id);
  if (!id) throw new Error('Invalid event ID');
  return {id,timestamp:v.timestamp === '' ? '' : date(v.timestamp), decision:label(v.decision,decisions), effective_decision:label(v.effective_decision,decisions),
    structural_decision:label(v.structural_decision,decisions), source:label(v.source,sources),agent:label(v.agent,agents),
    profile:label(v.profile,['relaxed','balanced','strict','custom','unknown']), mode:label(v.mode,['dry_run','unknown']),
    observed_response:label(v.observed_response,['approved','denied','unknown']), analysis_status:label(v.analysis_status,analyses),
    policy_state:label(v.policy_state,['primary','default','last_known_good','invalid','unknown']),
    minimum_decision: label(v.minimum_decision ?? 'unknown',decisions), analysis_reason_codes:reasonCodes(v.analysis_reason_codes),
    analysis_subcommands:count(v.analysis_subcommands ?? 0),analysis_inputs:count(v.analysis_inputs ?? 0)};
}
export function decodeEventPage(value: unknown): EventPage {
  const v=record(value);
  if (!Array.isArray(v.events) || v.events.length > 100) throw new Error('Invalid events page');
  const events=v.events.map(decodeEvent);
  for (let i=1;i<events.length;i++) if ((events[i-1]?.id ?? 0) <= (events[i]?.id ?? 0)) throw new Error('Invalid event order');
  if (v.next_before !== undefined && count(v.next_before) !== events.at(-1)?.id) throw new Error('Invalid cursor');
  let window:EventWindow|undefined;
  if(v.from!==undefined||v.until!==undefined){
    const from=date(v.from),until=date(v.until);
    if(Date.parse(until)<=Date.parse(from))throw new Error('Invalid event window');
    window={from,until};
  }
  return { events, next_before: v.next_before as number | undefined, window };
}
export function decodeReveal(value: unknown): RevealedText {
  const v=record(value);
  const {command,reason,cwd,workspace,complete}=v;
  if (typeof command !== 'string' || typeof reason !== 'string' || typeof cwd !== 'string' || typeof workspace !== 'string' ||
      typeof complete !== 'boolean' || [command,reason,cwd,workspace].some(text=>text.length > 100_000)) throw new Error('Invalid review text');
  return {command,reason,cwd,workspace,complete};
}
