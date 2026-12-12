import CountInput from './CountInput';
import {useEffect,useState} from 'react';
import {Plus,Radio,Shuffle,X} from 'lucide-react';
import RuleEditor from './RuleEditor';
import TitleExclusions from './TitleExclusions';
import {ruleError} from './ruleValidation';
import FilterPresets from './FilterPresets';
import {defaultRule,display} from './types';
import type {Playlist,Rule,Track} from './types';
import type {Api} from './playback/types';
import type {PlaybackClient} from './playback/usePlayback';
import {eventId} from './listening';
import AnalysisStatus from './AnalysisStatus';
import RecommendationEvidence from './RecommendationEvidence';
import RecommendationHistory from './RecommendationHistory';

type Source={name:string;kind:'library'|'playlist'|'sonic';weight:number;playlist_id?:string;seed_asset_id?:string;fallback?:'metadata';rule?:Rule|null};
type Recipe={sources:Source[];count:number;artist_gap:number;album_gap:number;exclude_recent:number;rule?:Rule|null};
type Saved={id:string;name:string;version:number;recipe:Recipe};
type Preview={items:{track:Track;reason:string;method:string;similarity:number|null}[];selected:number;requested:number;shortfall:number;
  sources:{name:string;requested:number;selected:number;candidates:number}[];warnings:string[]};
export type RadioSeed={id:string;title:string};
const base=():Recipe=>({sources:[{name:'라이브러리',kind:'library',weight:100}],count:30,artist_gap:2,album_gap:3,exclude_recent:30});

function SeedPicker({api,value,onChange}:{api:Api;value?:string;onChange:(id:string,title:string)=>void}){
  const [query,setQuery]=useState(''),[tracks,setTracks]=useState<Track[]>([]),[title,setTitle]=useState(''),[error,setError]=useState('');
  useEffect(()=>{let active=true;setTitle('');if(value)void api<{items:Track[]}>('/catalog/query','POST',{asset_ids:[value],limit:1})
    .then(r=>{if(active)setTitle(r.items[0]?display(r.items[0].metadata.title):'기준 곡 연결을 확인하세요.');}).catch(e=>{if(active)setError(e.message);});return()=>{active=false;};},[api,value]);
  useEffect(()=>{let active=true;const timer=setTimeout(()=>{if(query.trim().length<2){setTracks([]);return;}
    void api<{items:Track[]}>('/catalog/query','POST',{query:query.trim(),limit:8,include_unavailable:false})
      .then(r=>{if(active){setTracks(r.items);setError('');}}).catch(e=>{if(active)setError(e.message);});},300);
    return()=>{active=false;clearTimeout(timer);};},[query,api]);
  return <div className="mix-seed"><label>기준 곡 검색<input value={query} placeholder="곡·아티스트 이름 2자 이상" onChange={e=>setQuery(e.target.value)}/></label>
    {value&&<p className="small">선택한 곡: {title||'불러오는 중…'}</p>}{error&&<p role="alert">{error}</p>}
    {!!tracks.length&&<ul className="mix-search">{tracks.map(t=><li key={t.id}><button onClick={()=>{onChange(t.id,display(t.metadata.title));setQuery('');setTracks([]);}}>
      {display(t.metadata.title)} · {display(t.metadata.artist)}</button></li>)}</ul>}
  </div>;
}

