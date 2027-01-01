import {describe,expect,it} from 'vitest';
import {decodePendingReview,isReviewExpired} from './approvals';
const end='2027-01-01T12:05:00Z';
const handle='A'.repeat(43),revision='B'.repeat(42)+'A';
describe('signed display validation',()=>{
  it('fails closed at expiry or when either clock value is invalid',()=>{
    const deadline=Date.parse(end);
    expect(isReviewExpired(deadline-1,end)).toBe(false);
    expect(isReviewExpired(deadline,end)).toBe(true);
    expect(isReviewExpired(deadline+1,end)).toBe(true);
    expect(isReviewExpired(Number.NaN,end)).toBe(true);
    expect(isReviewExpired(deadline,'not-a-timestamp')).toBe(true);
  });
  it('rejects unknown scopes, duplicate scopes and a mismatched handle',()=>{
    const review={summary:{handle},command:'inert fixture',reason:'local review',cwd:'/tmp',workspace:'',complete:true,revision,scopes:['once','session']};
    expect(decodePendingReview(review,handle).scopes).toEqual(['once','session']);
    expect(()=>decodePendingReview({...review,scopes:['once','global']},handle)).toThrow();
    expect(()=>decodePendingReview({...review,scopes:['once','once']},handle)).toThrow();
    expect(()=>decodePendingReview(review,revision)).toThrow();
  });
});
