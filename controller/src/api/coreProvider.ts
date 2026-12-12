import {createCoreApi,type CoreApiOptions} from './client';
import type {CatalogPage,MusicProvider} from './musicProvider';
import {CoreContinuity} from '../playback/coreContinuity';
/** Core extensions are one provider, not the required runtime of the player. */
export class CoreProvider implements MusicProvider {
  readonly kind='core';
  readonly capabilities={sharedQueue:true,advancedLists:true,offline:true,transcoding:true,localFiles:false,catalog_selection_storage:false};
  readonly api;
  constructor(readonly id:string,options:CoreApiOptions={}) {
    const remote=createCoreApi({...options,displayQueueMetadata:true});
    this.api=typeof window!=='undefined'&&window.MusicCoreHost?new CoreContinuity(remote,id,options.token?.()||'').api:remote;
  }
  tracks(query:Record<string,any>,signal?:AbortSignal){return this.api<CatalogPage>('/catalog/query','POST',query,{signal});}
  albums(query:URLSearchParams,signal?:AbortSignal){return this.api<{total:number;items:import('../AlbumBrowser').Album[]}>('/browse/albums?'+query,'GET',undefined,{signal});}
  stream(id:string,_download=false){return `/api/assets/${encodeURIComponent(id)}/stream`;}
  async negotiate(){const status=await this.api<{capabilities:Record<string,boolean>}>('/status');Object.assign(this.capabilities,{sharedQueue:!!status.capabilities.playback_sessions,advancedLists:!!status.capabilities.nested_rules,offline:!!status.capabilities.offline_manifest,catalog_selection_storage:status.capabilities.catalog_selection_storage===true});return this.capabilities;}
}
