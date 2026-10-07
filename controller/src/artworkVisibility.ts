// Share observers, but distinguish covers on screen from the prefetch area.
import {playerVisible,observePlayerVisibility} from './playback/visibility';
const listeners=new Map<Element,{change:(near:boolean,onScreen:boolean)=>void;near:boolean;onScreen:boolean}>();
let observer:IntersectionObserver|undefined;
let screenObserver:IntersectionObserver|undefined;
let stopVisibility:(()=>void)|undefined;
function notify(item:{change:(near:boolean,onScreen:boolean)=>void;near:boolean;onScreen:boolean}){
  const enabled=playerVisible();item.change(enabled&&(item.near||item.onScreen),enabled&&item.onScreen);
}
export function observeArtwork(element:Element,change:(near:boolean,onScreen:boolean)=>void){
  // Prepare roughly one viewport ahead in either scroll direction.
  const margin=Math.max(600,Math.min(1600,window.innerHeight));
  observer??=new IntersectionObserver(entries=>{for(const entry of entries){const item=listeners.get(entry.target);if(item){item.near=entry.isIntersecting;notify(item);}}},{rootMargin:`${margin}px 0px`});
  screenObserver??=new IntersectionObserver(entries=>{for(const entry of entries){const item=listeners.get(entry.target);if(item){item.onScreen=entry.isIntersecting;notify(item);}}});
  stopVisibility??=observePlayerVisibility(()=>{for(const item of listeners.values())notify(item);});
  listeners.set(element,{change,near:false,onScreen:false});observer.observe(element);screenObserver.observe(element);
  return ()=>{observer?.unobserve(element);screenObserver?.unobserve(element);listeners.delete(element);if(!listeners.size){observer?.disconnect();observer=undefined;screenObserver?.disconnect();screenObserver=undefined;stopVisibility?.();stopVisibility=undefined;}};
}
