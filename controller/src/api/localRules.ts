import type {Rule,Track} from '../types';
import {ruleError} from '../ruleValidation';
import {casefoldRanges,casefoldExceptions,unassignedRanges} from './ruleUnicodeData';
type Truth=boolean|null;

function rangeFor(cp:number,ranges:readonly (readonly number[])[]):readonly number[]|undefined {
  let lo=0,hi=ranges.length-1;
  while(lo<=hi){const mid=(lo+hi)>>>1,row=ranges[mid];if(cp<row[0])hi=mid-1;else if(cp>row[1])lo=mid+1;else return row;}
}
/** Core Python 3.13 uses Unicode 15.1 NFKC followed by full, non-Turkic
 * casefold. Browser lowercasing and newer compatibility characters differ. */
export function normalizeRuleText(value:string):string {
  let normalized='',segment='';
  for(const char of value){
    if(rangeFor(char.codePointAt(0)!,unassignedRanges)){normalized+=segment.normalize('NFKC')+char;segment='';}
    else segment+=char;
  }
  normalized+=segment.normalize('NFKC');
  let folded='';
  for(const char of normalized){
    const cp=char.codePointAt(0)!,exception=casefoldExceptions[cp];
    if(exception!==undefined){folded+=exception;continue;}
    const row=rangeFor(cp,casefoldRanges);
    folded+=row&&(cp-row[0])%row[2]===0?String.fromCodePoint(cp+row[3]):char;
  }
  return folded;
}
function scalarText(value:unknown):string {
  if(value===null||value===undefined)return 'None';
  if(value===true)return 'True';if(value===false)return 'False';
  return String(value);
}
const fold=(value:unknown)=>normalizeRuleText(scalarText(value));
const numeric=(value:unknown):value is number|boolean=>typeof value==='number'||typeof value==='boolean';
const equal=(left:unknown,right:unknown)=>numeric(left)&&numeric(right)?Number(left)===Number(right):left===right;

function calendarDay(year:number,month:number,day:number):number {
  if(year<1||year>9999||month<1||month>12||day<1||day>31)throw Error('날짜 값이 올바르지 않습니다.');
  const date=new Date(0);date.setUTCFullYear(year,month-1,day);date.setUTCHours(0,0,0,0);
  if(date.getUTCFullYear()!==year||date.getUTCMonth()!==month-1||date.getUTCDate()!==day)throw Error('날짜 값이 올바르지 않습니다.');
  return date.getTime();
}
function clock(value:string,offset=false):{seconds:number;micros:number} {
  // Python ISO parsing accepts basic/extended times and decimal fractions on
  // hours or minutes as fractional SECONDS, not decimal hours or minutes.
  const m=/^(\d{2})(?:(:?)(\d{2})(?:\2(\d{2}))?)?(?:[.,](\d+))?$/.exec(value);
  if(!m)throw Error('날짜 값이 올바르지 않습니다.');
  const hour=Number(m[1]),minute=Number(m[3]||0),second=Number(m[4]||0);
  if(!offset&&(hour>23||minute>59||second>59))throw Error('날짜 값이 올바르지 않습니다.');
  return {seconds:hour*3600+minute*60+second,micros:Number((m[5]||'').slice(0,6).padEnd(6,'0'))};
}
/** datetime.fromisoformat calendar/week dates, basic/extended times, UTC for
 * naive values, and microseconds. Invalid metadata fails rather than matches
 * under NOT. Date.parse would silently repair days and use the local timezone. */
