import { MantineProvider } from '@mantine/core';
import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { decodeSummary, type Summary } from '../api/summary';
import { DecisionMetrics, JudgeMetrics, SummaryState } from './Summary';

const fixture = {
  from: '2027-01-01T00:00:00Z', until: '2027-01-02T00:00:00Z', as_of: '2027-01-02T00:00:01Z', stale:false,
  total:1284, approval_required:20, observed_approvals:12, observed_denials:3, dry_run:8,
  by_effective_decision:{SAFE:1220, CAUTION:25, APPROVAL:20, BLOCKED:15, unknown:4},
  by_decision:{SAFE:1220, CAUTION:25, APPROVAL:20, BLOCKED:15, unknown:4},
  by_source:{hook:1250,tui:34}, by_agent:{claude:1200,codex:84}, by_analysis_status:{complete:1260,incomplete:24},
  by_policy_state:{primary:1284}, by_source_agent:{'hook/claude':1200,'hook/codex':50,'tui/codex':34}, approval_by_source_agent:{'hook/claude':20},
  analysis_by_source_agent:{'hook/claude / complete':1200,'hook/codex / complete':50,'tui/codex / complete':10,'tui/codex / incomplete':24},
  buckets:[{start:'2027-01-01T00:00:00Z',count:1284}],unknown_bucket:0,
  judge:{evaluated:40,comparable:25,agreed:20,errors:3,applied:10,latency_samples:30,average_latency_ms:28.5},
};
function show(node: React.ReactNode) { return render(<MantineProvider env="test">{node}</MantineProvider>); }
describe('summary projection', () => {
  it('validates known count totals and rejects inconsistent or malformed payloads', () => {
    expect(decodeSummary(fixture).total).toBe(1284);
    expect(() => decodeSummary({...fixture, total:2})).toThrow();
    expect(() => decodeSummary({...fixture, judge:{...fixture.judge, agreed:26}})).toThrow();
    expect(() => decodeSummary({...fixture, by_effective_decision:{SAFE:-1}})).toThrow();
  });
  it('distinguishes approval-required classifications from observed human responses and unknown decisions', () => {
    show(<DecisionMetrics summary={decodeSummary(fixture)}/>);
    expect(screen.getByText('1,284')).toBeVisible();
    expect(screen.getByText('Approval required')).toBeVisible();
    expect(screen.getByText('Observed approvals')).toBeVisible();
    expect(screen.getByText('Observed denials')).toBeVisible();
    expect(screen.getByText('Unknown')).toBeVisible();
    expect(screen.getByText('Dry run')).toBeVisible();
  });
  it('uses comparable judge decisions for agreement and does not invent a rate with zero denominator', () => {
    const s = decodeSummary(fixture);
    const {rerender} = show(<JudgeMetrics summary={s}/>);
    expect(screen.getByText('80.0%')).toBeVisible();
    expect(screen.getByText('20 of 25 comparable decisions')).toBeVisible();
    rerender(<MantineProvider env="test"><JudgeMetrics summary={{...s,judge:{...s.judge,comparable:0,agreed:0}}}/></MantineProvider>);
    expect(screen.getByText('Not available')).toBeVisible();
  });
  it('shows stale or unavailable data without claiming zero', () => {
    const stale: Summary = {...decodeSummary(fixture),stale:true};
    show(<SummaryState summary={stale} connection="live" database="ready" error={false} loading={false}/>);
    expect(screen.getByText('Stale snapshot')).toBeVisible();
  });
});
