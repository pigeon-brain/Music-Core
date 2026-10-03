// One observer per document; every visible cover has the same preload margin.
import {playerVisible,observePlayerVisibility} from './playback/visibility';
const listeners=new Map<Element,{change:(visible:boolean)=>void;intersecting:boolean}>();
let observer:IntersectionObserver|undefined;
let stopVisibility:(()=>void)|undefined;
export function observeArtwork(element:Element,change:(visible:boolean)=>void){
  observer??=new IntersectionObserver(entries=>{for(const entry of entries){const item=listeners.get(entry.target);if(item){item.intersecting=entry.isIntersecting;item.change(item.intersecting&&playerVisible());}}},{rootMargin:'150px'});
  stopVisibility??=observePlayerVisibility(()=>{for(const item of listeners.values())item.change(item.intersecting&&playerVisible());});
  listeners.set(element,{change,intersecting:false});observer.observe(element);
  return ()=>{observer?.unobserve(element);listeners.delete(element);if(!listeners.size){observer?.disconnect();observer=undefined;stopVisibility?.();stopVisibility=undefined;}};
}
