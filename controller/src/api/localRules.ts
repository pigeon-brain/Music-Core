import type {Rule,Track} from '../types';
import {ruleError} from '../ruleValidation';
const fold=(value:unknown)=>String(value).normalize('NFKC').toLocaleLowerCase();
/** The same rule document is used in Core and the independent player. Missing
 * values never satisfy a comparison, including negated comparisons. */
export function rulePredicate(rule?:Rule|null,now=Date.now()):(track:Track)=>boolean {
  if(!rule)return ()=>true;
  const error=ruleError(rule);if(error)throw Error(error);
  function matches(r:Rule,t:Track):boolean {
    if(r.kind==='all')return r.children!.every(c=>matches(c,t));
    if(r.kind==='any')return r.children!.some(c=>matches(c,t));
    if(r.kind==='not')return !matches(r.children![0],t);
    const value=r.field!.startsWith('user.')?t.user_tags[r.field!.slice(5)]:t.metadata[r.field!];
    const values=Array.isArray(value)?value:[value];
    const exists=values.some(v=>v!==undefined&&v!==null&&v!=='');
    if(r.op==='exists')return exists;if(r.op==='missing')return !exists;if(!exists)return false;
    const compare=(v:unknown)=>{
      switch(r.op){
        case 'eq':return typeof r.value==='string'?fold(v)===fold(r.value):v===r.value;
        case 'ne':return typeof r.value==='string'?fold(v)!==fold(r.value):v!==r.value;
        case 'contains':return fold(v).includes(fold(r.value));
        case 'not_contains':return !fold(v).includes(fold(r.value));
        case 'gt':return Number(v)>Number(r.value);case 'gte':return Number(v)>=Number(r.value);
        case 'lt':return Number(v)<Number(r.value);case 'lte':return Number(v)<=Number(r.value);
        case 'newer_than_days':return Number.isFinite(Date.parse(String(v)))&&Date.parse(String(v))>=now-Number(r.value)*86400000;
        case 'older_than_days':return Number.isFinite(Date.parse(String(v)))&&Date.parse(String(v))<now-Number(r.value)*86400000;
        default:return false;
      }
    };
    return ['ne','not_contains'].includes(r.op!)?values.every(compare):values.some(compare);
  }
  return t=>matches(rule,t);
}
