import { count, record } from './summary';

export type IntegrationInventory = {
  claude:{state:string;bash:boolean;mcp:boolean;native_files:number;skill_shell:boolean;native_search:boolean;failure_blocking:boolean};
  codex:{state:string;mode:string};
  mcp:{state:string;proxy_count:number};
  live_certification:'unverified';
};
const states=new Set(['configured','partial','unconfigured','missing','unavailable','invalid','disabled']);
function state(value:unknown):string {
  if(typeof value!=='string'||!states.has(value))throw new Error('Invalid integration status');
  return value;
}
function bool(value:unknown):boolean {
  if(typeof value!=='boolean')throw new Error('Invalid integration flag');
  return value;
}
export function unknownInventory():IntegrationInventory {
  return {claude:{state:'unavailable',bash:false,mcp:false,native_files:0,skill_shell:false,native_search:false,failure_blocking:false},
    codex:{state:'unavailable',mode:'unknown'},mcp:{state:'unavailable',proxy_count:0},live_certification:'unverified'};
}
export function decodeInventory(value:unknown):IntegrationInventory {
  // Earlier versions of the status payload did not contain inventory.
  if(value===undefined)return unknownInventory();
  const data=record(value),claude=record(data.claude),codex=record(data.codex),mcp=record(data.mcp);
  const native_files=count(claude.native_files),proxy_count=count(mcp.proxy_count);
  if(data.live_certification!=='unverified'||native_files>4||typeof codex.mode!=='string'||!['native','fallback','unknown'].includes(codex.mode))throw new Error('Invalid integration inventory');
  return {claude:{state:state(claude.state),bash:bool(claude.bash),mcp:bool(claude.mcp),native_files,skill_shell:bool(claude.skill_shell),
    native_search:bool(claude.native_search),failure_blocking:bool(claude.failure_blocking)},
    codex:{state:state(codex.state),mode:codex.mode},mcp:{state:state(mcp.state),proxy_count},live_certification:'unverified'};
}
