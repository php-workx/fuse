import { Alert, Badge, Group, Paper, SegmentedControl, SimpleGrid, Skeleton, Stack, Table, Text, Title } from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import { lazy, Suspense, useState } from 'react';
import { ExportButton } from './ExportButton';
import { useSession } from '../api/session';
import { useLive } from '../api/LiveProvider';
import { decodeSummary, decisions, type Counts, type Summary, type TimeRange } from '../api/summary';

const TrendChart = lazy(() => import('./TrendChart'));
const format = (n: number) => n.toLocaleString('en-US');
export const riskColors: Record<string,string> = { SAFE:'green', CAUTION:'blue', APPROVAL:'yellow', BLOCKED:'red', unknown:'gray' };
const label = (name: string) => name === 'unknown' ? 'Unknown' : name;

function Metric({ name, value, note, color }: Readonly<{ name: string; value: string; note?: string; color?: string }>) {
  return <Paper p="md" withBorder><Stack gap="xs">
    <Text size="sm" c="dimmed">{name}</Text><Text size="xl" fw={700} c={color}>{value}</Text>
    {note && <Text size="xs" c="dimmed">{note}</Text>}
  </Stack></Paper>;
}

export function DecisionMetrics({ summary }: Readonly<{ summary: Summary }>) {
  return <Stack>
    <SimpleGrid cols={{base:1,xs:2,lg:4}}>
      <Metric name="Total observations" value={format(summary.total)} note="Recorded policy events"/>
      <Metric name="Approval required" value={format(summary.approval_required)} note="Effective classifications, excluding human responses" color="yellow"/>
      <Metric name="Observed approvals" value={format(summary.observed_approvals)} note="Explicit recorded TUI/web responses"/>
      <Metric name="Observed denials" value={format(summary.observed_denials)} note="Explicit recorded TUI/web responses"/>
    </SimpleGrid>
    <SimpleGrid cols={{base:2,sm:3,lg:6}}>
      {decisions.map(decision => <Metric key={decision} name={label(decision)} value={format(summary.by_effective_decision[decision] ?? 0)} color={riskColors[decision]}/>)}
      <Metric name="Dry run" value={format(summary.dry_run)} note="Recorded dry-run events"/>
    </SimpleGrid>
  </Stack>;
}
export function JudgeMetrics({ summary }: Readonly<{ summary: Summary }>) {
  const j = summary.judge;
  return <Paper p="lg" withBorder><Stack>
    <Title order={3}>Judge diagnostics</Title>
    <SimpleGrid cols={{base:1,sm:3}}>
      <Metric name="Agreement" value={j.comparable ? `${(100*j.agreed/j.comparable).toFixed(1)}%` : 'Not available'}
        note={`${format(j.agreed)} of ${format(j.comparable)} comparable decisions`}/>
      <Metric name="Judge evaluated" value={format(j.evaluated)} note={`${format(j.errors)} errors · ${format(j.applied)} applied`}/>
      <Metric name="Average latency" value={j.latency_samples ? `${j.average_latency_ms.toFixed(1)} ms` : 'Not available'}
        note={`${format(j.latency_samples)} latency samples`}/>
    </SimpleGrid>
    <Text c="dimmed" size="sm">Agreement compares the judge with the structural classification, not a human approval or execution result.</Text>
  </Stack></Paper>;
}

function CountsTable({ title, counts }: Readonly<{title:string;counts:Counts}>) {
  const entries = Object.entries(counts).sort(([a],[b]) => a.localeCompare(b));
  return <Paper p="md" withBorder><Title order={3} size="h4" mb="sm">{title}</Title>
    {entries.length === 0 ? <Text size="sm" c="dimmed">No observations in this window.</Text> :
      <Table><Table.Thead><Table.Tr><Table.Th>Category</Table.Th><Table.Th ta="right">Count</Table.Th></Table.Tr></Table.Thead>
        <Table.Tbody>{entries.map(([key,n])=><Table.Tr key={key}><Table.Td>{label(key)}</Table.Td><Table.Td ta="right">{format(n)}</Table.Td></Table.Tr>)}</Table.Tbody>
      </Table>}
  </Paper>;
}

