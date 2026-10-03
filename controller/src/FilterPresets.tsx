import {useEffect,useRef,useState} from 'react';
import type {Api} from './playback/types';
import type {Rule} from './types';
import {CoreApiError} from './api/client';
import {eventId} from './listening';
import RuleEditor from './RuleEditor';
import {applyFilter,filterOperation,type ApplyMode,type FilterOperation,type FilterPage,type FilterPreset} from './filterPresetModel';

type Props={api:Api;userId:string;rule:Rule;onChange:(rule:Rule)=>void};
export default function FilterPresets(props:Props){return <Editor key={props.userId} {...props}/>;}

function Editor({api,userId,rule,onChange}:Props){
  const [open,setOpen]=useState(false),[query,setQuery]=useState(''),[offset,setOffset]=useState(0),[revision,refresh]=useState(0);
  const [page,setPage]=useState<FilterPage>({items:[],total:0,offset:0}),[selected,setSelected]=useState(''),[preset,setPreset]=useState<FilterPreset|null>(null);
  const [name,setName]=useState(''),[loading,setLoading]=useState(false),[reading,setReading]=useState(false),[busy,setBusy]=useState(false);
  const [pending,setPending]=useState<FilterOperation|null>(null),[error,setError]=useState(''),[message,setMessage]=useState(''),[conflict,setConflict]=useState(false);
  const epoch=useRef(0),submitting=useRef(false);
  useEffect(()=>{epoch.current++;setPending(null);setPreset(null);setSelected('');setName('');setPage({items:[],total:0,offset:0});setBusy(false);submitting.current=false;
    return()=>{epoch.current++;};},[api]);
  useEffect(()=>{
    if(!open)return;const abort=new AbortController();setLoading(true);
    const timer=setTimeout(()=>{void api<FilterPage>(`/filter-presets?q=${encodeURIComponent(query)}&offset=${offset}&limit=50`,'GET',undefined,{signal:abort.signal})
      .then(value=>{if(!abort.signal.aborted){setPage(value);if(offset&&offset>=value.total)setOffset(Math.max(0,Math.ceil(value.total/50)-1)*50);}})
      .catch(e=>{if(!abort.signal.aborted)setError(e.message);}).finally(()=>{if(!abort.signal.aborted)setLoading(false);});},200);
    return()=>{clearTimeout(timer);abort.abort();};
  },[api,open,query,offset,revision]);
  useEffect(()=>{
    setPreset(null);setConflict(false);if(!open||!selected){setReading(false);return;}const abort=new AbortController();setReading(true);
    void api<FilterPreset>('/filter-presets/'+selected,'GET',undefined,{signal:abort.signal})
      .then(value=>{if(!abort.signal.aborted){setPreset(value);setName(value.name);}})
      .catch(e=>{if(!abort.signal.aborted)setError(e.message);}).finally(()=>{if(!abort.signal.aborted)setReading(false);});
    return()=>abort.abort();
  },[api,open,selected,revision]);
  function apply(mode:ApplyMode){if(!preset)return;try{onChange(applyFilter(rule,preset.rule,mode));setError('');setMessage('조건을 복사했습니다. 목록이나 믹스는 별도로 저장하세요.');}catch(e){setError((e as Error).message);}}
  async function submit(operation:FilterOperation){
    if(submitting.current)return;submitting.current=true;const stamp=epoch.current;setBusy(true);setError('');setMessage('');setPending(operation);
    try{
      await api('/filter-presets/'+operation.id,operation.method,JSON.parse(operation.payload));
      if(stamp!==epoch.current)return;
      setPending(null);setSelected(operation.method==='DELETE'?'':operation.id);if(operation.method==='DELETE')setName('');
      setMessage(operation.method==='DELETE'?'저장 필터를 삭제했습니다. 이미 적용한 조건은 유지됩니다.':'필터를 저장했습니다. 이미 적용한 목록과 믹스의 조건은 유지됩니다.');refresh(v=>v+1);
    }catch(e){if(stamp!==epoch.current)return;setError((e as Error).message);
      // Only a definitive validation/ownership/version rejection permits a new request.
      if(e instanceof CoreApiError&&e.status>=400&&e.status<500){setPending(null);if(e.status===409)setConflict(true);}
    }finally{if(stamp===epoch.current){submitting.current=false;setBusy(false);}}
  }
  function save(update=false){try{void submit(filterOperation(update?preset!.id:eventId(),userId,eventId(),update?preset!.version:0,{name,rule}));}catch(e){setError((e as Error).message);}}
  const locked=busy||!!pending;
  return <details className="filter-presets" open={open} onToggle={e=>setOpen(e.currentTarget.open)}>
    <summary>저장 필터</summary>
    <p className="small muted">현재 조건을 이름으로 저장해 스마트 목록과 믹스에서 다시 사용합니다. 불러온 조건은 복사본입니다.</p>
    <fieldset disabled={locked}>
      <label>필터 검색<input value={query} maxLength={200} onChange={e=>{setQuery(e.target.value);setOffset(0);}}/></label>
      <label>불러올 필터<select value={selected} onChange={e=>{setSelected(e.target.value);setError('');setMessage('');}}>
        <option value="">필터 선택</option>
        {selected&&!page.items.some(p=>p.id===selected)&&<option value={selected}>{preset?.name||'선택한 필터'}</option>}
        {page.items.map(p=><option key={p.id} value={p.id}>{p.name}</option>)}
      </select></label>
      <div className="row"><button disabled={loading||offset===0} onClick={()=>setOffset(Math.max(0,offset-50))}>이전 필터</button>
        <span className="small">{loading?'불러오는 중…':`${page.total}개${page.total?` · ${page.offset+1}–${page.offset+page.items.length}`:''}`}</span>
        <button disabled={loading||offset+50>=page.total} onClick={()=>setOffset(offset+50)}>다음 필터</button>
        <button onClick={()=>{setError('');refresh(v=>v+1);}}>필터 새로 불러오기</button></div>
      {reading&&<p role="status">조건 불러오는 중…</p>}
      {preset&&<><details className="filter-inspect"><summary>{preset.name} · 버전 {preset.version} · 조건 보기</summary>
        <fieldset disabled><RuleEditor rule={preset.rule} onChange={()=>{}}/></fieldset></details>
        <div className="row"><button onClick={()=>apply('replace')}>현재 조건 대체</button><button onClick={()=>apply('all')}>AND로 합치기</button><button onClick={()=>apply('any')}>OR로 합치기</button></div></>}
      <label>저장할 필터 이름<input value={name} maxLength={200} onChange={e=>setName(e.target.value)}/></label>
      <div className="row"><button disabled={!name.trim()||!userId} onClick={()=>save()}>현재 조건을 새 필터로 저장</button>
        <button disabled={!preset||!name.trim()||conflict} onClick={()=>save(true)}>선택한 필터 덮어쓰기</button>
        <button disabled={!preset||conflict} onClick={()=>{if(preset&&window.confirm(`‘${preset.name}’ 저장 필터를 삭제할까요? 이미 적용한 조건은 유지됩니다.`))void submit(filterOperation(preset.id,userId,eventId(),preset.version));}}>필터 삭제</button></div>
    </fieldset>
    {conflict&&<p role="status">현재 편집 조건은 유지했습니다. 필터를 새로 불러와 비교한 뒤 저장하세요.</p>}
    {pending&&!busy&&<p role="status">서버의 처리 결과를 확인하지 못했습니다. 같은 변경을 다시 보내면 중복 저장하지 않습니다. 이 화면을 나가면 재시도 정보는 사라집니다.
      <button onClick={()=>void submit(pending)}>같은 변경 다시 확인</button></p>}
    {busy&&<p role="status">필터 저장 처리 중…</p>}{error&&<p role="alert">{error}</p>}{message&&<p role="status">{message}</p>}
  </details>;
}
