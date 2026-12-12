import {observePlayerVisibility,playerVisible} from './playback/visibility';

export function startDirectConnectionMonitor(probe:(signal:AbortSignal,manual:boolean)=>Promise<void>){
  const controller=new AbortController();
  const {signal}=controller;
  let active:{manual:boolean;task:Promise<void>}|undefined;
  const check=(manual=false):Promise<void>=>{
    if(signal.aborted)return Promise.resolve();
    if(active){
      if(manual&&!active.manual)return active.task.catch(()=>{}).then(()=>check(true));
      return active.task;
    }
    const task=Promise.resolve().then(()=>probe(signal,manual)).finally(()=>{active=undefined;});
    active={manual,task};
    return task;
  };
  const tick=()=>{if(playerVisible())void check().catch(()=>{});};
  const unobserve=observePlayerVisibility(tick);
  const interval=setInterval(tick,60_000);
  window.addEventListener('online',tick);
  window.addEventListener('offline',tick);
  return {check,stop(){
    controller.abort();
    clearInterval(interval);
    unobserve();
    window.removeEventListener('online',tick);
    window.removeEventListener('offline',tick);
  }};
}
