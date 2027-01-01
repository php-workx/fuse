import { Alert, Badge, Button, Checkbox, Group, Modal, Paper, Stack, Table, Text, Title } from '@mantine/core';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useEffect, useRef, useState } from 'react';
import { decodeGrantDetail, decodeGrants, type GrantDetail, type GrantItem } from '../api/approvals';
import { useLive } from '../api/LiveProvider';
import { MutationFailure, useSession } from '../api/session';
import { ReviewText } from './Activity';
import type { ActionNotice } from './PendingReview';

const statusLabels={active:'Active',recorded:'Recorded (awaiting claim)',expired:'Expired',consumed:'Consumed'};
const statusColors={active:'green',recorded:'yellow',expired:'gray',consumed:'gray'};
const timeLabel=(value:string|null)=>value===null?'No expiry':new Date(value).toLocaleString();

function revokeFailureNotice(error:unknown):ActionNotice{
  if(error instanceof MutationFailure){
    if(error.kind==='stale')return {title:'Grant no longer current',description:'The grant changed, expired, was consumed, or was revoked. Refresh grant history.',color:'yellow'};
    if(error.kind==='forbidden'||error.kind==='invalid'||error.kind==='unauthorized')return {title:'Revocation refused',description:'The grant was not revoked by this request. Refresh grant history.',color:'red'};
  }
  return {title:'Revocation outcome unknown',description:'The grant may have been revoked. Refresh verified grant history before trying another action. No automatic retry.',color:'yellow'};
}
export function GrantHistory(){
  const session=useSession(),live=useLive(),client=useQueryClient();
  const liveReady=live.connection==='live'&&live.status?.database==='ready'&&live.status.secret==='available';
  const [selected,setSelected]=useState<GrantItem|null>(null);
  const [detail,setDetail]=useState<GrantDetail|null>(null);
  const [confirmed,setConfirmed]=useState(false),[revealing,setRevealing]=useState(false),[revealError,setRevealError]=useState(false);
  const [busy,setBusy]=useState(false),[notice,setNotice]=useState<ActionNotice|null>(null);
  const processing=useRef(false),controller=useRef<AbortController|null>(null);
  const query=useQuery({queryKey:['console','grants'],
    queryFn:async({signal})=>decodeGrants(await session.read('/grants',new URLSearchParams({limit:'100'}),signal)),
    enabled:liveReady,retry:false,networkMode:'always',staleTime:Infinity,refetchInterval:liveReady?5000:false,
    refetchOnWindowFocus:false,refetchOnReconnect:false,gcTime:30_000});
  const data=liveReady&&!query.isError&&!query.isStale?query.data:undefined;
  const verified=data?.database==='ready'&&data.secret==='available';
  const current=selected&&verified?data.items.find(item=>item.handle===selected.handle&&item.reference===selected.reference):undefined;
  const canRevoke=verified&&session.view?.read_only===false&&!query.isFetching&&!busy;
  const detailCurrent=!!detail&&!!current&&detail.summary.handle===current.handle&&detail.summary.status===current.status;
  const actionable=detailCurrent&&current?.revocable&&!!detail?.summary.revision&&canRevoke&&(detail.complete||confirmed);
  const clearDetail=()=>{controller.current?.abort();setDetail(null);setConfirmed(false);setRevealing(false);setRevealError(false);};
  const selectGrant=(item:GrantItem|null)=>{clearDetail();setSelected(item);};
  useEffect(()=>()=>controller.current?.abort(),[]);
  // Hide details and disable mutation while an invalidated query is fetching.
  // Keep the local reveal only until the refreshed verified row can be compared.
  const obsolete=query.isError||(verified&&(!current||!!detail&&detail.summary.status!==current.status));
  useEffect(()=>{
    if(!liveReady&&!busy){controller.current?.abort();setSelected(null);setDetail(null);setRevealing(false);setConfirmed(false);}
    else if(obsolete){controller.current?.abort();setDetail(null);setRevealing(false);setConfirmed(false);}
  },[liveReady,busy,obsolete]);
  const reveal=async()=>{
    if(!current||busy||query.isFetching)return;
    clearDetail();const next=new AbortController();controller.current=next;setRevealing(true);
    try{
      const data=decodeGrantDetail(await session.detail('grants',current.handle,true,next.signal),current);
      if(!next.signal.aborted)setDetail(data);
    }catch{if(!next.signal.aborted)setRevealError(true);}
    finally{if(!next.signal.aborted)setRevealing(false);}
  };
  const revoke=async()=>{
    if(!current||!detail?.summary.revision||!actionable||processing.current)return;
    processing.current=true;setBusy(true);setDetail(null);
    try{
      await session.revoke(current.handle,detail.summary.revision,new AbortController().signal);
      setNotice({title:'Grant revoked',description:'The signed grant was removed. Revocation does not undo an already executed operation.',color:'green'});
    }catch(error){setNotice(revokeFailureNotice(error));}
    finally{
      processing.current=false;setBusy(false);selectGrant(null);
      for(const category of ['grants','pending','events','summary'])void client.invalidateQueries({queryKey:['console',category]});
    }
  };
  return <Paper p="md" withBorder><Stack>
    <Group justify="space-between"><Title order={2}>Grant history</Title><Button disabled={!liveReady||busy} variant="default" size="compact-sm" onClick={()=>void query.refetch()}>Refresh history</Button></Group>
    {notice&&<Alert title={notice.title} color={notice.color} role="status" withCloseButton closeButtonLabel="Dismiss revocation notice" onClose={()=>setNotice(null)}>{notice.description}</Alert>}
    <Text size="sm" c="dimmed">Most recent 100 verified grants. Recorded responses are not proof that an operation executed.</Text>
    {!verified?<Alert title="Grant history unavailable" color="yellow">Wait for verified local state and a fresh connection.</Alert>:<>
      {data.rejected_in_page>0&&<Alert color="red" title="Integrity warning">{data.rejected_in_page} unverified grants omitted.</Alert>}
      <GrantTable items={data.items} disabled={query.isFetching||busy} readOnly={session.view?.read_only!==false} onSelect={selectGrant}/>
    </>}
    {selected&&<GrantReviewDialog selected={selected} current={!!current} readOnly={session.view?.read_only!==false}
      detail={detailCurrent?detail:null} busy={busy} confirmed={confirmed} revealing={revealing} revealError={revealError}
      canReveal={!!current&&!busy&&!query.isFetching} actionable={!!actionable}
      onClose={()=>selectGrant(null)} onHide={clearDetail} onConfirm={setConfirmed} onReveal={()=>void reveal()} onRevoke={()=>void revoke()}/> }
  </Stack></Paper>;
}

