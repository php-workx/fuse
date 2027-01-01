import React from "react";
import { act,fireEvent,render,screen } from '@testing-library/react';
import { afterEach,expect,it,vi } from 'vitest';
import { SESSION_KEY,SessionProvider,useSession } from './session';

const token='A'.repeat(43),server='2027-01-01T12:00:00Z';
const old={read_only:true,server_time:server,expires_at:'2027-01-01T20:00:00Z',idle_expires_at:'2027-01-01T12:00:01Z'};
const renewed={...old,idle_expires_at:'2027-01-01T12:15:00Z'};
const status={database:'ready',secret:'available',mode:'enabled',profile:'strict',policy:'primary'};
const json=(value:unknown)=>new Response(JSON.stringify(value));
function Probe(){
  const session=useSession();
  return <><div>{session.phase}</div><div>{session.error}</div><button onClick={()=>void session.refresh()}>Refresh</button></>;
}
afterEach(()=>{vi.useRealTimers();vi.unstubAllGlobals();sessionStorage.clear();});
it('does not expire a renewed lease while the subsequent status read is still pending',async()=>{
  vi.useFakeTimers({toFake:['setTimeout','clearTimeout','Date']});
  vi.setSystemTime(new Date(server));
  sessionStorage.setItem(SESSION_KEY,token);
  let renew=false,resolveStatus:((r:Response)=>void)|undefined;
  vi.stubGlobal('fetch',vi.fn(async(path:string)=>{
    if(path==='/api/v1/session')return json(renew?renewed:old);
    if(path==='/api/v1/status')return renew?new Promise<Response>(resolve=>{resolveStatus=resolve;}):json(status);
    throw new Error('unexpected path');
  }));
  await act(async()=>{render(<SessionProvider><Probe/></SessionProvider>);});
  expect(screen.getByText('paired')).toBeVisible();
  await act(async()=>{await vi.advanceTimersByTimeAsync(800);});
  renew=true;
  await act(async()=>fireEvent.click(screen.getByRole('button',{name:'Refresh'})));
  expect(resolveStatus).toBeDefined();
  await act(async()=>{await vi.advanceTimersByTimeAsync(400);});
  expect(sessionStorage.getItem(SESSION_KEY)).toBe(token);
  expect(screen.queryByText('Session expired. Request a fresh pairing code.')).not.toBeInTheDocument();
  await act(async()=>resolveStatus?.(json(status)));
  expect(screen.getByText('paired')).toBeVisible();
});

it('accepts a writable session and posts only the opaque revision and explicit decision',async()=>{
  sessionStorage.setItem(SESSION_KEY,token);
  const writable={...renewed,read_only:false};
  const fetcher=vi.fn(async(path:string,options?:RequestInit)=>{
    if(path==='/api/v1/session')return json(writable);
    if(path==='/api/v1/status')return json(status);
    if(path==='/api/v1/pending/'+token+'/response'){
      expect(options?.method).toBe('POST');
      expect(JSON.parse(String(options?.body))).toEqual({revision:token,decision:'approve',scope:'once'});
      expect(new Headers(options?.headers).get('Authorization')).toBe('Bearer '+token);
      return json({recorded:true,audited:false});
    }
    throw new Error('unexpected path');
  });
  vi.stubGlobal('fetch',fetcher);
  function WritableProbe(){
    const session=useSession();
    const [receipt,setReceipt]=React.useState('');
    return <><div>{session.phase}</div><div>{String(session.view?.read_only)}</div><button onClick={()=>void session.respond(token,token,'approve','once',new AbortController().signal).then(value=>setReceipt(String(value.recorded)+'/'+String(value.audited)))}>Respond</button><div>{receipt}</div></>;
  }
  await act(async()=>{render(<SessionProvider><WritableProbe/></SessionProvider>);});
  expect(screen.getByText('paired')).toBeVisible();
  expect(screen.getByText('false')).toBeVisible();
  await act(async()=>fireEvent.click(screen.getByRole('button',{name:'Respond'})));
  expect(screen.getByText('true/false')).toBeVisible();
  expect(fetcher.mock.calls.filter(([path])=>path.endsWith('/response'))).toHaveLength(1);
});

it('uses CORS fetch mode for local POSTs while retaining no-referrer and no credentials',async()=>{
  const writable={...renewed,read_only:false};
  const fetcher=vi.fn(async(path:string,options?:RequestInit)=>{
    if(path==='/api/v1/session/pair')return json({...writable,token});
    if(path==='/api/v1/status')return json(status);
    if(path.endsWith('/reveal'))return json({complete:true});
    if(path.endsWith('/response'))return json({recorded:true,audited:true});
    if(path.endsWith('/revoke'))return json({revoked:true});
    if(path==='/api/v1/session/logout')return json({logged_out:true});
    throw new Error('unexpected path '+String(options?.method));
  });
  vi.stubGlobal('fetch',fetcher);
  function ModeProbe(){
    const session=useSession();
    const signal=new AbortController().signal;
    return <><div>{session.phase}</div><button onClick={()=>void session.pair(token)}>Pair</button>
      <button onClick={()=>void session.detail('pending',token,true,signal)}>Reveal</button>
      <button onClick={()=>void session.respond(token,token,'approve','once',signal)}>Respond</button>
      <button onClick={()=>void session.revoke(token,token,signal)}>Revoke</button>
      <button onClick={()=>void session.logout()}>Logout</button></>;
  }
  render(<SessionProvider><ModeProbe/></SessionProvider>);
  await act(async()=>fireEvent.click(screen.getByRole('button',{name:'Pair'})));
  expect(screen.getByText('paired')).toBeVisible();
  for(const name of ['Reveal','Respond','Revoke','Logout'])await act(async()=>fireEvent.click(screen.getByRole('button',{name})));
  const posts=fetcher.mock.calls.filter(([,options])=>options?.method==='POST');
  expect(posts).toHaveLength(5);
  for(const [path,options] of posts){
    expect(path).toMatch(/^\/api\/v1\//);
    expect(options).toMatchObject({mode:'cors',referrerPolicy:'no-referrer',credentials:'omit',redirect:'error'});
  }
  const reads=fetcher.mock.calls.filter(([,options])=>options?.method==='GET');
  expect(reads.length).toBeGreaterThan(0);
  expect(reads.every(([,options])=>options?.mode==='same-origin')).toBe(true);
});
