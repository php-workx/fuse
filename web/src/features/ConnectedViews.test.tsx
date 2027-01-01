import { MantineProvider } from '@mantine/core';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act,fireEvent,render,screen,waitFor } from '@testing-library/react';
import { afterEach,expect,it,vi } from 'vitest';
import { SESSION_KEY,SessionProvider,useSession } from '../api/session';
import { LiveProvider } from '../api/LiveProvider';
import { ActivityView } from './Activity';
import { ApprovalsView } from './Approvals';
import { SummaryView } from './Summary';

const token='A'.repeat(43),handle='B'.repeat(42)+'A',epoch='C'.repeat(43);
const now='2027-01-01T12:00:00Z',from='2026-12-31T12:00:00Z';
const view={read_only:true,server_time:now,expires_at:'2027-01-01T20:00:00Z',idle_expires_at:'2027-01-01T12:15:00Z'};
const status={database:'ready',secret:'available',mode:'enabled',profile:'strict',policy:'primary'};
const event=(id:number)=>({id,timestamp:now,decision:'SAFE',structural_decision:'SAFE',effective_decision:'SAFE',source:'hook',agent:'claude',profile:'strict',mode:'unknown',observed_response:'unknown',analysis_status:'complete',policy_state:'primary'});
const pending={handle,created_at:now,expires_at:view.idle_expires_at,source:'hook',action_kind:'shell'};
const json=(body:unknown,code=200)=>new Response(JSON.stringify(body),{status:code});
const detail={command:'private inert fixture',reason:'local review',cwd:'/local',workspace:'',complete:true};
function Protected({children}:Readonly<{children:React.ReactNode}>) { return useSession().phase==='paired'?children:null; }
function mount(node:React.ReactNode,extra:(path:string,init?:RequestInit)=>Response|Promise<Response>|undefined,writable=false) {
  sessionStorage.setItem(SESSION_KEY,token);
  let stream:ReadableStreamDefaultController<Uint8Array>;
  const send=(sequence:number,changed:string[])=>stream.enqueue(new TextEncoder().encode('data: '+JSON.stringify({epoch,sequence,changed,server_now:now})+'\n\n'));
  const calls:string[]=[];
  vi.stubGlobal('fetch',vi.fn(async(path:string,init?:RequestInit)=>{
    calls.push(path);
    expect(new Headers(init?.headers).get('Authorization')).toBe('Bearer '+token);
    expect(new Headers(init?.headers).has('X-Fuse-Activity')).toBe(false);
    if(path==='/api/v1/session')return json({...view,read_only:!writable});
    if(path==='/api/v1/status')return json(status);
    if(path==='/api/v1/stream')return new Response(new ReadableStream({start(c){stream=c;send(0,['refresh']);}}),{headers:{'Content-Type':'text/event-stream'}});
    const result=extra(path,init);if(result)return result;
    if(path==='/api/v1/pending?limit=100')return json({items:[pending],database:'ready',secret:'available',rejected_in_page:0});
    if(path==='/api/v1/grants?limit=100')return json({items:[],database:'ready',secret:'available',rejected_in_page:0});
    throw new Error('unexpected path '+path);
  }));
  const client=new QueryClient({defaultOptions:{queries:{retry:false}}});
  render(<MantineProvider env="test"><QueryClientProvider client={client}><SessionProvider onClear={()=>client.clear()}><LiveProvider><Protected>{node}</Protected></LiveProvider></SessionProvider></QueryClientProvider></MantineProvider>);
  return {calls,send,client};
}
afterEach(()=>{vi.unstubAllGlobals();sessionStorage.clear();});
it('pages against a fixed time window and reveals local text only after deliberate POST',async()=>{
  const {calls}=mount(<ActivityView/>,(path,init)=>{
    if(path==='/api/v1/events/1/reveal'){
      expect(init?.method).toBe('POST');
      return json(detail);
    }
    if(path.startsWith('/api/v1/events?')){
      const q=new URLSearchParams(path.split('?')[1]);
      return q.has('before')?json({events:[event(1)],from,until:now}):json({events:[event(2)],next_before:2,from,until:now});
    }
  });
  await screen.findByRole('button',{name:'Inspect event 2'});
  fireEvent.click(screen.getByRole('button',{name:'Next'}));
  await screen.findByRole('button',{name:'Inspect event 1'});
  const request=calls.find(path=>path.includes('before=2'));
  expect(request).toContain('from='+encodeURIComponent(from));
  expect(request).toContain('until='+encodeURIComponent(now));
  expect(request).not.toContain('range=');
  fireEvent.click(screen.getByRole('button',{name:'Inspect event 1'}));
  expect(screen.queryByText(detail.command)).not.toBeInTheDocument();
  expect(calls).not.toContain('/api/v1/events/1/reveal');
  fireEvent.click(screen.getByRole('button',{name:'Reveal operation'}));
  expect(await screen.findByText(detail.command)).toBeVisible();
  fireEvent.click(screen.getByRole('button',{name:'Hide operation'}));
  expect(screen.queryByText(detail.command)).not.toBeInTheDocument();
  fireEvent.keyDown(document,{key:'Escape'});
  fireEvent.click(screen.getByRole('button',{name:'Previous'}));
  await screen.findByRole('button',{name:'Inspect event 2'});
});
it('drops pending sensitive details when another client resolves the row and clears cache on 401',async()=>{
  let items=[pending],authorized=true;
  const {send,client}=mount(<ApprovalsView/>,(path,init)=>{
    if(path==='/api/v1/pending?limit=100')return authorized?json({items,database:'ready',secret:'available',rejected_in_page:0}):json({},401);
    if(path==='/api/v1/pending/'+handle+'/reveal'){
      expect(init?.method).toBe('POST');return json(detail);
    }
  });
  fireEvent.click(await screen.findByRole('button',{name:'Review request'}));
  fireEvent.click(screen.getByRole('button',{name:'Reveal operation'}));
  expect(await screen.findByText(detail.command)).toBeVisible();
  items=[];
  await act(async()=>send(1,['pending']));
  await screen.findByText('No verified requests are pending in this page.');
  expect(screen.queryByText(detail.command)).not.toBeInTheDocument();
  authorized=false;
  await act(async()=>send(2,['pending']));
  await waitFor(()=>expect(sessionStorage.getItem(SESSION_KEY)).toBeNull());
  await waitFor(()=>expect(client.getQueryCache().getAll()).toHaveLength(0));
});

