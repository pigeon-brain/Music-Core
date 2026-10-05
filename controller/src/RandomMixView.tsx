import {useState} from 'react';
import {Disc3,Music2,Play,Plus,Shuffle} from 'lucide-react';
import type {Api} from './playback/types';
import type {PlaybackClient} from './playback/usePlayback';
import {display,type Rule,type Track} from './types';
import {homeAlbumMix,homeTrackMix} from './homeMix';
import TitleExclusions from './TitleExclusions';
import RuleEditor from './RuleEditor';
import {defaultRule} from './types';
import {ruleError} from './ruleValidation';
import './mixPage.css';

export default function RandomMixView({api,playback,direct}:{api:Api;playback:PlaybackClient;direct:boolean}) {
  const [unit,setUnit]=useState<'track'|'album'>('track'),[trackCount,setTrackCount]=useState(30),[albumCount,setAlbumCount]=useState(3);
  const [rule,setRule]=useState<Rule|null>(null),[items,setItems]=useState<Track[]|null>(null),[busy,setBusy]=useState(false),[error,setError]=useState(''),[message,setMessage]=useState(''),[visible,setVisible]=useState(100);
  function changed(next:Rule|null){setRule(next);setItems(null);setError('');setMessage('');}
  const count=unit==='track'?trackCount:albumCount,invalid=rule?ruleError(rule):null;
  const valid=Number.isInteger(count)&&count>=1&&count<=(unit==='track'?500:12)&&!invalid;
  async function run(work:()=>Promise<void>){setBusy(true);setError('');setMessage('');try{await work();}catch(e){setError(e instanceof Error?e.message:'믹스를 만들 수 없습니다.');}finally{setBusy(false);}}
  const albumTotal=new Set(items?.map(t=>t.release_id)).size;
  return <section className="random-mix">
    <div className="mix-mode" role="group" aria-label="랜덤 믹스 단위">
      {(['track','album'] as const).map(mode=><button key={mode} aria-pressed={unit===mode} disabled={busy} onClick={()=>{setUnit(mode);setItems(null);setMessage('');}}>{mode==='track'?<Music2 size={24}/>:<Disc3 size={24}/>}<span><strong>{mode==='track'?'곡 단위':'앨범 단위'}</strong><small>{mode==='track'?'곡을 무작위로 골라 재생':'앨범을 섞고 수록곡은 순서대로'}</small></span></button>)}
    </div>
    <fieldset className="mix-editor" disabled={busy}>
      <legend>랜덤 믹스 설정</legend>
      <label>{unit==='track'?'고를 곡 수':'고를 앨범 수'}<input style={{maxWidth:150}} aria-label="랜덤 믹스 개수" type="number" min={1} max={unit==='track'?500:12} value={count} onChange={e=>{(unit==='track'?setTrackCount:setAlbumCount)(Number(e.target.value));setItems(null);}}/></label>
      <TitleExclusions rule={rule} onChange={changed}/>
      <details className="mix-advanced"><summary>다른 조건 추가</summary><label className="mix-check"><input type="checkbox" checked={!!rule} onChange={e=>changed(e.target.checked?defaultRule():null)}/>조건 사용</label>{rule&&<RuleEditor rule={rule} onChange={changed}/>}</details>
      {invalid&&<p role="alert">{invalid}</p>}
      <div className="row mix-actions"><button className="primary" disabled={!valid} onClick={()=>void run(async()=>{setItems(null);setVisible(100);setItems(unit==='track'?await homeTrackMix(api,direct,rule||undefined,count):await homeAlbumMix(api,{}, {count,rule:rule||undefined}));})}><Shuffle size={16}/>믹스 만들기</button></div>
      <p className="mix-explanation">{unit==='track'?'조건에 맞는 곡만 고릅니다. 미리 확인한 뒤 재생하세요.':'선택한 앨범마다 제외 조건을 적용합니다. 남은 수록곡은 CD·트랙 순서로 재생하며, 전부 제외된 앨범은 건너뜁니다.'}</p>
    </fieldset>
    {busy&&<p role="status">믹스 처리 중…</p>}{error&&<p role="alert" className="notice error">{error}</p>}{message&&<p role="status">{message}</p>}
    {items&&<section aria-label="랜덤 믹스 결과"><h2>{unit==='track'?`${items.length}곡`:`${albumTotal}앨범 · ${items.length}곡`}</h2>
      {(unit==='track'?items.length:albumTotal)<count&&<p role="status">요청한 {count}{unit==='track'?'곡':'앨범'}보다 적습니다. 제외 조건을 풀지 않고 가능한 음악만 골랐습니다.</p>}
      <div className="row"><button className="primary" disabled={busy||playback.busy||!items.length} onClick={()=>void run(async()=>{if(playback.state?.shuffled)await playback.act('shuffle',{shuffled:false});await playback.replace({asset_ids:items.map(t=>t.id)});setMessage('선택한 순서로 재생합니다.');})}><Play size={16}/>재생</button>
        <button disabled={busy||playback.busy||!items.length} onClick={()=>void run(async()=>{await playback.act('append',{source:{asset_ids:items.map(t=>t.id)}});setMessage('큐에 추가했습니다.');})}><Plus size={16}/>큐에 추가</button></div>
      <ol className="random-mix-results">{items.slice(0,visible).map(t=><li key={t.id}><strong>{display(t.metadata.title)}</strong><small>{display(t.metadata.artist)} · {display(t.metadata.album)}</small></li>)}</ol>
      {items.length>visible&&<button onClick={()=>setVisible(v=>v+100)}>다음 {Math.min(100,items.length-visible)}곡 보기</button>}
    </section>}
  </section>;
}
