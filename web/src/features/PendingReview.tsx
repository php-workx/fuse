import { Alert, Button, Checkbox, Group, Radio, Stack, Text } from '@mantine/core';
import { useEffect, useRef, useState } from 'react';
import { decodePendingReview, isReviewExpired, type PendingReviewData } from '../api/approvals';
import type { PendingItem } from '../api/LiveProvider';
import { MutationFailure, useSession, type ApprovalDecision, type ApprovalScope } from '../api/session';
import { ReviewText } from './Activity';

export type ActionNotice={title:string;description:string;color:'green'|'yellow'|'red'};
export function failureNotice(error:unknown):ActionNotice{
  if(error instanceof MutationFailure){
    if(error.kind==='stale')return {title:'Request no longer current',description:'The request changed, expired, or was resolved elsewhere. Review the current queue.',color:'yellow'};
    if(error.kind==='forbidden'||error.kind==='invalid'||error.kind==='unauthorized')return {title:'Response refused',description:'No response was accepted. Refresh and review the current request.',color:'red'};
  }
  return {title:'Response outcome unknown',description:'The response may have been recorded. Refresh the queue and grant history before taking another action. No automatic retry.',color:'yellow'};
}
const labels:Record<ApprovalScope,string>={once:'Once',command:'This command (24 hours)',session:'This session (24 hours)',forever:'Forever'};
const buttonLabels:Record<ApprovalScope,string>={once:'Approve once',command:'Approve command',session:'Approve session',forever:'Approve forever'};

export function PendingReview({item,onStart,onResult,busy}:Readonly<{item:PendingItem;onStart:()=>void;onResult:(notice:ActionNotice)=>void;busy:boolean}>){
  const session=useSession();
  const controller=useRef<AbortController|null>(null);
  const processing=useRef(false);
  const [detail,setDetail]=useState<PendingReviewData|null>(null);
  const [loading,setLoading]=useState(false),[error,setError]=useState(false);
  const [scope,setScope]=useState<ApprovalScope>('once');
  const [confirmed,setConfirmed]=useState(false);
  const isExpired=()=>isReviewExpired(session.serverNow(),item.expires_at);
  const [expired,setExpired]=useState(isExpired);
  useEffect(()=>{
    const tick=()=>setExpired(isReviewExpired(session.serverNow(),item.expires_at));
    tick();const timer=window.setInterval(tick,250);
    return()=>{window.clearInterval(timer);controller.current?.abort();};
  },[item.expires_at,session.serverNow]);
  useEffect(()=>{if(expired){controller.current?.abort();setDetail(null);setLoading(false);}},[expired]);
  const reveal=async()=>{
    if(isExpired()||busy)return;
    controller.current?.abort();const next=new AbortController();controller.current=next;
    setLoading(true);setError(false);setDetail(null);setScope('once');setConfirmed(false);
    try{
      const data=decodePendingReview(await session.detail('pending',item.handle,true,next.signal),item.handle);
      if(!next.signal.aborted&&!isExpired())setDetail(data);
    }catch{if(!next.signal.aborted)setError(true);}
    finally{if(!next.signal.aborted)setLoading(false);}
  };
  const submit=async(decision:ApprovalDecision)=>{
    if(!detail||busy||processing.current||isExpired()||session.view?.read_only!==false)return;
    if(decision==='approve'&&(!detail.complete||!detail.scopes.includes(scope)||(scope!=='once'&&!confirmed)))return;
    processing.current=true;onStart();setDetail(null);
    const signal=new AbortController().signal;
    try{
      const receipt=await session.respond(item.handle,detail.revision,decision,decision==='deny'?'once':scope,signal);
      onResult({title:'Response recorded',description:receipt.audited?'The signed response was recorded. This does not mean the operation has executed.':'The signed response was recorded, but the audit observation is unavailable. Do not retry.',color:receipt.audited?'green':'yellow'});
    }catch(error){onResult(failureNotice(error));}
  };
  if(expired)return <Alert color="yellow" title="Request expired">Refresh the queue. No response can be submitted from this review.</Alert>;
  return <Stack>
    <Text size="sm" c="dimmed">Sensitive text stays local. Review the exact operation before responding.</Text>
    {detail?<><Button variant="default" disabled={busy} onClick={()=>{setDetail(null);setConfirmed(false);}}>Hide operation</Button>
      <ReviewText text={detail}/>
      {detail.complete&&<Radio.Group label="Approval scope" value={scope} onChange={value=>{if(detail.scopes.includes(value as ApprovalScope)){setScope(value as ApprovalScope);setConfirmed(false);}}}>
        <Stack mt="xs" gap="xs">{detail.scopes.map(value=><Radio key={value} value={value} label={labels[value]} disabled={busy}/>)}</Stack>
      </Radio.Group>}
      {scope!=='once'&&detail.complete&&<><Alert color="yellow" title={scope==='forever'?'Persistent approval':'Reusable approval'}>{scope==='forever'?'This exact authorization context can be reused indefinitely until revoked.':'This exact authorization context can be reused for 24 hours.'}</Alert>
        <Checkbox checked={confirmed} onChange={event=>setConfirmed(event.currentTarget.checked)} label="I explicitly confirm this reusable scope" disabled={busy}/></>}
      {!detail.complete&&<Alert color="yellow" title="Approval disabled">Use another local review client for incomplete content. You can still deny this request.</Alert>}
      <Group justify="space-between"><Button color="red" variant="light" disabled={busy} onClick={()=>void submit('deny')}>Deny once</Button>
        <Button disabled={busy||!detail.complete||!detail.scopes.includes(scope)||(scope!=='once'&&!confirmed)} onClick={()=>void submit('approve')}>{buttonLabels[scope]}</Button></Group>
    </>:<Button variant="default" loading={loading||busy} disabled={busy} onClick={()=>void reveal()}>Reveal operation</Button>}
    {error&&<Alert color="yellow" title="Review unavailable">Request may have expired, changed, or been removed.</Alert>}
  </Stack>;
}
