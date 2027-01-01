import { Alert, Badge, Button, Group, Modal, Paper, Stack, Table, Text, Title } from '@mantine/core';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useEffect, useState } from 'react';
import { useSession } from '../api/session';
import { decodePending, useLive, type PendingItem } from '../api/LiveProvider';
import { Reveal } from './Activity';
import { PendingReview, type ActionNotice } from './PendingReview';
import { GrantHistory } from './GrantHistory';

export function QueueTable({items,onSelect}:Readonly<{items:PendingItem[];onSelect:(handle:string)=>void}>) {
  if(!items.length)return <Text c="dimmed">No verified requests are pending in this page.</Text>;
  return <Table.ScrollContainer minWidth={570}><Table striped highlightOnHover>
    <Table.Thead><Table.Tr><Table.Th>Received</Table.Th><Table.Th>Action</Table.Th><Table.Th>Source</Table.Th><Table.Th>Expires</Table.Th><Table.Th>Review</Table.Th></Table.Tr></Table.Thead>
    <Table.Tbody>{items.map(item=><Table.Tr key={item.handle}>
      <Table.Td>{new Date(item.created_at).toLocaleTimeString()}</Table.Td><Table.Td>{item.action_kind}</Table.Td>
      <Table.Td>{item.source}</Table.Td><Table.Td>{new Date(item.expires_at).toLocaleTimeString()}</Table.Td>
      <Table.Td><Button variant="light" size="compact-sm" onClick={()=>onSelect(item.handle)}>Review request</Button></Table.Td>
    </Table.Tr>)}</Table.Tbody></Table></Table.ScrollContainer>;
}

function PendingQueue({compact=false}:Readonly<{compact?:boolean}>) {
  const session=useSession(),live=useLive(),client=useQueryClient();
  const readOnly=session.view?.read_only!==false;
  const [busy,setBusy]=useState(false);
  const [notice,setNotice]=useState<ActionNotice|null>(null);
  const noticeView=notice&&<Alert color={notice.color} title={notice.title} role="status" withCloseButton closeButtonLabel="Dismiss response notice" onClose={()=>setNotice(null)}>{notice.description}</Alert>;
  const result=(value:ActionNotice)=>{setNotice(value);setBusy(false);setSelected(null);
    for(const category of ['pending','grants','events','summary'])void client.invalidateQueries({queryKey:['console',category]});};
  const [cursor,setCursor]=useState<string|null>(null);
  const [selected,setSelected]=useState<string|null>(null);
  const verified=live.connection==='live' && live.pending?.database==='ready' && live.pending.secret==='available';
  useEffect(()=>{if(!verified)setSelected(null);},[verified]);
  const next=useQuery({queryKey:['console','pending','page',cursor],
    queryFn:async({signal})=>decodePending(await session.read('/pending',new URLSearchParams({limit:'100',cursor:cursor??''}),signal)),
    enabled:!!cursor&&verified,retry:false,networkMode:'always',staleTime:Infinity,gcTime:30_000,
    refetchOnWindowFocus:false,refetchOnReconnect:false});
  const continuation=verified && !live.refreshing.has('pending') && !next.isError && !next.isStale ? next.data : undefined;
  const page=cursor ? continuation : live.pending;
  const item=page?.items.find(i=>i.handle===selected);
  if(live.connection!=='live' || !page) return <Stack>{noticeView}<Alert title="Pending requests unavailable" color="yellow">Wait for a verified current queue.</Alert>
    {cursor&&<Button variant="default" onClick={()=>{setCursor(null);setSelected(null);}}>Return to first page</Button>}</Stack>;
  if(page.database!=='ready' || page.secret!=='available') return <Stack>{noticeView}<Alert title="Queue not verified" color="yellow">The database or approval verification key is unavailable. No request is presented for review.</Alert></Stack>;
  return <Paper p="md" withBorder><Stack>
    <Group justify="space-between"><Title order={2}>{compact?'Pending requests':'Verified pending queue'}</Title>
      <Badge color="yellow" variant="light">{page.items.length}{page.next_cursor?'+':''} on this page</Badge></Group>
    {noticeView}
    {readOnly&&<Alert color="blue" title="Read-only preview">Use fuse monitor or your native approval client to respond. Web review does not authorize an operation.</Alert>}
    {page.rejected_in_page>0&&<Alert color="red" title="Integrity warning">{page.rejected_in_page} unverified requests omitted from this page.</Alert>}
    <QueueTable items={compact?page.items.slice(0,5):page.items} onSelect={handle=>{if(!busy)setSelected(handle);}}/>
    {!compact&&<Group><Button variant="default" disabled={!cursor} onClick={()=>{setCursor(null);setSelected(null);}}>First page</Button>
      <Button variant="default" disabled={!page.next_cursor} onClick={()=>{if(page.next_cursor){setCursor(page.next_cursor);setSelected(null);}}}>Next page</Button></Group>}
    {item&&<Modal opened title="Review pending request" size="lg" closeButtonProps={{"aria-label":"Close pending review"}} onClose={()=>{if(!busy)setSelected(null);}} closeOnEscape={!busy} closeOnClickOutside={!busy} withCloseButton={!busy}>
      <Stack><Badge color="yellow" variant="light">Approval required</Badge><Text>Action: {item.action_kind} · Source: {item.source}</Text>
        <Text>Expires: {new Date(item.expires_at).toLocaleString()}</Text>
        {readOnly?<><Reveal key={item.handle} kind="pending" id={item.handle}/>
          <Alert title="Response unavailable in this preview" color="blue">Respond in your local Fuse approval client. The operation has not been approved here.</Alert></>:
          <PendingReview key={item.handle} item={item} busy={busy} onStart={()=>setBusy(true)} onResult={result}/>}
      </Stack></Modal>}
  </Stack></Paper>;
}

export function ApprovalsView({compact=false}:Readonly<{compact?:boolean}>) {
  return <Stack><PendingQueue compact={compact}/>{!compact&&<GrantHistory/>}</Stack>;
}
