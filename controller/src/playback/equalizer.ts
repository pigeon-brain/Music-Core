export type EqualizerState={enabled:boolean;bands:number[];frequencies:number[];min:number;max:number;supported:boolean};
export const eqDefault=():EqualizerState=>({enabled:false,bands:[0,0,0,0,0],frequencies:[60,230,910,3600,14000],min:-6,max:6,supported:typeof AudioContext!=='undefined'});
export function validateEq(value:unknown,count=5,min=-6,max=6):asserts value is {enabled:boolean;bands:number[]} {
 const v=value as EqualizerState;
 if(!v||typeof v.enabled!=='boolean'||!Array.isArray(v.bands)||v.bands.length!==count||v.bands.some(n=>typeof n!=='number'||!Number.isFinite(n)||n<min||n>max))throw Error('이퀄라이저 값을 확인하세요.');
}
type Graph={context:AudioContext;source:MediaElementAudioSourceNode;gain:GainNode;filters:BiquadFilterNode[];filtersConnected?:boolean};
const graphs=new WeakMap<HTMLAudioElement,Graph>();
/** Lazily creates five native biquads for the existing audio element; never decodes a second copy. */
export class BrowserEqualizer {
 state=eqDefault();private graph?:Graph;
 private normalization=1;
 constructor(private audio:HTMLAudioElement){
  try{const saved=JSON.parse(localStorage.getItem('music-core.equalizer')||'null');validateEq(saved);this.state={...this.state,...saved};}catch{}
  this.graph=graphs.get(audio);audio.addEventListener('play',this.resume);
  try{if(this.state.enabled||this.graph)this.apply();}catch{this.state.enabled=false;this.state.supported=false;}
 }
 private resume=()=>{if(this.graph)void this.graph.context.resume().catch(()=>{});};
 normalize(multiplier:number, immediate=false){if(!Number.isFinite(multiplier)||multiplier<=0||multiplier>4096)throw Error('Invalid gain');if(multiplier===this.normalization&&!immediate)return;this.normalization=multiplier;this.apply(immediate);}
 async set(value:{enabled:boolean;bands:number[]}){
  validateEq(value);if(!this.state.supported)throw Error('이 기기에서는 이퀄라이저를 지원하지 않습니다.');
  const old=this.state;this.state={...old,...value,bands:[...value.bands]};
  try{this.apply();if(this.graph)await this.graph.context.resume();localStorage.setItem('music-core.equalizer',JSON.stringify(value));}
  catch(e){this.state=old;this.apply();throw e;}return this.state;
 }
 private apply(immediate=false){
  if(!this.graph&&(this.state.enabled||this.normalization!==1)){
   const context=new AudioContext();let source:MediaElementAudioSourceNode;
   try{source=context.createMediaElementSource(this.audio);}catch(e){void context.close();throw e;}
   const gain=context.createGain(),filters=this.state.frequencies.map(f=>{const node=context.createBiquadFilter();node.type='peaking';node.frequency.value=f;node.Q.value=1;return node;});
   this.graph={context,source,gain,filters};graphs.set(this.audio,this.graph);
  }
  const g=this.graph;if(!g)return;
  const enabled=this.state.enabled;
  // Reserve headroom for the combined boosts; disabling EQ bypasses every filter.
  const level=this.normalization*10**(-(enabled?this.state.bands.reduce((s,n)=>s+Math.max(0,n),0):0)/20);
  if(immediate){
   g.gain.gain.cancelScheduledValues(g.context.currentTime);
   g.gain.gain.setValueAtTime(level,g.context.currentTime);
  }else g.gain.gain.setTargetAtTime(level,g.context.currentTime,.02);
  if(enabled)g.filters.forEach((f,i)=>f.gain.setTargetAtTime(this.state.bands[i],g.context.currentTime,.02));
  // Gain and band changes keep the existing signal path connected.
  if(g.filtersConnected===enabled)return;
  g.source.disconnect();g.gain.disconnect();for(const f of g.filters)f.disconnect();
  g.source.connect(g.gain);let tail:AudioNode=g.gain;
  if(enabled)for(const filter of g.filters){tail.connect(filter);tail=filter;}
  tail.connect(g.context.destination);
  g.filtersConnected=enabled;
 }
 dispose(){this.audio.removeEventListener('play',this.resume);if(this.graph)void this.graph.context.suspend().catch(()=>{});}
}
