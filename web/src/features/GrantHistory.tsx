import { Alert, Badge, Button, Group, Modal, Paper, Stack, Table, Text, Title } from '@mantine/core';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useEffect, useRef, useState } from 'react';
import { decodeGrants, type GrantItem } from '../api/approvals';
import { useLive } from '../api/LiveProvider';
import { useSession } from '../api/session';
import { failureNotice, type ActionNotice } from './PendingReview';

const statusLabels={active:'Active',recorded:'Recorded (awaiting claim)',expired:'Expired',consumed:'Consumed'};
const statusColors={active:'green',recorded:'yellow',expired:'gray',consumed:'gray'};
const timeLabel=(value:string|null)=>value===null?'No expiry':new Date(value).toLocaleString();

export function GrantHistory(){
  const session=useSession(),live=useLive(),client=useQueryClient();
  const liveReady=live.connection==='live'&&live.status?.database==='ready'&&live.status.secret==='available';
  const [selected,setSelected]=useState<GrantItem|null>(null);
  const [busy,setBusy]=useState(false),[notice,setNotice]=useState<ActionNotice|null>(null);
  const processing=useRef(false);
  const query=useQuery({queryKey:['console','grants'],
    queryFn:async({signal})=>decodeGrants(await session.read('/grants',new URLSearchParams({limit:'100'}),signal)),
    enabled:liveReady,retry:false,networkMode:'always',staleTime:Infinity,refetchInterval:liveReady?5000:false,
    refetchOnWindowFocus:false,refetchOnReconnect:false,gcTime:30_000});
  const data=liveReady&&!query.isError&&!query.isStale?query.data:undefined;
  const verified=data?.database==='ready'&&data.secret==='available';
  const current=selected&&verified?data.items.find(item=>item.handle===selected.handle&&item.revision===selected.revision&&item.revocable):undefined;
  const canRevoke=verified&&session.view?.read_only===false&&!query.isFetching&&!busy;
  useEffect(()=>{if(!liveReady&&!busy)setSelected(null);},[liveReady,busy]);
  const revoke=async()=>{
    if(!current?.revision||!canRevoke||processing.current)return;
    processing.current=true;setBusy(true);
    try{
      await session.revoke(current.handle,current.revision,new AbortController().signal);
      setNotice({title:'Grant revoked',description:'The signed grant was removed. Revocation does not undo an already executed operation.',color:'green'});
    }catch(error){setNotice(failureNotice(error));}
    finally{
      processing.current=false;setBusy(false);setSelected(null);
      for(const category of ['grants','pending','events','summary'])void client.invalidateQueries({queryKey:['console',category]});
    }
  };
  return <Paper p="md" withBorder><Stack>
    <Group justify="space-between"><Title order={2}>Grant history</Title><Button disabled={!liveReady||busy} variant="default" size="compact-sm" onClick={()=>void query.refetch()}>Refresh history</Button></Group>
    {notice&&<Alert title={notice.title} color={notice.color} role="status" withCloseButton closeButtonLabel="Dismiss revocation notice" onClose={()=>setNotice(null)}>{notice.description}</Alert>}
    <Text size="sm" c="dimmed">Most recent 100 verified grants. Recorded responses are not proof that an operation executed.</Text>
    {!verified?<Alert title="Grant history unavailable" color="yellow">Wait for verified local state and a fresh connection.</Alert>:<>
      {data.rejected_in_page>0&&<Alert color="red" title="Integrity warning">{data.rejected_in_page} unverified grants omitted.</Alert>}
      {!data.items.length?<Text c="dimmed">No verified grants recorded.</Text>:<Table.ScrollContainer minWidth={650}><Table striped highlightOnHover>
        <Table.Thead><Table.Tr><Table.Th>Decision</Table.Th><Table.Th>Scope</Table.Th><Table.Th>Status</Table.Th><Table.Th>Created</Table.Th><Table.Th>Expiry</Table.Th><Table.Th>Action</Table.Th></Table.Tr></Table.Thead>
        <Table.Tbody>{data.items.map(item=><Table.Tr key={item.handle}>
          <Table.Td><Badge color={item.decision==='APPROVAL'?'green':'red'} variant="light">{item.decision==='APPROVAL'?'Approved':'Denied'}</Badge></Table.Td>
          <Table.Td>{item.scope}</Table.Td><Table.Td><Badge color={statusColors[item.status]} variant="light">{statusLabels[item.status]}</Badge></Table.Td>
          <Table.Td>{timeLabel(item.created_at)}</Table.Td><Table.Td>{timeLabel(item.expires_at)}</Table.Td>
          <Table.Td>{item.revocable&&item.revision&&session.view?.read_only===false?<Button size="compact-sm" variant="light" disabled={!canRevoke} onClick={()=>setSelected(item)}>Review revocation</Button>:<Text size="sm">Unavailable</Text>}</Table.Td>
        </Table.Tr>)}</Table.Tbody>
      </Table></Table.ScrollContainer>}
    </>}
    {selected&&<Modal opened title="Confirm grant revocation" closeButtonProps={{"aria-label":"Close revocation confirmation"}} onClose={()=>{if(!busy)setSelected(null);}} closeOnEscape={!busy} closeOnClickOutside={!busy} withCloseButton={!busy}>
      <Stack><Text>Decision: {selected.decision} · Scope: {selected.scope}</Text>
        <Text>Expires: {timeLabel(selected.expires_at)}</Text>
        <Alert color="yellow" title="Revocation is not an undo">{selected.decision==='BLOCKED'?'This removes the recorded denial. Existing policy and other grants still apply.':'This removes the remaining authorization. It cannot stop or undo an operation already claimed or executed.'}</Alert>
        {!current&&!busy&&<Alert color="yellow" title="Grant no longer current">Refresh history and review the current grant.</Alert>}
        <Group justify="space-between"><Button variant="default" disabled={busy} onClick={()=>setSelected(null)}>Cancel</Button>
          <Button color="red" variant="light" loading={busy} disabled={!current||!canRevoke} onClick={()=>void revoke()}>Revoke grant</Button></Group>
      </Stack>
    </Modal>}
  </Stack></Paper>;
}