it('never shows a cached continuation when the current first-page verifier is unavailable',async()=>{
  const cursor='D'.repeat(43),second={...pending,handle:'E'.repeat(43),action_kind:'native_file'};
  let secret='available';
  const {send}=mount(<ApprovalsView/>,path=>{
    if(path==='/api/v1/pending?limit=100')return json({items:[pending],database:'ready',secret,rejected_in_page:0,next_cursor:cursor});
    if(path.includes('cursor='+cursor))return json({items:[second],database:'ready',secret:'available',rejected_in_page:0});
  });
  await screen.findByRole('button',{name:'Next page'});
  fireEvent.click(screen.getByRole('button',{name:'Next page'}));
  expect(await screen.findByText('native_file')).toBeVisible();
  secret='unavailable';
  await act(async()=>send(1,['pending']));
  await screen.findByRole('button',{name:'Return to first page'});
  expect(screen.queryByText('native_file')).not.toBeInTheDocument();
  expect(screen.queryByRole('button',{name:'Review request'})).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole('button',{name:'Return to first page'}));
  expect(await screen.findByText('Queue not verified')).toBeVisible();
});

it('refreshes an initial summary invalidated while a read is outstanding',async()=>{
  let resolveInitial:((r:Response)=>void)|undefined;
  let changed=false;
  const summary=(total:number)=>json({from,until:now,as_of:now,stale:false,total,approval_required:0,observed_approvals:0,observed_denials:0,dry_run:0,
    by_decision:{SAFE:total},by_effective_decision:{SAFE:total},by_source:{hook:total},by_agent:{claude:total},by_analysis_status:{complete:total},
    by_policy_state:{primary:total},by_source_agent:{'hook/claude':total},approval_by_source_agent:{},analysis_by_source_agent:{'hook/claude / complete':total},
    buckets:[{start:from,count:total}],unknown_bucket:0,judge:{evaluated:0,comparable:0,agreed:0,errors:0,applied:0,latency_samples:0,average_latency_ms:0}});
  const {send}=mount(<SummaryView/>,path=>{
    if(path.startsWith('/api/v1/summary?')){
      if(changed)return summary(2);
      return new Promise<Response>(resolve=>{resolveInitial=resolve;});
    }
  });
  await waitFor(()=>expect(resolveInitial).toBeDefined());
  changed=true;
  await act(async()=>send(1,['summary']));
  await act(async()=>resolveInitial?.(summary(1)));
  await screen.findByText('Total observations');
  expect(screen.getAllByText('2',{exact:true}).length).toBeGreaterThan(0);
  expect(screen.queryByText('1',{exact:true})).not.toBeInTheDocument();
});

