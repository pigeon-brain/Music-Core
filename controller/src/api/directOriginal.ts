import type {Track} from '../types';
import type {OfflinePlan,SavedMediaInfo} from './playerStore';

export type DirectMediaRef={key:string|null;required?:true};
export function directMediaRef(track:{metadata:Record<string,unknown>}):DirectMediaRef|undefined{
  return track.metadata.direct_media as DirectMediaRef|undefined;
}
export function withDirectMedia(track:Track,ref:DirectMediaRef):Track{
  return {...track,metadata:{...track.metadata,direct_media:ref}};
}

type OriginalHint={bytes?:number;tag?:string};
export function originalHint(track:Track):OriginalHint{
  const size=Number(track.metadata.size_bytes);
  const tag=track.metadata.source_media_tag;
  return {
    bytes:Number.isSafeInteger(size)&&size>0?size:undefined,
    tag:typeof tag==='string'&&tag.length>0&&tag.length<=256?tag:undefined,
  };
}
const matches=(file:SavedMediaInfo,hint:OriginalHint)=>
  (hint.bytes===undefined||file.bytes===hint.bytes)&&(hint.tag===undefined||file.sourceTag===hint.tag);

export function directMediaCatalog(files:SavedMediaInfo[],plans:OfflinePlan[],previous?:OfflinePlan){
  const indexed=new Map(files.map(file=>[file.id,file]));
  const byAsset=new Map<string,SavedMediaInfo[]>();
  for(const plan of [previous,...[...plans].sort((a,b)=>b.updated-a.updated)]){
    for(const key of plan?.trackIds??[]){
      const file=indexed.get(key);
      if(!file)continue;
      const id=file.assetId??file.id;
      const revisions=byAsset.get(id)??[];
      if(!revisions.includes(file))revisions.push(file);
      byAsset.set(id,revisions);
    }
  }
  return {
    find(id:string,hint:OriginalHint){
      const legacy=indexed.get(id);
      return byAsset.get(id)?.find(file=>matches(file,hint))??(legacy&&(legacy.assetId??id)===id&&matches(legacy,hint)?legacy:undefined);
    },
    legacy(id:string){return indexed.get(id);},
  };
}

export async function originalKey(id:string,hint:OriginalHint,redownloadId?:string){
  if(!redownloadId&&hint.bytes===undefined&&hint.tag===undefined&&!id.startsWith('direct-original:'))return id;
  const parts=[id,hint.bytes,hint.tag];
  if(redownloadId)parts.push(redownloadId);
  const digest=await crypto.subtle.digest('SHA-256',new TextEncoder().encode(JSON.stringify(parts)));
  return 'direct-original:'+Array.from(new Uint8Array(digest),byte=>byte.toString(16).padStart(2,'0')).join('');
}
