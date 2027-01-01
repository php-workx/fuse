import { Alert, Badge, Button, Code, Group, Modal, Paper, Select, SimpleGrid, Skeleton, Stack, Table, Text, Title } from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import { useEffect, useRef, useState } from 'react';
import { useSession } from '../api/session';
import { useLive } from '../api/LiveProvider';
import { decodeEventPage, decodeReveal, type EventRecord, type EventWindow, type RevealedText } from '../api/events';
import { decisions, agents, analyses, sources, type TimeRange } from '../api/summary';
import { ExportButton } from './ExportButton';
import { riskColors } from './Summary';

export function RiskBadge({ decision }: Readonly<{ decision:string }>) {
  return <Badge radius="sm" variant="light" color={riskColors[decision] ?? 'gray'}>{decision === 'unknown' ? 'Unknown' : decision}</Badge>;
}

function timestamp(value:string) { return value ? new Date(value).toLocaleString() : 'Unknown'; }

export function EventTable({events,onSelect}: Readonly<{events:EventRecord[]; onSelect:(id:number)=>void}>) {
  if (events.length === 0) return <Text c="dimmed" p="md">No observations match the selected filters.</Text>;
  return <Table.ScrollContainer minWidth={720}>
    <Table striped highlightOnHover><Table.Thead><Table.Tr>
      <Table.Th>Time</Table.Th><Table.Th>Effective</Table.Th><Table.Th>Structural</Table.Th><Table.Th>Agent</Table.Th>
      <Table.Th>Source</Table.Th><Table.Th>Evidence</Table.Th><Table.Th>Details</Table.Th>
    </Table.Tr></Table.Thead><Table.Tbody>
      {events.map(e=><Table.Tr key={e.id}>
        <Table.Td>{timestamp(e.timestamp)}</Table.Td><Table.Td><RiskBadge decision={e.effective_decision}/></Table.Td>
        <Table.Td><RiskBadge decision={e.structural_decision}/></Table.Td><Table.Td>{e.agent}</Table.Td>
        <Table.Td>{e.source}</Table.Td><Table.Td>{e.analysis_status}</Table.Td>
        <Table.Td><Button variant="subtle" size="compact-sm" aria-label={`Inspect event ${e.id}`} onClick={()=>onSelect(e.id)}>Inspect</Button></Table.Td>
      </Table.Tr>)}
    </Table.Tbody></Table>
  </Table.ScrollContainer>;
}

export function ReviewText({text}:Readonly<{text:RevealedText}>) {
  return <Stack gap="sm">
    {!text.complete && <Alert title="Incomplete display" color="yellow">Some content is redacted or unavailable.</Alert>}
    {([{name:'Operation',value:text.command},{name:'Reason',value:text.reason},{name:'Working directory',value:text.cwd},
      {name:'Workspace',value:text.workspace}]).map(({name,value})=><div key={name}>
      <Text fw={600} size="sm" mb={4}>{name}</Text><Code block style={{whiteSpace:'pre-wrap',overflowWrap:'anywhere'}}>{value || 'Not recorded'}</Code>
    </div>)}
  </Stack>;
}

// Revealed text exists only in this mounted inspector; no query cache or browser storage.
export function Reveal({kind,id}:Readonly<{kind:'events'|'pending';id:number|string}>) {
  const session=useSession();
  const controller=useRef<AbortController|null>(null);
  const [text,setText]=useState<RevealedText|null>(null);
  const [loading,setLoading]=useState(false),[error,setError]=useState(false);
  useEffect(()=>()=>controller.current?.abort(),[]);
  const reveal=async()=>{
    controller.current?.abort();
    const next=new AbortController();controller.current=next;
    setLoading(true);setError(false);setText(null);
    try {
      const result=decodeReveal(await session.detail(kind,id,true,next.signal));
      if (!next.signal.aborted) setText(result);
    } catch { if (!next.signal.aborted) setError(true); }
    finally { if (!next.signal.aborted) setLoading(false); }
  };
  return <Stack>
    <Text size="sm" c="dimmed">Sensitive text stays local and is not included in the event list or exports.</Text>
    {text ? <><Button variant="default" onClick={()=>setText(null)}>Hide operation</Button><ReviewText text={text}/></> :
      <Button variant="default" loading={loading} onClick={()=>void reveal()}>Reveal operation</Button>}
    {error && <Alert color="yellow" title="Review unavailable">Request may have expired, changed, or been removed.</Alert>}
  </Stack>;
}

