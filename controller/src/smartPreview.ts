import type {Rule} from './types';
export const validSmartLimit=(limit:number)=>Number.isInteger(limit)&&limit>=1&&limit<=5000;
export function smartPreviewQuery(rule:Rule|null,sort:string,limit:number,offset:number,pageSize:number){
  if(!validSmartLimit(limit))throw Error('최대 곡 수는 1~5,000 사이의 정수로 입력하세요.');
  return {query:'',rule,sort_by:sort,descending:sort==='total_play_count',include_unavailable:false,
    offset,limit:Math.max(1,Math.min(pageSize,limit-offset))};
}
const condition=(field:string,op:string,value?:number|boolean):Rule=>({kind:'condition',field,op,...(value===undefined?{}:{value})});
export const smartStarters:{name:string;description:string;rule:Rule}[]=[
 {name:'최근 추가한 미청취 곡',description:'최근 30일에 추가했고 아직 재생하지 않은 곡',rule:{kind:'all',children:[condition('added_at','newer_than_days',30),condition('total_play_count','eq',0)]}},
 {name:'오래 듣지 않은 좋아요',description:'좋아요 중 90일 동안 듣지 않았거나 재생 기록이 없는 곡',rule:{kind:'all',children:[condition('favorite','eq',true),{kind:'any',children:[condition('total_last_played','older_than_days',90),condition('total_last_played','missing')]}]}},
 {name:'별점 높은 곡',description:'별점 4점 이상인 곡',rule:condition('rating','gte',4)},
];