export default function DiscoveryView({api,userId,playlists,playback,seed,savedPlaylist,admin=false,historyAvailable=false,analysisRetryAvailable=false}:{analysisRetryAvailable?:boolean;historyAvailable?:boolean;admin?:boolean;api:Api;userId:string;playlists:Playlist[];playback:PlaybackClient;seed:RadioSeed|null;savedPlaylist:()=>Promise<void>}){
  const [recipe,setRecipe]=useState<Recipe>(base),[name,setName]=useState('새 믹스'),[id,setId]=useState(eventId),[version,setVersion]=useState(0);
  const [saved,setSaved]=useState<Saved[]>([]),[result,setResult]=useState<Preview|null>(null),[busy,setBusy]=useState(false),[error,setError]=useState(''),[message,setMessage]=useState('');
  const [dirty,setDirty]=useState(true),[target,setTarget]=useState(20),[lowWater,setLowWater]=useState(5);
  const [seedMode,setSeedMode]=useState<'fixed'|'current'|'queue_tail'>('fixed');
  const [playlistName,setPlaylistName]=useState('믹스 결과');
  const change=(next:Recipe)=>{setRecipe(next);setResult(null);setDirty(true);setMessage('');};
  const source=(index:number,next:Source)=>change({...recipe,sources:recipe.sources.map((s,i)=>i===index?next:s)});
  const fresh=(next=base(),title='새 믹스')=>{change(next);setName(title);setId(eventId());setVersion(0);};
  async function load(){setSaved(await api<Saved[]>('/mix/recipes'));}
  async function run(work:()=>Promise<void>){setBusy(true);setError('');setMessage('');try{await work();}catch(e){setError(e instanceof Error?e.message:'요청 실패');}finally{setBusy(false);}}
  useEffect(()=>{void load().catch(e=>setError(e.message));},[api]);
  useEffect(()=>{if(seed)fresh({...base(),artist_gap:8,album_gap:15,sources:[{name:'음향 추천',kind:'sonic',weight:100,seed_asset_id:seed.id}]},`${seed.title} 라디오`);},[seed?.id]);
  const valid=!!name.trim()&&Number.isInteger(recipe.count)&&recipe.count>=1&&recipe.count<=500&&recipe.sources.length>0&&
    recipe.sources.every(s=>s.name.trim()&&Number.isInteger(s.weight)&&s.weight>=1&&s.weight<=1000&&(s.kind!=='playlist'||s.playlist_id)&&(s.kind!=='sonic'||s.seed_asset_id))&&
    [recipe.artist_gap,recipe.album_gap,recipe.exclude_recent].every((v,i)=>Number.isInteger(v)&&v>=0&&v<=(i===2?1000:100));
  const autoCountsValid=Number.isInteger(target)&&target>=2&&target<=100&&
    Number.isInteger(lowWater)&&lowWater>=0&&lowWater<=30&&target>lowWater;
  const state=playback.state,auto=state?.auto_dj;
  const seedModes={fixed:'저장한 기준 곡',current:'현재 재생 곡',queue_tail:'큐 마지막 곡'};
  const hasSonic=recipe.sources.some(s=>s.kind==='sonic');
  const hasFallback=recipe.sources.some(s=>s.kind==='sonic'&&s.fallback==='metadata');
  const invalid=(recipe.rule&&ruleError(recipe.rule))||recipe.sources.map(s=>s.rule&&ruleError(s.rule)).find(Boolean);
  useEffect(()=>{setTarget(auto?.target??20);setLowWater(auto?.low_water??5);setSeedMode(auto?.sonic_seed_mode??'fixed');},
    [state?.id,auto?.target,auto?.low_water,auto?.sonic_seed_mode]);
  async function continuous(){
    await playback.allowAudio();
    const preview=await api<Preview>('/discovery/preview','POST',{recipe});
    setResult(preview);
    if(!preview.items.length)throw new Error(preview.warnings.join(' ')||'조건에 맞는 다음 곡이 없습니다. 기준 곡과 연결을 확인하세요.');
    if(dirty||!version){
      const item=await api<Saved>('/mix/recipes/'+id,'PUT',{name,recipe,expected_version:version});
      setVersion(item.version);setDirty(false);await load();
    }
    const seedAsset=recipe.sources.find(s=>s.kind==='sonic')?.seed_asset_id;
    const ids=preview.items.map(v=>v.track.id);
    await playback.replace({asset_ids:seedAsset?[seedAsset,...ids.filter(asset=>asset!==seedAsset)]:ids});
    if(playback.state?.repeat_mode!=='off')await playback.act('repeat',{repeat_mode:'off'});
    if(playback.state?.shuffled)await playback.act('shuffle',{shuffled:false});
    const current=playback.state;
    if(!current)throw new Error('재생 세션을 확인하세요.');
    await api(`/playback/sessions/${current.id}/autodj`,'PUT',{command_id:eventId(),expected_version:current.version,
      enabled:true,recipe_id:id,target:20,low_water:5,sonic_seed_mode:'fixed'});
    await playback.refresh();
    setMessage(hasSonic?'라디오 재생 중 · 다음 곡을 자동으로 이어갑니다.':'계속 재생 중 · 다음 곡을 자동으로 이어갑니다.');
  }
  return <section className="discovery-view">
    <div className="mix-mode" role="group" aria-label="믹스 방식">
      <button aria-pressed={!hasSonic} disabled={busy} onClick={()=>fresh({...base(),rule:recipe.rule,count:recipe.count})}><Shuffle size={24}/><span><strong>조건으로 믹스</strong><small>라이브러리에서 조건에 맞는 곡 선택</small></span></button>
      <button aria-pressed={hasSonic} disabled={busy} onClick={()=>fresh({...base(),rule:recipe.rule,count:recipe.count,artist_gap:8,album_gap:15,sources:[{name:'음향 추천',kind:'sonic',weight:100,
        seed_asset_id:state?.current?.asset_id}]},'새 라디오')}><Radio size={24}/><span><strong>곡 기반 라디오</strong><small>기준 곡과 음향이 비슷한 곡 선택</small></span></button>
    </div>
    <p className="mix-explanation">{hasSonic?`기준 곡을 고르고 ‘라디오 재생’을 누르면 그 곡부터 시작해 비슷한 곡을 자동으로 이어갑니다. ${hasFallback?'음향 분석을 사용할 수 없으면 아티스트·장르 후보를 사용합니다.':'AudioMuse 음향 추천 연결이 필요합니다.'}`:'‘계속 재생’을 누르면 라이브러리에서 조건에 맞는 곡을 자동으로 이어갑니다. 제목 제외와 곡 수를 바꾸거나 미리 고른 뒤 재생할 수도 있습니다.'}</p>
    {admin&&<AnalysisStatus api={api} retryAvailable={analysisRetryAvailable}/>}
    <div className="mix-saved row"><label>저장한 믹스 불러오기<select aria-label="저장한 믹스" disabled={busy} value={version?id:''} onChange={e=>{const item=saved.find(s=>s.id===e.target.value);if(item){setRecipe(item.recipe);setName(item.name);setId(item.id);setVersion(item.version);setResult(null);setDirty(false);setMessage('');}}}>
      <option value="">믹스 선택</option>{saved.map(s=><option key={s.id} value={s.id}>{s.name}</option>)}</select></label>
    </div>
    <fieldset disabled={busy} className="mix-editor">
      <legend>믹스 만들기</legend><div className="mix-basic-fields"><label>믹스 이름<input value={name} maxLength={200} onChange={e=>{setName(e.target.value);setDirty(true);}}/></label>
        <label>고를 곡 수<CountInput min={1} max={500} value={recipe.count} onChange={value=>change({...recipe,count:value})}/></label></div>
      {hasSonic&&recipe.sources.map((s,i)=>s.kind==='sonic'?<SeedPicker key={i} api={api} value={s.seed_asset_id} onChange={asset=>source(i,{...s,seed_asset_id:asset})}/>:null)}
      <TitleExclusions rule={recipe.rule} onChange={rule=>change({...recipe,rule})}/>
      <details className="mix-advanced"><summary>다른 공통 조건 추가</summary>
        {recipe.rule?<><RuleEditor rule={recipe.rule} onChange={rule=>change({...recipe,rule})}/><FilterPresets api={api} userId={userId} rule={recipe.rule} onChange={rule=>change({...recipe,rule})}/></>:<button onClick={()=>change({...recipe,rule:defaultRule()})}><Plus size={16}/>조건 추가</button>}
      </details>
      <details className="mix-advanced"><summary>소스 비중·중복 방지 설정</summary>
      <div className="mix-shortcuts row"><button disabled={busy} onClick={()=>fresh({...base(),rule:recipe.rule,count:recipe.count,sources:[{name:'좋아요',kind:'library',weight:60,rule:{kind:'condition',field:'favorite',op:'eq',value:true}},
        {name:'Core 미재생',kind:'library',weight:40,rule:{kind:'condition',field:'play_count',op:'eq',value:0}}]},'좋아요 + 미재생')}>좋아요 60% + 미재생 40%로 설정</button></div>
      <div className="mix-numbers">
        <label>같은 아티스트 간격<CountInput min={0} max={100} value={recipe.artist_gap} onChange={value=>change({...recipe,artist_gap:value})}/></label>
        <label>같은 앨범 간격<CountInput min={0} max={100} value={recipe.album_gap} onChange={value=>change({...recipe,album_gap:value})}/></label>
        <label>{historyAvailable?'최근 재생·추천 제외 곡 수':'최근 재생 제외 곡 수'}<CountInput min={0} max={1000} value={recipe.exclude_recent} onChange={value=>change({...recipe,exclude_recent:value})}/></label>
      </div>
      <p className="small muted">간격 3은 앞선 3곡과 겹치지 않게 고릅니다. 같은 녹음의 중복 파일도 제외합니다.</p>
      {historyAvailable&&<p className="small muted">자동 추천은 최근 재생과 이 세션에서 추천으로 추가한 녹음을 설정한 수만큼 제외합니다. 큐에서 지운 추천곡에도 적용됩니다. 0이면 이 제한을 사용하지 않습니다.</p>}
      {recipe.sources.map((s,i)=><section className="mix-source" key={i}>
        <div className="row"><h3>소스 {i+1}</h3><button aria-label={`${i+1}번 소스 삭제`} disabled={recipe.sources.length===1} onClick={()=>change({...recipe,sources:recipe.sources.filter((_,n)=>n!==i)})}><X size={16}/></button></div>
        <div className="mix-source-fields"><label>소스 이름<input value={s.name} maxLength={100} onChange={e=>source(i,{...s,name:e.target.value})}/></label>
          <label>종류<select value={s.kind} onChange={e=>source(i,{name:s.name,weight:s.weight,rule:s.rule,kind:e.target.value as Source['kind']})}>
            <option value="library">라이브러리 조건</option><option value="playlist">재생목록</option><option value="sonic">AudioMuse 음향 추천</option></select></label>
          <label>비중<CountInput min={1} max={1000} value={s.weight} onChange={value=>source(i,{...s,weight:value})}/></label></div>
        {s.kind==='playlist'&&<label>재생목록<select value={s.playlist_id||''} onChange={e=>source(i,{...s,playlist_id:e.target.value})}>
          <option value="">목록 선택</option>{playlists.map(p=><option key={p.id} value={p.id}>{p.name}{p.kind==='SMART'?' · 스마트':''}</option>)}</select></label>}
        {s.kind==='sonic'&&<label className="mix-check"><input type="checkbox" checked={s.fallback==='metadata'} onChange={e=>{
          const next={...s};if(e.target.checked)next.fallback='metadata';else delete next.fallback;source(i,next);
        }}/>음향 분석이 없으면 아티스트·장르로 추천</label>}
        <label className="mix-check"><input type="checkbox" checked={!!s.rule} onChange={e=>source(i,{...s,rule:e.target.checked?defaultRule():null})}/>이 소스에 조건 적용</label>
        {s.rule&&<><RuleEditor rule={s.rule} onChange={rule=>source(i,{...s,rule})}/>
          <FilterPresets api={api} userId={userId} rule={s.rule} onChange={rule=>source(i,{...s,rule})}/></>}
      </section>)}
      <button disabled={recipe.sources.length>=16} onClick={()=>change({...recipe,sources:[...recipe.sources,{name:'소스 '+(recipe.sources.length+1),kind:'library',weight:10}]})}><Plus size={16}/>소스 추가</button>
      </details>
      {invalid&&<p className="error small" role="alert">{invalid}</p>}
      <div className="row mix-actions"><button className="primary" disabled={!valid||!!invalid||playback.busy} onClick={()=>void run(continuous)}>{hasSonic?'라디오 재생':'계속 재생'}</button>
        <button disabled={!valid||!!invalid} onClick={()=>void run(async()=>{setResult(await api<Preview>('/discovery/preview','POST',{recipe}));})}>곡 미리 고르기</button>
        <button disabled={!valid||!!invalid} onClick={()=>void run(async()=>{const item=await api<Saved>('/mix/recipes/'+id,'PUT',{name,recipe,expected_version:version});setVersion(item.version);setDirty(false);await load();setMessage('믹스를 저장했습니다.');})}>믹스 저장</button>
        {!!version&&<button onClick={()=>void run(async()=>{await api('/mix/recipes/'+id+'?expected_version='+version,'DELETE');await load();fresh();setMessage('저장한 믹스를 삭제했습니다.');})}>믹스 삭제</button>}
      </div>
    </fieldset>
    {busy&&<p role="status">처리 중…</p>}{error&&<p role="alert" className="error">{error}</p>}{message&&<p role="status">{message}</p>}
    {result&&<section className="mix-preview"><h2>선곡 결과 · {result.selected} / {result.requested}곡</h2>
      {!!result.shortfall&&<p role="status">조건에 맞는 곡이 {result.shortfall}곡 부족합니다. 비중·필터·간격은 그대로 유지했습니다.</p>}
      {result.warnings.map((v,i)=><p key={i} role="alert">{v}</p>)}
      <ul>{result.sources.map((s,i)=><li key={i}>{s.name}: {s.selected} / {s.requested}곡 · 필터 통과 후보 {s.candidates}곡</li>)}</ul>
      <div className="row"><button disabled={busy||playback.busy||!result.selected} onClick={()=>void run(async()=>{await playback.replace({asset_ids:result.items.map(v=>v.track.id)});setMessage('선곡 결과를 재생합니다.');})}>이 순서로 재생</button>
        <button disabled={busy||playback.busy||!result.selected} onClick={()=>void run(async()=>{await playback.act('append',{source:{asset_ids:result.items.map(v=>v.track.id)}});setMessage('큐에 추가했습니다.');})}>큐에 추가</button></div>
      <div className="row mix-actions"><input aria-label="결과 재생목록 이름" value={playlistName} maxLength={200} onChange={e=>setPlaylistName(e.target.value)}/>
        <button disabled={busy||!result.selected||!playlistName.trim()} onClick={()=>void run(async()=>{await api('/playlists','POST',{name:playlistName.trim(),kind:'STATIC',entries:result.items.map(v=>v.track.id)});await savedPlaylist();setMessage('선곡 결과를 일반 재생목록으로 저장했습니다.');})}>결과를 재생목록으로 저장</button></div>
      <ol className="mix-results">{result.items.map(v=><li key={v.track.id}><div><strong>{display(v.track.metadata.title)}</strong><span>{display(v.track.metadata.artist)}</span></div>
        <RecommendationEvidence method={v.method} similarity={v.similarity} reason={v.reason}/></li>)}</ol>
    </section>}
    {historyAvailable&&state?.id&&<RecommendationHistory key={state.id} api={api} sessionId={state.id}/>}
    <details className="mix-autodj"><summary>자동으로 다음 곡 채우기 · AutoDJ</summary>
      <p className="mix-explanation">믹스를 저장하고 결과를 재생한 뒤 켜세요. 재생 목록이 짧아지면 저장한 조건에 맞는 곡을 계속 추가합니다.</p>
      <p>현재 세션: {state?.name||'연결 중…'} · {auto?.enabled?'켜짐':'꺼짐'}{auto?.recipe_name?` · ${auto.recipe_name}`:''}</p>
      {auto?.message&&<p role="status">{auto.message}{auto.added?` · 누적 ${auto.added}곡 추가`:''}</p>}
      {auto?.distribution&&<div className="autodj-distribution"><h3>소스별 추가 곡 · {auto.distribution.added}곡</h3>
        <ul>{auto.distribution.sources.map((s,i)=><li key={i}>{s.name}: {s.added}곡 · 설정 비중 {s.weight}</li>)}</ul>
        <p className="small muted">Core가 실제로 큐에 추가한 곡을 누적해 다음 배분에 반영합니다. 수동 추가나 실제 청취 횟수는 포함하지 않습니다. AutoDJ를 새로 켜면 집계가 초기화됩니다.</p></div>}
      {auto?.enabled&&<p className="small">적용 중인 음향 추천 기준: {seedModes[auto.sonic_seed_mode??'fixed']}
        {auto.last_seed?` · 마지막 보충 기준 곡: ${display(auto.last_seed.title)}`:''}</p>}
      <div className="mix-numbers"><label>다음 곡 유지 수<CountInput min={2} max={100} value={target} onChange={setTarget}/></label>
        <label>채우기 시작 기준<CountInput min={0} max={30} value={lowWater} onChange={setLowWater}/></label>
        <label>음향 추천 기준<select disabled={!hasSonic||busy} value={hasSonic?seedMode:'fixed'} onChange={e=>setSeedMode(e.target.value as typeof seedMode)}>
          <option value="fixed">저장한 기준 곡 유지</option><option value="current">현재 재생 곡 따라가기</option><option value="queue_tail">큐 마지막 곡 이어가기</option></select></label></div>
      <p className="small muted">저장한 믹스로 남은 곡을 채웁니다. 반복·셔플을 끄고 재생 중인 출력이 있어야 채워집니다. 큐를 새로 재생하거나 비우면 AutoDJ가 꺼집니다.</p>
      <p className="small muted">기준 변경은 AutoDJ가 큐를 보충할 때 모든 음향 소스에 적용합니다. 소스별 비중·필터는 유지합니다. 위의 미리보기는 저장한 기준 곡을 사용합니다. 설정을 바꾼 뒤 아래 버튼으로 적용하세요.</p>
      <p className="small muted">소량 보충도 이전 배분을 이어 계산합니다. 부족한 소스를 다른 소스로 대체하지 않으므로 조건에 맞는 후보가 없으면 보충이 멈출 수 있습니다.</p>
      <div className="row"><button disabled={busy||playback.busy||!version||dirty||!state?.queue_count||!autoCountsValid} onClick={()=>void run(async()=>{
        await api(`/playback/sessions/${state!.id}/autodj`,'PUT',{command_id:eventId(),expected_version:state!.version,enabled:true,recipe_id:id,target,low_water:lowWater,sonic_seed_mode:hasSonic?seedMode:'fixed'});await playback.refresh();setMessage('선택한 저장 믹스로 AutoDJ를 켰습니다.');})}>선택한 믹스로 AutoDJ 켜기</button>
        <button disabled={busy||playback.busy||!auto?.enabled} onClick={()=>void run(async()=>{await api(`/playback/sessions/${state!.id}/autodj`,'PUT',{command_id:eventId(),expected_version:state!.version,enabled:false});await playback.refresh();})}>AutoDJ 끄기</button></div>
      {dirty&&<p className="small">AutoDJ를 켜려면 믹스 설정을 먼저 저장하세요.</p>}
    </details>
  </section>;
}