export function SummaryState({summary, connection, database, error, loading}: Readonly<{
  summary: Summary | undefined; connection: string; database: string | undefined; error: boolean; loading: boolean;
}>) {
  if (database === 'missing') return <Alert title="No local event database" color="blue">Fuse has not recorded local observations yet. No database was created by this console.</Alert>;
  if (connection !== 'live' || database !== 'ready' || error) return <Alert title="Summary unavailable" color="yellow">Live verified observations are unavailable. Cached values are not shown as current.</Alert>;
  if (loading || !summary) return <Skeleton height={120} aria-label="Loading summary"/>;
  if (summary.stale) return <Alert title="Stale snapshot" color="yellow">The local summary has not refreshed. Wait for a current snapshot.</Alert>;
  return <Group justify="space-between"><Badge color="green" variant="light">Current snapshot</Badge>
    <Text size="xs" c="dimmed">As of {new Date(summary.as_of).toLocaleString()}</Text></Group>;
}

export function SummaryView({ statistics = false }: Readonly<{ statistics?: boolean }>) {
  const session = useSession(), live = useLive();
  const [range,setRange] = useState<TimeRange>('24h');
  const query = useQuery({ queryKey:['console','summary',range],
    queryFn:async ({signal}) => decodeSummary(await session.read('/summary',new URLSearchParams({range}),signal)),
    enabled:live.connection === 'live' && live.status?.database === 'ready', retry:false, networkMode:'always', staleTime:Infinity, gcTime:60_000,
    refetchOnWindowFocus:false, refetchOnReconnect:false });
  const refreshing=live.refreshing.has('summary') || query.isStale;
  const summary = refreshing ? undefined : query.data;
  const ready = live.connection === 'live' && live.status?.database === 'ready' && !query.isError && summary && !summary.stale;
  return <Stack>
    <Group justify="space-between"><Title order={2}>{statistics ? 'Decision statistics' : 'Policy overview'}</Title>
      <SegmentedControl aria-label="Time range" value={range} onChange={value => setRange(value as TimeRange)}
        data={[{label:'24h',value:'24h'},{label:'7d',value:'7d'},{label:'30d',value:'30d'}]}/></Group>
    <SummaryState summary={summary} loading={query.isPending || refreshing} error={query.isError} connection={live.connection} database={live.status?.database}/>
    {ready && <>{statistics&&<ExportButton kind='stats' params={new URLSearchParams({range})}/>}<DecisionMetrics summary={summary}/>
      <Trend summary={summary}/>
      {statistics && <><SimpleGrid cols={{base:1,sm:2}}>
        <CountsTable title="By source" counts={summary.by_source}/><CountsTable title="By agent" counts={summary.by_agent}/>
        <CountsTable title="Analysis evidence" counts={summary.by_analysis_status}/><CountsTable title="Policy source" counts={summary.by_policy_state}/>
        <CountsTable title="Source and agent" counts={summary.by_source_agent}/><CountsTable title="Approval required by source and agent" counts={summary.approval_by_source_agent}/>
      </SimpleGrid><JudgeMetrics summary={summary}/></>}
    </>}
  </Stack>;
}

function Trend({ summary }: Readonly<{summary: Summary}>) {
  return <Paper withBorder p="md"><Stack><Title order={3}>Decision activity</Title>
    {summary.total === 0 ? <Text c="dimmed">No observations in this time range.</Text> : <>
      <Suspense fallback={<Skeleton h={220} aria-label="Loading chart"/>}><TrendChart buckets={summary.buckets}/></Suspense>
      <Table.ScrollContainer minWidth={240}>
      <Table><Table.Thead><Table.Tr><Table.Th>Bucket start (UTC)</Table.Th><Table.Th ta="right">Observations</Table.Th></Table.Tr></Table.Thead>
        <Table.Tbody>{summary.buckets.map(item=><Table.Tr key={item.start}><Table.Td>{item.start}</Table.Td><Table.Td ta="right">{format(item.count)}</Table.Td></Table.Tr>)}</Table.Tbody>
      </Table></Table.ScrollContainer></>}
    {summary.unknown_bucket > 0 && <Text c="dimmed" size="sm">{format(summary.unknown_bucket)} events with unknown time bucket.</Text>}
  </Stack></Paper>;
}
