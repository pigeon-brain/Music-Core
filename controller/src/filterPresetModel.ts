import type {Rule} from './types';
import {ruleError} from './ruleValidation';

export type FilterSummary={id:string;name:string;version:number};
export type FilterPreset=FilterSummary&{rule:Rule};
export type FilterPage={items:FilterSummary[];total:number;offset:number};
export type FilterOperation={id:string;method:'PUT'|'DELETE';payload:string};
export type ApplyMode='replace'|'all'|'any';

/** Presets are copied documents. There are no live references or rule dependencies. */
export function applyFilter(current:Rule,saved:Rule,mode:ApplyMode):Rule {
  const next:Rule=structuredClone(mode==='replace'?saved:{kind:mode,children:[current,saved]});
  const error=ruleError(next);if(error)throw new Error(error);
  return next;
}

/** Serialize once: response-loss retries must keep both the operation ID and body. */
export function filterOperation(id:string,userId:string,operationId:string,version:number,save?:{name:string;rule:Rule}):FilterOperation {
  if(save){const error=ruleError(save.rule);if(error)throw new Error(error);if(!save.name.trim())throw new Error('필터 이름을 입력하세요.');}
  return {id,method:save?'PUT':'DELETE',payload:JSON.stringify({user_id:userId,operation_id:operationId,expected_version:version,
    ...(save?{name:save.name.trim(),rule:save.rule}:{})})};
}
