import {defaultRule,type Rule,type Track} from './types';
import {ruleError} from './ruleValidation';

export type Draft={name:string;entries:string[];kind?:'STATIC'|'SMART';rule?:Rule;sort_by?:string;limit?:number};
export type Definition=Draft & {version:number;kind:'STATIC'|'SMART'};
export type Document={plan_id:string;id:string;version:number;draft:Draft;base:Definition;status:string;error?:string;items:Track[];server?:Definition|null};
export const sortOptions:Record<string,string>={title:'곡 이름',artist:'아티스트',album:'앨범',year:'발매 연도',added_at:'등록한 날',play_count:'Core 재생 횟수',total_play_count:'전체 재생 횟수'};
export const documentDraft=(value:Draft):Draft=>value.kind==='SMART'?{name:value.name,kind:'SMART',entries:[],rule:value.rule,sort_by:value.sort_by,limit:value.limit}:{name:value.name,entries:value.entries};
export const newDraft=(kind:'STATIC'|'SMART'):Draft=>kind==='SMART'?{name:'',kind:'SMART',entries:[],rule:defaultRule(),sort_by:'title',limit:500}:{name:'',entries:[]};
export function draftError(draft:Draft):string {
  if(!draft.name.trim()||[...draft.name.trim()].length>200)return '목록 이름을 1~200자로 입력하세요.';
  if(draft.kind==='SMART') {
    if(draft.entries.length)return '스마트 목록에는 고정 곡 순서를 넣을 수 없습니다.';
    if(!Number.isInteger(draft.limit)||draft.limit!<1||draft.limit!>5000)return '최대 곡 수를 1~5,000 사이의 정수로 입력하세요.';
    if(!Object.hasOwn(sortOptions,draft.sort_by??''))return '정렬 방법을 선택하세요.';
    return ruleError(draft.rule!);
  }
  return draft.entries.length>5000?'일반 목록은 최대 5,000곡까지 저장할 수 있습니다.':'';
}