type GrantTableProps=Readonly<{items:readonly GrantItem[];disabled:boolean;readOnly:boolean;onSelect:(item:GrantItem)=>void}>;
function GrantTable({items,disabled,readOnly,onSelect}:GrantTableProps){
  return !items.length?<Text c="dimmed">No verified grants recorded.</Text>:<Table.ScrollContainer minWidth={780}><Table striped highlightOnHover>
        <Table.Thead><Table.Tr><Table.Th>Reference</Table.Th><Table.Th>Decision</Table.Th><Table.Th>Scope</Table.Th><Table.Th>Status</Table.Th><Table.Th>Created</Table.Th><Table.Th>Expiry</Table.Th><Table.Th>Action</Table.Th></Table.Tr></Table.Thead>
        <Table.Tbody>{items.map(item=><Table.Tr key={item.handle}>
          <Table.Td><Text size="xs" ff="monospace">{item.reference}</Text></Table.Td>
          <Table.Td><Badge color={item.decision==='APPROVAL'?'green':'red'} variant="light">{item.decision==='APPROVAL'?'Approved':'Denied'}</Badge></Table.Td>
          <Table.Td>{item.scope}</Table.Td><Table.Td><Badge color={statusColors[item.status]} variant="light">{statusLabels[item.status]}</Badge></Table.Td>
          <Table.Td>{timeLabel(item.created_at)}</Table.Td><Table.Td>{timeLabel(item.expires_at)}</Table.Td>
          <Table.Td><Button size="compact-sm" variant="light" disabled={disabled} onClick={()=>onSelect(item)}>{item.revocable&&!readOnly?'Review revocation':'View grant'}</Button></Table.Td>
        </Table.Tr>)}</Table.Tbody>
      </Table></Table.ScrollContainer>;
}

type GrantReviewDialogProps=Readonly<{
 selected:GrantItem;current:boolean;readOnly:boolean;detail:GrantDetail|null;
 busy:boolean;confirmed:boolean;revealing:boolean;revealError:boolean;canReveal:boolean;actionable:boolean;
 onClose:()=>void;onHide:()=>void;onConfirm:(checked:boolean)=>void;onReveal:()=>void;onRevoke:()=>void;
}>;
function GrantReviewDialog({selected,current,readOnly,detail,busy,confirmed,revealing,revealError,canReveal,actionable,onClose,onHide,onConfirm,onReveal,onRevoke}:GrantReviewDialogProps){
 const revocable=selected.revocable&&!readOnly;
 return <Modal opened title={revocable?'Confirm grant revocation':'Grant detail'} size="lg" closeButtonProps={{"aria-label":"Close revocation confirmation"}} onClose={()=>{if(!busy)onClose();}} closeOnEscape={!busy} closeOnClickOutside={!busy} withCloseButton={!busy}>
   <Stack><Text>Reference: {selected.reference}</Text><Text>Decision: {selected.decision} · Scope: {selected.scope}</Text>
     <Text>Expires: {timeLabel(selected.expires_at)}</Text>
     {revocable&&<Alert color="yellow" title="Revocation is not an undo">{selected.decision==='BLOCKED'?'This removes the recorded denial. Existing policy and other grants still apply.':'This removes the remaining authorization. It cannot stop or undo an operation already claimed or executed.'}</Alert>}
     {!current&&!busy&&<Alert color="yellow" title="Grant no longer current">Refresh history and review the current grant.</Alert>}
     {detail?<><Button variant="default" onClick={onHide} disabled={busy}>Hide grant operation</Button>
       {detail.available?<ReviewText text={detail}/>:<Alert color="yellow" title="Operation unavailable">This older grant has no authenticated operation display. Its reference identifies the exact grant.</Alert>}
       {!detail.complete&&detail.summary.revocable&&!readOnly&&<Checkbox checked={confirmed} onChange={event=>onConfirm(event.currentTarget.checked)} label="I explicitly confirm this grant reference despite incomplete operation details"/>}
     </>:<Button variant="default" loading={revealing} disabled={!canReveal} onClick={onReveal}>Reveal grant operation</Button>}
     {revealError&&<Alert color="yellow" title="Grant review unavailable">No operation could be verified. Refresh the history and review again.</Alert>}
     <Group justify="space-between"><Button variant="default" disabled={busy} onClick={onClose}>Cancel</Button>
       {revocable&&<Button color="red" variant="light" loading={busy} disabled={!actionable} onClick={onRevoke}>Revoke grant</Button>}</Group>
   </Stack>
 </Modal>;
}
