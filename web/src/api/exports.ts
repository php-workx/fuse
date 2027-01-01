import { decodeEvent } from './events';
import { agents, analyses, analysisPairs, count, counts, decisions, evidenceCodes, pairs, policies, record, sources } from './summary';

export function projectEventExport(value:unknown){
  const v=record(value);
  if(v.schema_version!==2||!Array.isArray(v.events)||v.events.length>100)throw new Error('Invalid event export');
  const events=v.events.map(item=>{
    const row=record(item);
    const e=decodeEvent({...row, mode:'unknown',observed_response:'unknown',effective_decision:row.effective_decision??'unknown',structural_decision:row.structural_decision??'unknown'});
    const {id,timestamp,decision,structural_decision,source,agent,profile,effective_decision,analysis_status,minimum_decision,
      analysis_reason_codes,policy_state,analysis_subcommands,analysis_inputs}=e;
    return {id,timestamp,decision,structural_decision,source,agent,profile,effective_decision,analysis_status,minimum_decision,
      analysis_reason_codes,policy_state,analysis_subcommands,analysis_inputs};
  });
  return {schema_version:2,events};
}
export function projectStatsExport(value:unknown){
  const v=record(value);
  if(v.schema_version!==2)throw new Error('Invalid statistics export');
  const data=record(v.report);
  const total=count(data.total);
  return {schema_version:2,report:{total,by_decision:counts(data.by_decision,decisions,total),by_agent:counts(data.by_agent,agents,total),
    by_source:counts(data.by_source,sources,total),by_source_agent:counts(data.by_source_agent,pairs,total),
    by_analysis_status:counts(data.by_analysis_status,analyses,total),by_analysis_reason:counts(data.by_analysis_reason,evidenceCodes,total),
    by_policy_state:counts(data.by_policy_state,policies,total),approval_by_source_agent:counts(data.approval_by_source_agent,pairs,total),
    analysis_by_source_agent:counts(data.analysis_by_source_agent,analysisPairs,total),by_workspace:null}};
}

export function downloadJSON(value:unknown, filename:'fuse-events-v2.json'|'fuse-stats-v2.json') {
  const blob=new Blob([JSON.stringify(value,null,2)+'\n'],{type:'application/json'});
  const url=URL.createObjectURL(blob);
  try {
    const link=document.createElement('a');
    link.href=url;link.download=filename;link.click();
  } finally { setTimeout(()=>URL.revokeObjectURL(url),1000); }
}