it('requires explicit reveal, approves once by default, and reports only recorded response',async()=>{
  let posts=0, items=[pending];
  const revision='D'.repeat(42)+'A';
  mount(<ApprovalsView/>,(path,init)=>{
    if(path==='/api/v1/pending?limit=100')return json({items,database:'ready',secret:'available',rejected_in_page:0});
    if(path==='/api/v1/pending/'+handle+'/reveal')return json({...detail,summary:{handle},revision,scopes:['once','command','forever']});
    if(path==='/api/v1/pending/'+handle+'/response'){
      posts++;
      expect(JSON.parse(String(init?.body))).toEqual({revision,decision:'approve',scope:'once'});
      items=[];
      return json({recorded:true,audited:true});
    }
    if(path==='/api/v1/grants?limit=100')return json({items:[],database:'ready',secret:'available',rejected_in_page:0});
  },true);
  fireEvent.click(await screen.findByRole('button',{name:'Review request'}));
  expect(screen.queryByText(detail.command)).not.toBeInTheDocument();
  expect(screen.queryByRole('button',{name:'Approve once'})).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole('button',{name:'Reveal operation'}));
  expect(await screen.findByText(detail.command)).toBeVisible();
  expect(screen.getByRole('radio',{name:'Once'})).toBeChecked();
  fireEvent.click(screen.getByRole('button',{name:'Approve once'}));
  expect(await screen.findByText('Response recorded')).toBeVisible();
  expect(posts).toBe(1);
  expect(screen.queryByText(detail.command)).not.toBeInTheDocument();
});

it('requires explicit grant revocation and does not offer revocation on consumed history',async()=>{
  const revision='D'.repeat(42)+'A',grantHandle='E'.repeat(42)+'A',consumedHandle='F'.repeat(42)+'A';
  const grant={handle:grantHandle,reference:'a'.repeat(24),decision:'APPROVAL',scope:'command',status:'active',created_at:now,expires_at:view.idle_expires_at,revocable:true};
  const consumed={...grant,handle:consumedHandle,reference:'b'.repeat(24),status:'consumed',revocable:false};
  let grants=[grant,consumed],requests=0;
  mount(<ApprovalsView/>,(path,init)=>{
    if(path==='/api/v1/grants?limit=100')return json({items:grants,database:'ready',secret:'available',rejected_in_page:0});
    if(path==='/api/v1/grants/'+grantHandle+'/reveal')return json({...detail,available:true,action_kind:'shell',summary:{...grant,revision}});
    if(path==='/api/v1/grants/'+grantHandle+'/revoke'){
      requests++;
      expect(JSON.parse(String(init?.body))).toEqual({revision,confirm:'revoke'});
      grants=[consumed];return json({revoked:true});
    }
  },true);
  expect(await screen.findByText('Grant history')).toBeVisible();
  expect(await screen.findByText('Consumed')).toBeVisible();
  expect(await screen.findAllByRole('button',{name:'Review revocation'})).toHaveLength(1);
  fireEvent.click(screen.getByRole('button',{name:'Review revocation'}));
  expect(requests).toBe(0);
  expect(screen.getByRole('button',{name:'Revoke grant'})).toBeDisabled();
  expect(screen.queryByText(detail.command)).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole('button',{name:'Reveal grant operation'}));
  expect(await screen.findByText(detail.command)).toBeVisible();
  fireEvent.click(screen.getByRole('button',{name:'Revoke grant'}));
  expect(await screen.findByText('Grant revoked')).toBeVisible();
  expect(requests).toBe(1);
  await waitFor(()=>expect(screen.queryByRole('button',{name:'Review revocation'})).not.toBeInTheDocument());
});

it('requires explicit reusable-scope confirmation and never retries an uncertain response',async()=>{
  let posts=0,body:unknown;
  const revision='D'.repeat(42)+'A';
  mount(<ApprovalsView/>,(path,init)=>{
    if(path==='/api/v1/pending/'+handle+'/reveal')return json({...detail,summary:{handle},revision,scopes:['once','command','forever']});
    if(path==='/api/v1/pending/'+handle+'/response'){
      posts++;
      body=JSON.parse(String(init?.body));
      throw new Error('connection lost after submission');
    }
  },true);
  fireEvent.click(await screen.findByRole('button',{name:'Review request'}));
  fireEvent.click(screen.getByRole('button',{name:'Reveal operation'}));
  fireEvent.click(await screen.findByRole('radio',{name:'Forever'}));
  expect(screen.getByRole('button',{name:'Approve forever'})).toBeDisabled();
  expect(screen.queryByRole('radio',{name:'This session (24 hours)'})).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole('checkbox',{name:'I explicitly confirm this reusable scope'}));
  fireEvent.click(screen.getByRole('button',{name:'Approve forever'}));
  expect(await screen.findByText('Response outcome unknown')).toBeVisible();
  expect(posts).toBe(1);
  expect(body).toEqual({revision,decision:'approve',scope:'forever'});
  expect(screen.queryByText(detail.command)).not.toBeInTheDocument();
});

