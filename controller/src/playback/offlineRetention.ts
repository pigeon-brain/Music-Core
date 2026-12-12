import type {PlayerStore} from '../api/playerStore';

// Call while holding the account's offline write lock. Playback can load a
// published snapshot during a download, so deletion also waits for queue pins.
export async function reclaimRetiredMedia(store:PlayerStore,pins:()=>Promise<string[]>,remove:(ids:string[])=>Promise<string[]>){
  if(!globalThis.navigator?.locks)return;
  await store.offlineLock('playback',async()=>{
    try {
      const candidates=await store.reclaimableMedia(pins);
      if(!candidates.length)return;
      for(let offset=0;offset<candidates.length;offset+=512){
        const batch=candidates.slice(offset,offset+512);
        const acknowledged=new Set(await remove(batch));
        const removed=batch.filter(id=>acknowledged.has(id));
        if(removed.length)await store.completeMediaReclaim(removed);
      }
      await store.set('offline-reclaim-error',null);
    } catch {
      await store.set('offline-reclaim-error',true).catch(()=>{});
    }
    window.dispatchEvent(new Event('music-core-offline-changed'));
  }).catch(()=>{});
}
