import type {OfflinePlan, SavedMediaInfo} from './playerStore';
import {rollingPlanId} from './rollingCache';
import {CoreApiError} from './client';

export type MediaBinding=[asset:string,key:string];
type Reason='published_plan'|'partial_download'|'current_queue'|'saved_queue'|'shared_plans';
type Reference={kind:Exclude<Reason,'shared_plans'>;bindings:MediaBinding[];plan?:OfflinePlan};
const fileLimit=100;
const ownerLimit=50;
export type RetentionFileProbe=(key:string,file:SavedMediaInfo)=>Promise<boolean>;

export function retentionQuery(body:Record<string,unknown>){
  const {asset_id:asset,plan_id:plan}=body;
  if(typeof asset!=='string'||!asset||asset.length>4096||plan!==undefined&&(typeof plan!=='string'||!plan||plan.length>4096))
    throw new CoreApiError('보관 이유를 확인할 곡을 선택하세요.',422);
  return {asset,plan};
}

export async function trackRetention(asset:string,planId:string|undefined,files:SavedMediaInfo[],references:Reference[],sourceReference:boolean,probe?:RetentionFileProbe){
  const keys=new Set<string>();
  if(planId!==undefined&&!references.some(entry=>entry.plan?.id===planId))
    throw new CoreApiError('보관 목록을 찾을 수 없습니다.',404);
  for(const ref of references){
    if(planId!==undefined&&ref.plan?.id!==planId)continue;
    for(const [id,key] of ref.bindings)if(id===asset)keys.add(key);
  }
  if(planId===undefined)for(const file of files)if((file.assetId??file.id)===asset)keys.add(file.id);
  if(!keys.size)throw new CoreApiError('저장된 곡을 찾을 수 없습니다.',404);

  const selected=new Set([...keys].slice(0,fileLimit));
  const evidence=new Map([...selected].map(key=>[key,{owners:new Map<string,OfflinePlan>(),reasons:new Set<Reason>()}]));
  for(const {kind,bindings,plan} of references)for(const [,key] of bindings){
    const state=evidence.get(key);
    if(!state)continue;
    state.reasons.add(kind);
    if(plan)state.owners.set(plan.id,plan);
  }
  const indexed=new Map(files.map(file=>[file.id,file]));
  let truncated=keys.size>fileLimit;
  const result=[];
  for(const [key,{owners,reasons}] of evidence){
    const file=indexed.get(key);
    const available=!!file&&(sourceReference||!probe||await probe(key,file));
    if(owners.size>1)reasons.add('shared_plans');
    if(owners.size>ownerLimit)truncated=true;
    result.push({stored_bytes:available?(file?.bytes??0):0,
      state:available?(sourceReference?'source_reference':'complete'):'missing',
      owners:[...owners.values()].slice(0,ownerLimit).map(plan=>({plan_id:plan.id,name:plan.name,
        mode:plan.id===rollingPlanId?'rolling':plan.autoRefresh?'automatic':'manual'})),reasons:[...reasons]});
  }
  return {asset_id:asset,truncated,files:result};
}
