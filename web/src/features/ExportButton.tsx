import { Alert, Button, Stack } from '@mantine/core';
import { useEffect, useRef, useState } from 'react';
import { useSession } from '../api/session';
import { downloadJSON, projectEventExport, projectStatsExport } from '../api/exports';

export function ExportButton({kind,params,disabled=false}:Readonly<{kind:'events'|'stats';params:URLSearchParams;disabled?:boolean}>) {
  const session=useSession();
  const controller=useRef<AbortController|null>(null);
  const [loading,setLoading]=useState(false),[error,setError]=useState(false);
  useEffect(()=>()=>controller.current?.abort(),[]);
  const exportData=async()=>{
    controller.current?.abort();
    const next=new AbortController();controller.current=next;
    setLoading(true);setError(false);
    try {
      const result=await session.read(kind==='events'?'/exports/events':'/exports/stats',params,next.signal);
      if(next.signal.aborted)return;
      if(kind==='events')downloadJSON(projectEventExport(result),'fuse-events-v2.json');
      else downloadJSON(projectStatsExport(result),'fuse-stats-v2.json');
    }catch{if(!next.signal.aborted)setError(true);}
    finally{if(!next.signal.aborted)setLoading(false);}
  };
  return <Stack gap="xs">
    <Button size="xs" variant="default" disabled={disabled} loading={loading} onClick={()=>void exportData()}>
      {kind==='events'?'Export page (safe JSON)':'Export statistics (safe JSON)'}
    </Button>
    {error&&<Alert color="yellow">Export unavailable. No file was generated.</Alert>}
  </Stack>;
}