function Inspector({event,onClose}:Readonly<{event:EventRecord;onClose:()=>void}>) {
  return <Modal opened onClose={onClose} title="Event details" size="lg" closeButtonProps={{"aria-label":"Close event details"}}>
    <Stack><Group><RiskBadge decision={event.effective_decision}/><Text size="sm">{timestamp(event.timestamp)}</Text></Group>
      <SimpleGrid cols={{base:1,sm:2}}>
        <Text>Structural: <RiskBadge decision={event.structural_decision}/></Text><Text>Minimum: <RiskBadge decision={event.minimum_decision}/></Text>
        <Text>Historical decision: <RiskBadge decision={event.decision}/></Text><Text>Observed response: {event.observed_response}</Text>
        <Text>Agent: {event.agent}</Text><Text>Source: {event.source}</Text><Text>Profile: {event.profile}</Text><Text>Mode: {event.mode}</Text>
        <Text>Analysis: {event.analysis_status}</Text><Text>Policy: {event.policy_state}</Text>
      </SimpleGrid>
      <Text size="sm">Evidence: {event.analysis_reason_codes.join(', ') || 'Not recorded'}</Text>
      <Reveal kind="events" id={event.id}/>
    </Stack>
  </Modal>;
}

type Filters = {range:TimeRange;source:string;agent:string;decision:string;analysis_status:string};
const defaults:Filters={range:'24h',source:'',agent:'',decision:'',analysis_status:''};
function params(filters:Filters,before:number|null,limit:number,window?:EventWindow) {
  const result=new URLSearchParams({limit:String(limit)});
  if(window){result.set('from',window.from);result.set('until',window.until);}
  else result.set('range',filters.range);
  for(const [key,value] of Object.entries(filters)) if(value && key!=='range') result.set(key,value);
  if(before!==null) result.set('before',String(before));
  return result;
}
const choices=(values:readonly string[])=>values.map(value=>({value,label:value}));

export function ActivityView({compact=false}:Readonly<{compact?:boolean}>) {
  const live=useLive(), session=useSession();
  const [filters,setFilters]=useState<Filters>(defaults);
  const [before,setBefore]=useState<number|null>(null);
  const [fixedWindow,setFixedWindow]=useState<EventWindow|undefined>();
  const [history,setHistory]=useState<(number|null)[]>([]);
  const [selected,setSelected]=useState<number|null>(null);
  const limit=compact?5:50;
  const query=useQuery({queryKey:['console','events',filters,before,limit,fixedWindow],
    queryFn:async({signal})=>decodeEventPage(await session.read('/events',params(filters,before,limit,fixedWindow),signal)),
    enabled:live.connection==='live' && live.status?.database==='ready',retry:false,networkMode:'always',staleTime:Infinity,gcTime:30_000,
    refetchOnWindowFocus:false,refetchOnReconnect:false});
  const update=(key:keyof Filters,value:string|null)=>{
    setFilters(previous=>({...previous,[key]:value??''}));setBefore(null);setFixedWindow(undefined);setHistory([]);setSelected(null);
  };
  const refreshing=live.refreshing.has('events') || query.isStale;
  const page=refreshing ? undefined : query.data;
  const current=page?.events.find(event=>event.id===selected);
  if(live.connection!=='live' || live.status?.database!=='ready') return <Alert color="yellow" title="Activity unavailable">Waiting for verified local event data.</Alert>;
  return <Paper p="md" withBorder><Stack>
    <Group justify='space-between'><Title order={2}>{compact?'Recent activity':'Recorded events'}</Title>{!compact&&page&&!query.isError&&<ExportButton kind='events' params={params(filters,before,limit,page.window??fixedWindow)}/>}</Group>
    {!compact && <SimpleGrid cols={{base:1,xs:2,lg:5}}>
      <Select label="Range" data={choices(['24h','7d','30d'])} value={filters.range} onChange={value=>{if(value)update('range',value);}} allowDeselect={false}/>
      <Select label="Effective decision" placeholder="All decisions" data={choices(decisions)} value={filters.decision||null} onChange={value=>update('decision',value)} clearable/>
      <Select label="Source" placeholder="All sources" data={choices(sources)} value={filters.source||null} onChange={value=>update('source',value)} clearable/>
      <Select label="Agent" placeholder="All agents" data={choices(agents)} value={filters.agent||null} onChange={value=>update('agent',value)} clearable/>
      <Select label="Analysis" placeholder="All evidence" data={choices(analyses)} value={filters.analysis_status||null} onChange={value=>update('analysis_status',value)} clearable/>
    </SimpleGrid>}
    {query.isError && <Alert title="Unable to read events" color="yellow">Refresh or review the local service status.</Alert>}
    {(query.isPending || refreshing) && !query.isError && <Skeleton height={100} aria-label="Loading events"/>}
    {page && !query.isError && <EventTable events={page.events} onSelect={setSelected}/>}
    {!compact && <Group justify="space-between">
      <Button variant="default" disabled={!history.length} onClick={()=>{const previous=history.at(-1)??null;setBefore(previous);if(previous===null){setFixedWindow(undefined);}setHistory(items=>items.slice(0,-1));setSelected(null);}}>Previous</Button>
      <Button variant="default" disabled={!page?.next_before||!page.window||query.isError} onClick={()=>{if(page?.next_before&&page.window){setFixedWindow(page.window);setHistory(items=>[...items,before]);setBefore(page.next_before);setSelected(null);}}}>Next</Button>
    </Group>}
    {current && !query.isError && <Inspector key={current.id} event={current} onClose={()=>setSelected(null)}/>}
  </Stack></Paper>;
}
