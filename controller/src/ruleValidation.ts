import type {Rule} from './types';

const fields:Record<string,string>={title:'text',artist:'text',album:'text',album_artist:'text',genre:'text',composer:'text',label:'text',codec:'text',
  year:'number',duration:'number',sample_rate:'number',bit_depth:'number',bpm:'number',rating:'number',play_count:'number',navidrome_play_count:'number',
  total_play_count:'number',imported_play_count:'number',musicbee_play_count:'number',total_last_played:'date',imported_last_played:'date',musicbee_last_played:'date',
  favorite:'boolean',added_at:'date',last_played:'date',navidrome_last_played:'date'};
export const kindOf=(field:string)=>/^user\.[\p{L}\p{N}_-]{1,64}$/u.test(field)?'text':fields[field];
export const operators:Record<string,string[]>={text:['contains','not_contains','eq','ne','exists','missing'],number:['gte','lte','eq','ne','gt','lt','exists','missing'],
  boolean:['eq','ne','exists','missing'],date:['newer_than_days','older_than_days','exists','missing']};

/** Local editing feedback, not catalog evaluation. Core validates again on commit. */
export function ruleError(rule:Rule):string {
  let count=0;
  function visit(value:Rule,depth:number):string {
    if(depth>8 || ++count>100)return '규칙은 최대 8단계·100개 노드까지 저장할 수 있습니다.';
    if(!value || typeof value!=='object')return '규칙을 입력하세요.';
    if(Object.keys(value).some(k=>!['kind','children','field','op','value'].includes(k)))return '지원하지 않는 규칙 항목이 있습니다.';
    if(value.kind==='condition') {
      const type=kindOf(value.field??'');
      if(!type || !operators[type].includes(value.op??'') || (value.children?.length??0)>0)return '조건 필드와 연산자를 확인하세요.';
      if(['exists','missing'].includes(value.op??''))return '';
      if(type==='number'||type==='date')return typeof value.value==='number' && Number.isFinite(value.value) && (type!=='date'||value.value>=0)?'':'숫자를 확인하세요. 기간은 0 이상이어야 합니다.';
      if(type==='boolean')return typeof value.value==='boolean'?'':'참/거짓 값을 선택하세요.';
      return typeof value.value==='string' && [...value.value].length<=500?'':'조건 값은 500자 이하의 문자열이어야 합니다.';
    }
    if(!['all','any','not'].includes(value.kind) || !Array.isArray(value.children) || !value.children.length || (value.kind==='not'&&value.children.length!==1))return '그룹에는 조건이 필요하며 NOT에는 하나만 넣을 수 있습니다.';
    if(value.field!=null||value.op!=null||value.value!=null)return '그룹에는 조건 값을 직접 넣을 수 없습니다.';
    for(const child of value.children) {const error=visit(child,depth+1);if(error)return error;}
    return '';
  }
  return visit(rule,0);
}