function isoMicros(raw:unknown):bigint {
  if(typeof raw==='object')throw Error('날짜 값이 올바르지 않습니다.');
  const text=scalarText(raw);
  let m=/^(\d{4})-(\d{2})-(\d{2})/.exec(text)||/^(\d{4})(\d{2})(\d{2})/.exec(text);
  let base:number,end:number;
  if(m){base=calendarDay(Number(m[1]),Number(m[2]),Number(m[3]));end=m[0].length;}
  else{
    m=/^(\d{4})-W(\d{2})(?:-([1-7]))?/.exec(text)||/^(\d{4})W(\d{2})([1-7])?/.exec(text);
    if(!m)throw Error('날짜 값이 올바르지 않습니다.');
    const year=Number(m[1]),week=Number(m[2]),day=Number(m[3]||1);
    if(week<1||week>53)throw Error('날짜 값이 올바르지 않습니다.');
    const jan4=calendarDay(year,1,4),weekday=(new Date(jan4).getUTCDay()+6)%7;
    const monday=jan4-weekday*86400000+(week-1)*7*86400000;
    if(new Date(monday+3*86400000).getUTCFullYear()!==year)throw Error('날짜 값이 올바르지 않습니다.');
    base=monday+(day-1)*86400000;end=m[0].length;
  }
  if(text.length===end)return BigInt(base)*1000n;
  // Python permits any single Unicode code point as the date/time separator.
  const separator=text.codePointAt(end)!;
  const time=text.slice(end+(separator>0xffff?2:1));
  let body=time,zone:{seconds:number;micros:number}|undefined,sign=1;
  if(time.endsWith('Z'))body=time.slice(0,-1);
  else{
    const split=time.search(/[+-]/);
    if(split>=0){body=time.slice(0,split);sign=time[split]==='-'?-1:1;zone=clock(time.slice(split+1),true);}
  }
  const local=clock(body);
  // CPython treats an offset with zero h/m/s as UTC, ignoring its fraction.
  let offset=zone&&zone.seconds!==0?zone.seconds*1000000+zone.micros:0;
  if(Math.abs(offset)>=86400000000)throw Error('날짜 값이 올바르지 않습니다.');
  offset*=sign;
  return BigInt(base)*1000n+BigInt(local.seconds*1000000+local.micros)-BigInt(offset);
}

/** Same tri-valued rule contract as core/rules.py. Only TRUE selects a row;
 * UNKNOWN survives NOT/AND/OR and is converted to false at the outer boundary. */
export function rulePredicate(rule?:Rule|null,now=Date.now()):(track:Track)=>boolean {
  if(!rule)return ()=>true;
  const error=ruleError(rule);if(error)throw Error(error);
  function matches(r:Rule,t:Track):Truth {
    if(r.kind!=='condition'){
      // Core evaluates every child, including metadata errors in later nodes.
      const values=r.children!.map(c=>matches(c,t));
      if(r.kind==='not')return values[0]===null?null:!values[0];
      if(r.kind==='all')return values.includes(false)?false:values.includes(null)?null:true;
      return values.includes(true)?true:values.includes(null)?null:false;
    }
    const value=r.field!.startsWith('user.')?t.user_tags?.[r.field!.slice(5)]:t.metadata[r.field!];
    const absent=value===undefined||value===null||value===''||(Array.isArray(value)&&value.length===0);
    if(r.op==='exists')return !absent;if(r.op==='missing')return absent;if(absent)return null;
    if(r.op==='newer_than_days'||r.op==='older_than_days'){
      const age=Number(BigInt(Math.round(now*1000))-isoMicros(value))/1000000/86400;
      return r.op==='older_than_days'?age>Number(r.value):age<Number(r.value);
    }
    const values=Array.isArray(value)?value:[value];
    const compare=(v:unknown)=>{
      switch(r.op){
        case 'eq':case 'ne':return typeof r.value==='string'?fold(v)===fold(r.value):equal(v,r.value);
        case 'contains':case 'not_contains':return fold(v).includes(fold(r.value));
        case 'gt':case 'gte':case 'lt':case 'lte':{
          if(!numeric(v))throw Error('숫자 조건의 곡 값이 올바르지 않습니다.');
          const left=Number(v),right=Number(r.value);
          return r.op==='gt'?left>right:r.op==='gte'?left>=right:r.op==='lt'?left<right:left<=right;
        }
        default:return false;
      }
    };
    const matched=values.some(compare);
    return r.op==='ne'||r.op==='not_contains'?!matched:matched;
  }
  return t=>matches(rule,t)===true;
}