it('does not approve an incomplete display and permits only explicit once denial',async()=>{
  const revision='D'.repeat(42)+'A';
  let posts=0;
  mount(<ApprovalsView/>,(path,init)=>{
    if(path==='/api/v1/pending/'+handle+'/reveal')return json({...detail,complete:false,summary:{handle},revision,scopes:[]});
    if(path==='/api/v1/pending/'+handle+'/response'){
      posts++;
      expect(JSON.parse(String(init?.body))).toEqual({revision,decision:'deny',scope:'once'});
      return json({recorded:true,audited:false});
    }
  },true);
  fireEvent.click(await screen.findByRole('button',{name:'Review request'}));
  fireEvent.click(screen.getByRole('button',{name:'Reveal operation'}));
  expect(await screen.findByText('Approval disabled')).toBeVisible();
  expect(screen.getByRole('button',{name:'Approve once'})).toBeDisabled();
  fireEvent.click(screen.getByRole('button',{name:'Deny once'}));
  expect(await screen.findByText('Response recorded')).toBeVisible();
  expect(screen.getByText(/audit observation is unavailable/)).toBeVisible();
  expect(posts).toBe(1);
});

it('confirms an older grant by its reference and reports uncertain revocation without retry',async()=>{
  const revision='D'.repeat(42)+'A',grantHandle='E'.repeat(42)+'A';
  const grant={handle:grantHandle,reference:'a'.repeat(24),decision:'APPROVAL',scope:'command',status:'active',created_at:now,expires_at:view.idle_expires_at,revocable:true};
  const bodies:unknown[]=[];
  mount(<ApprovalsView/>,(path,init)=>{
    if(path==='/api/v1/grants?limit=100')return json({items:[grant],database:'ready',secret:'available',rejected_in_page:0});
    if(path==='/api/v1/grants/'+grantHandle+'/reveal')return json({available:false,complete:false,command:'',reason:'',cwd:'',workspace:'',action_kind:'',summary:{...grant,revision}});
    if(path==='/api/v1/grants/'+grantHandle+'/revoke'){
      bodies.push(JSON.parse(String(init?.body)));
      throw new Error('lost connection');
    }
  },true);
  fireEvent.click(await screen.findByRole('button',{name:'Review revocation'}));
  expect(screen.getByText('Reference: '+grant.reference)).toBeVisible();
  fireEvent.click(screen.getByRole('button',{name:'Reveal grant operation'}));
  expect(await screen.findByText('Operation unavailable')).toBeVisible();
  expect(screen.getByRole('button',{name:'Revoke grant'})).toBeDisabled();
  fireEvent.click(screen.getByRole('checkbox',{name:'I explicitly confirm this grant reference despite incomplete operation details'}));
  fireEvent.click(screen.getByRole('button',{name:'Revoke grant'}));
  expect(await screen.findByText('Revocation outcome unknown')).toBeVisible();
  expect(bodies).toEqual([{revision,confirm:'revoke'}]);
});

it('temporarily hides grant detail during a refresh and restores it only for the same verified grant',async()=>{
  const revision='D'.repeat(42)+'A',grantHandle='E'.repeat(42)+'A';
  const grant={handle:grantHandle,reference:'a'.repeat(24),decision:'APPROVAL',scope:'command',status:'active',created_at:now,expires_at:view.idle_expires_at,revocable:true};
  const page={items:[grant],database:'ready',secret:'available',rejected_in_page:0};
  let deferRefresh=false,resolveRefresh:((response:Response)=>void)|undefined;
  const {send}=mount(<ApprovalsView/>,path=>{
    if(path==='/api/v1/grants?limit=100')return deferRefresh?new Promise<Response>(resolve=>{resolveRefresh=resolve;}):json(page);
    if(path==='/api/v1/grants/'+grantHandle+'/reveal')return json({...detail,available:true,action_kind:'shell',summary:{...grant,revision}});
  },true);
  fireEvent.click(await screen.findByRole('button',{name:'Review revocation'}));
  fireEvent.click(screen.getByRole('button',{name:'Reveal grant operation'}));
  expect(await screen.findByText(detail.command)).toBeVisible();
  expect(screen.getByRole('button',{name:'Revoke grant'})).toBeEnabled();
  deferRefresh=true;
  await act(async()=>send(1,['events']));
  await waitFor(()=>expect(resolveRefresh).toBeDefined());
  expect(screen.queryByText(detail.command)).not.toBeInTheDocument();
  expect(screen.getByRole('button',{name:'Revoke grant'})).toBeDisabled();
  deferRefresh=false;
  await act(async()=>resolveRefresh?.(json(page)));
  expect(await screen.findByText(detail.command)).toBeVisible();
  expect(screen.getByRole('button',{name:'Revoke grant'})).toBeEnabled();
});
