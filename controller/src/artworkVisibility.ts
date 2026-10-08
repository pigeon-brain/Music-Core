// Share observers; a clipped horizontal strip needs its own prefetch root.
import {playerVisible,observePlayerVisibility} from './playback/visibility';
type Item={change:(near:boolean,onScreen:boolean)=>void;near:boolean;onScreen:boolean;strip?:Strip};
type Strip={element:Element;near:boolean;items:Set<Element>;observer:IntersectionObserver};
const listeners=new Map<Element,Item>();
const strips=new Map<Element,Strip>();
let observer:IntersectionObserver|undefined;
let screenObserver:IntersectionObserver|undefined;
let stopVisibility:(()=>void)|undefined;
function notify(item:Item){
  const enabled=playerVisible(),near=item.near&&(!item.strip||item.strip.near);
  item.change(enabled&&(near||item.onScreen),enabled&&item.onScreen);
}
export function observeArtwork(element:Element,change:Item['change']){
  const margin=Math.max(600,Math.min(1600,window.innerHeight));
  observer??=new IntersectionObserver(entries=>{for(const entry of entries){
    const strip=strips.get(entry.target);
    if(strip){strip.near=entry.isIntersecting;for(const cover of strip.items){const item=listeners.get(cover);if(item)notify(item);}}
    else{const item=listeners.get(entry.target);if(item){item.near=entry.isIntersecting;notify(item);}}
  }},{rootMargin:`${margin}px 0px`});
  screenObserver??=new IntersectionObserver(entries=>{for(const entry of entries){const item=listeners.get(entry.target);if(item){item.onScreen=entry.isIntersecting;notify(item);}}});
  stopVisibility??=observePlayerVisibility(()=>{for(const item of listeners.values())notify(item);});
  const row=element.closest('.home-taste-albums, .recent-albums .album-grid');
  let strip=row?strips.get(row):undefined;
  if(row&&!strip){
    // A viewport root margin cannot cross the strip's overflow clip. Prefetch
    // one strip width on each side, gated by the row's vertical visibility.
    const inline=new IntersectionObserver(entries=>{for(const entry of entries){const item=listeners.get(entry.target);if(item){item.near=entry.isIntersecting;notify(item);}}},{root:row,rootMargin:`0px ${Math.max(320,row.clientWidth)}px`});
    strip={element:row,near:false,items:new Set(),observer:inline};strips.set(row,strip);observer.observe(row);
  }
  listeners.set(element,{change,near:false,onScreen:false,strip});
  if(strip){strip.items.add(element);strip.observer.observe(element);}else observer.observe(element);
  screenObserver.observe(element);
  return()=>{
    if(strip){strip.observer.unobserve(element);strip.items.delete(element);if(!strip.items.size){strip.observer.disconnect();observer?.unobserve(strip.element);strips.delete(strip.element);}}
    else observer?.unobserve(element);
    screenObserver?.unobserve(element);listeners.delete(element);
    if(!listeners.size){observer?.disconnect();observer=undefined;screenObserver?.disconnect();screenObserver=undefined;stopVisibility?.();stopVisibility=undefined;}
  };
}
