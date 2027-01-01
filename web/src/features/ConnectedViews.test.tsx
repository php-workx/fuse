import { MantineProvider } from '@mantine/core';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act,fireEvent,render,screen,waitFor } from '@testing-library/react';
import { afterEach,expect,it,vi } from 'vitest';
import { SESSION_KEY,SessionProvider,useSession } from '../api/session';
import { LiveProvider } from '../api/LiveProvider';
import { ActivityView } from './Activity';
import { ApprovalsView } from './Approvals';

const token='A'.repeat(43),handle='B'.repeat(43),epoch='C'.repeat(43);
const now='2027-01-01T12:00:00Z',from='2026-12-31T12:00:00Z';
const view={read_only:true,server_time:now,expires_at:'2027-01-01T20:00:00Z',idle_expires_at:'2027-01-01T12:15:00Z'};
const status={database:'ready',secret:'available',mode:'enabled',profile:'strict',policy:'primary'};
const event=(id:number)=>({id,timestamp:now,decision:'SAFE',structural_decision:'SAFE',effective_decision:'SAFE',source:'hook',agent:'claude',profile:'strict',mode:'unknown',observed_response:'unknown',analysis_status:'complete',policy_state:'primary'});
const pending={handle,created_at:now,expires_at:view.idle_expires_at,source:'hook',action_kind:'shell'};
const json=(body:unknown,code=200)=>new Response(JSON.stringify(body),{status:code});
const detail={command:'private inert fixture',reason:'local review',cwd:'/local',workspace:'',complete:true};
function Protected({children}:Readonly<{children:React.ReactNode}>) { return useSession().phase==='paired'?children:null; }
function mount(node:React.ReactNode,extra:(path:string,init?:RequestInit)=>Response|undefined) {
  sessionStorage.setItem(SESSION_KEY,token);
  let stream:ReadableStreamDefaultController<Uint8Array>;
  const send=(sequence:number,changed:string[])=>stream.enqueue(new TextEncoder().encode('data: '+JSON.stringify({epoch,sequence,changed,server_now:now})+'\n\n'));
  const calls:string[]=[];
  vi.stubGlobal('fetch',vi.fn(async(path:string,init?:RequestInit)=>{
    calls.push(path);
    expect(new Headers(init?.headers).get('Authorization')).toBe('Bearer '+token);
    expect(new Headers(init?.headers).has('X-Fuse-Activity')).toBe(false);
    if(path==='/api/v1/session')return json(view);
    if(path==='/api/v1/status')return json(status);
    if(path==='/api/v1/stream')return new Response(new ReadableStream({start(c){stream=c;send(0,['refresh']);}}),{headers:{'Content-Type':'text/event-stream'}});
    const result=extra(path,init);if(result)return result;
    if(path==='/api/v1/pending?limit=100')return json({items:[pending],database:'ready',secret:'available',rejected_in_page:0});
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
