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
