import { decodeReveal, type RevealedText } from './events';
import type { ApprovalScope } from './session';

const scopes: ReadonlySet<ApprovalScope>=new Set(['once','command','session','forever']);
const opaque=(value:unknown):value is string=>typeof value==='string'&&/^[A-Za-z0-9_-]{43}$/.test(value);
function object(value:unknown):Record<string,unknown>{
  if(!value||typeof value!=='object'||Array.isArray(value))throw new Error('Review unavailable');
  return value as Record<string,unknown>;
}
export function isReviewExpired(now:number,expiresAt:string):boolean{
  const expiry=Date.parse(expiresAt);
  return !Number.isFinite(now)||!Number.isFinite(expiry)||now>=expiry;
}
export type PendingReviewData=RevealedText & { revision:string; scopes:ApprovalScope[] };
export function decodePendingReview(value:unknown,handle:string):PendingReviewData{
  const data=object(value), summary=object(data.summary);
  const text=decodeReveal(value);
  if(summary.handle!==handle||!opaque(data.revision)||!Array.isArray(data.scopes)||data.scopes.length>4||
    data.scopes.some(scope=>!scopes.has(scope))||new Set(data.scopes).size!==data.scopes.length||
    (text.complete?!data.scopes.includes('once'):data.scopes.length!==0))throw new Error('Review unavailable');
  return {...text,revision:data.revision,scopes:[...data.scopes]};
}

export type GrantItem={ reference:string;handle:string;revision?:string;decision:'APPROVAL'|'BLOCKED';scope:ApprovalScope;status:'active'|'recorded'|'expired'|'consumed';created_at:string;expires_at:string|null;revocable:boolean };
export type GrantPage={items:GrantItem[];database:string;secret:string;rejected_in_page:number};
const timestamp=(value:unknown):value is string=>typeof value==='string'&&Number.isFinite(Date.parse(value));
function decodeGrant(value:unknown):GrantItem{
  const data=object(value);
  const {reference,handle,revision,decision,scope,status,created_at,expires_at,revocable}=data;
  if(typeof reference!=='string'||!/^[a-f0-9]{24}$/.test(reference)||!opaque(handle)||(revision!==undefined&&!opaque(revision))||(decision!=='APPROVAL'&&decision!=='BLOCKED')||
    typeof scope!=='string'||!scopes.has(scope as ApprovalScope)||
    (status!=='active'&&status!=='recorded'&&status!=='expired'&&status!=='consumed')||
    !timestamp(created_at)||(expires_at!==null&&!timestamp(expires_at))||typeof revocable!=='boolean'||
    revocable!==(status==='active'||status==='recorded')||(!revocable&&revision!==undefined))throw new Error('Invalid grant');
  return {reference,handle,revision,decision,scope:scope as ApprovalScope,status,created_at,expires_at,revocable};
}
export function decodeGrants(value:unknown):GrantPage{
  const data=object(value);
  const {items,database,secret,rejected_in_page}=data;
  if(!Array.isArray(items)||items.length>100||(database!=='ready'&&database!=='missing')||
    (secret!=='available'&&secret!=='unknown'&&secret!=='unavailable')||
    typeof rejected_in_page!=='number'||!Number.isSafeInteger(rejected_in_page)||rejected_in_page<0)throw new Error('History unavailable');
  const decoded=items.map(decodeGrant);
  if(decoded.some(item=>item.revision!==undefined))throw new Error('Unexpected actionable list');
  return {items:decoded,database,secret,rejected_in_page};
}

export type GrantDetail=RevealedText & {summary:GrantItem;available:boolean;action_kind:string};
export function decodeGrantDetail(value:unknown,expected:GrantItem):GrantDetail{
  const data=object(value),summary=decodeGrant(data.summary),text=decodeReveal(value);
  if(summary.handle!==expected.handle||summary.reference!==expected.reference||typeof data.available!=='boolean'||typeof data.action_kind!=='string')throw new Error('Review unavailable');
  if(data.available?!['shell','native_file','mcp_tool'].includes(data.action_kind):
    text.complete||!!(text.command||text.reason||text.cwd||text.workspace||data.action_kind))throw new Error('Invalid grant display');
  return {...text,summary,available:data.available,action_kind:data.action_kind};
}
