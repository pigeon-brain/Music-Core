declare global {interface Window {MusicCoreBackground?:boolean}}
if(typeof window!=='undefined')window.addEventListener('music-core-host-visibility',event=>{
  window.MusicCoreBackground=!(event as CustomEvent<boolean>).detail;
  window.dispatchEvent(new Event('music-core-visibility'));
});
export function playerVisible(){return !document.hidden&&!window.MusicCoreBackground;}
export function observePlayerVisibility(listener:()=>void){
  document.addEventListener('visibilitychange',listener);
  window.addEventListener('music-core-visibility',listener);
  return ()=>{document.removeEventListener('visibilitychange',listener);window.removeEventListener('music-core-visibility',listener);};
}
