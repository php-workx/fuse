import { expect,it } from 'vitest';
import { projectEventExport, projectStatsExport } from './exports';
it('keeps only the v2 event metadata fields, never incidental private response data',()=>{
 const projected=projectEventExport({schema_version:2,events:[{id:1,timestamp:'2027-01-01T10:00:00Z',decision:'SAFE',structural_decision:'SAFE',source:'hook',agent:'claude',profile:'strict',analysis_status:'complete',policy_state:'primary',command:'SECRET',cwd:'/private'}]});
 expect(projected.events[0]).not.toHaveProperty('command');
 expect(projected.events[0]).not.toHaveProperty('cwd');
 expect(projected.schema_version).toBe(2);
 expect(()=>projectEventExport({schema_version:1,events:[]})).toThrow();
});
it('excludes workspace and unknown fields from aggregate exports',()=>{
 const projected=projectStatsExport({schema_version:2,report:{total:1,by_decision:{SAFE:1},by_agent:{claude:1},by_source:{hook:1},by_source_agent:{'hook/claude':1},by_analysis_status:{complete:1},by_analysis_reason:{dynamic_target:1},by_policy_state:{primary:1},approval_by_source_agent:{},analysis_by_source_agent:{'hook/claude / complete':1},by_workspace:{'/private':1}}});
 expect(projected.report.by_workspace).toBeNull();
 expect(JSON.stringify(projected)).not.toContain('/private');
});
