import CountInput from './CountInput';
import {useBackAction} from './useBackAction';
import {useEffect,useState} from 'react';
import {ArrowUp,ArrowDown,Copy,Plus,Trash2} from 'lucide-react';
import {nativeRequest} from './playback/NativeEndpoint';
import {defaultRule,display,type Track} from './types';
import TitleExclusions from './TitleExclusions';
import RuleEditor from './RuleEditor';
import {smartStarters} from './smartPreview';
import {documentDraft,newDraft,draftError,sortOptions,type Draft,type Document,type Definition} from './offlinePlaylist';

const call=<T,>(action:string,body:Record<string,unknown>={})=>nativeRequest<T>('offline',{action,...body});
function DefinitionView({value,title,shown}:{value:Draft|Definition;title:(id:string)=>string;shown:number}) {
  return value.kind==='SMART'?<><p>{value.name} · 스마트 · {sortOptions[value.sort_by??'']??value.sort_by} · 최대 {value.limit}곡</p>
    <fieldset disabled aria-label="비교용 스마트 규칙"><RuleEditor rule={value.rule!} onChange={()=>{}}/></fieldset></>:
    <><p>{value.name} · 일반 · {value.entries.length}곡</p><ol>{value.entries.slice(0,shown).map((id,i)=><li key={i}>{title(id)}</li>)}</ol></>;
}
export default function OfflinePlaylistEditor({planId,close,newKind='STATIC'}:{planId:string|null;close:()=>void;newKind?:'STATIC'|'SMART'}) {
  const [doc,setDoc]=useState<Document|null>(null),[draft,setDraft]=useState<Draft>(()=>newDraft(newKind));
  const [items,setItems]=useState<Record<string,Track>>({}),[candidates,setCandidates]=useState<Track[]>([]);
  const [confirmation,setConfirmation]=useState<{message:string;apply:()=>void}|null>(null);
  const ask=(message:string,apply:()=>void)=>setConfirmation({message,apply});
  const [query,setQuery]=useState(''),[offset,setOffset]=useState(0),[busy,setBusy]=useState(false),[error,setError]=useState(''),[notice,setNotice]=useState('');
  const dirty=JSON.stringify(draft)!==JSON.stringify(doc?documentDraft(doc.draft):newDraft(newKind));
  const smart=draft.kind==='SMART';
  const remember=(rows:Track[])=>setItems(prior=>({...prior,...Object.fromEntries(rows.map(t=>[t.id,t]))}));
  const accept=(value:Document)=>{setDoc(value);setDraft(documentDraft(value.draft));remember(value.items);};
  useEffect(()=>{let active=true;if(planId){setBusy(true);void call<Document>('playlist-open',{plan_id:planId}).then(v=>{if(active)accept(v);}).catch(e=>{if(active)setError(e.message);}).finally(()=>{if(active)setBusy(false);});}return()=>{active=false;};},[planId]);
  useEffect(()=>{if(smart)return;let active=true;const timer=setTimeout(()=>void call<Track[]>('playlist-catalog',{query,offset}).then(rows=>{if(active){setCandidates(rows);remember(rows);}}).catch(e=>{if(active)setError(e.message);}),150);return()=>{active=false;clearTimeout(timer);};},[query,offset,smart]);
  async function run(work:()=>Promise<Document>,message='') {setBusy(true);setError('');setNotice('');try{accept(await work());setNotice(message);}catch(e){setError(e instanceof Error?e.message:'목록 처리 실패');}finally{setBusy(false);}}
  const title=(id:string)=>items[id]?display(items[id].metadata.title):`저장되지 않은 곡 · ${id.slice(0,8)}`;
  const move=(index:number,to:number)=>setDraft(v=>{const entries=[...v.entries];const [item]=entries.splice(index,1);entries.splice(to,0,item);return {...v,entries};});
  const [shown,setShown]=useState(100),[compareShown,setCompareShown]=useState(20);
  useBackAction(true,()=>{if(confirmation){setConfirmation(null);return;}if(busy)return;if(!dirty)close();else ask('아직 기기에 저장하지 않은 편집을 버리고 닫을까요?',close);});
  const validation=draftError(draft);
  const canSave=!validation && (!planId||!!doc);
  return <section className="panel offline-list-editor" aria-label="오프라인 재생목록 편집">
    <div className="row between"><h2>{doc?(smart?'스마트 재생목록 편집':'재생목록 편집'):(smart?'새 스마트 재생목록':'새 일반 재생목록')}</h2><button disabled={busy||!!confirmation} onClick={()=>{if(!dirty)close();else ask('아직 기기에 저장하지 않은 편집을 버리고 닫을까요?',close);}}>닫기</button></div>
    <p className="small muted">{smart?'규칙은 기기에 저장하고 연결 후 Core에서 계산합니다. 새 결과의 다운로드가 끝날 때까지 이전 저장곡을 유지합니다. 오프라인에서는 결과 미리보기를 제공하지 않습니다.':'기기에 저장한 뒤 연결되면 Core에 반영합니다. 중복 곡과 저장되지 않은 항목도 순서를 유지합니다.'}</p>
    {error&&<p className="error" role="alert">{error}</p>}{notice&&<p role="status">{notice}</p>}
    {confirmation&&<div className="panel" role="alertdialog" aria-label="편집 확인"><p>{confirmation.message}</p><div className="row"><button onClick={()=>setConfirmation(null)}>돌아가기</button><button onClick={()=>{const apply=confirmation.apply;setConfirmation(null);apply();}}>확인하고 적용</button></div></div>}
    <fieldset disabled={busy||!!confirmation} style={{border:0,padding:0,minWidth:0}}>
    <label>목록 이름<input aria-label="오프라인 목록 이름" maxLength={200} value={draft.name} onChange={e=>setDraft(v=>({...v,name:e.target.value}))}/></label>
    {smart&&!doc&&!planId&&<details className="smart-starters"><summary>예시 조건으로 시작</summary>
      <div className="smart-starter-list">{smartStarters.map(starter=><button key={starter.name} onClick={event=>{
        setDraft(value=>({...value,name:starter.name,rule:structuredClone(starter.rule),sort_by:'title'}));
        const panel=event.currentTarget.closest('details');if(panel)panel.open=false;
      }}><strong>{starter.name}</strong><span className="small muted">{starter.description}</span></button>)}</div>
    </details>}
    {smart&&<><div className="row"><label>정렬<select aria-label="스마트 목록 정렬" value={draft.sort_by} onChange={e=>setDraft(v=>({...v,sort_by:e.target.value}))}>{Object.entries(sortOptions).map(([key,label])=><option key={key} value={key}>{label}</option>)}</select></label>
      <label>최대 곡 수<CountInput aria-label="스마트 목록 최대 곡 수" min={1} max={5000} value={draft.limit} onChange={limit=>setDraft(v=>({...v,limit}))}/></label></div>
      <TitleExclusions rule={draft.rule} onChange={rule=>setDraft(v=>({...v,rule:rule??defaultRule()}))}/>
      <RuleEditor rule={draft.rule!} onChange={rule=>setDraft(v=>({...v,rule}))}/></>}
    {draft.name&&validation&&<p className="error" role="alert">{validation}</p>}
    <div className="row"><button disabled={busy||!canSave||(!dirty&&!!doc)} onClick={()=>void run(()=>call<Document>(doc?'playlist-save':'playlist-create',doc?{plan_id:doc.plan_id,version:doc.version,draft}:{draft}),'기기에 저장했습니다. 연결 후 동기화됩니다.')}>기기에 저장</button>
      {doc&&<button disabled={busy} onClick={()=>{const reload=()=>void run(()=>call<Document>('playlist-open',{plan_id:doc.plan_id}));if(!dirty)reload();else ask('저장하지 않은 편집을 버리고 기기의 최신 상태를 읽을까요?',reload);}}>기기 상태 다시 읽기</button>}
      {doc&&<button disabled={busy||!canSave} onClick={()=>void run(()=>call<Document>('playlist-create',{draft:{...draft,name:draft.name.slice(0,195)+' 사본'}}),'새 목록으로 저장했습니다. 연결 후 Core에 생성됩니다.')}><Copy size={16}/>새 목록으로 복사</button>}
    </div>
    {doc&&<p className="small">{doc.status==='clean'?'Core에 반영됨':doc.status==='conflict'?'동기화 충돌':'전송 대기'} · Core 버전 {doc.base.version} · {smart?'규칙 편집':`${draft.entries.length}곡`}</p>}
    {doc?.status==='conflict'&&<div className="offline-conflict"><p>{doc.error}</p>
      <button disabled={busy||dirty} onClick={()=>void run(()=>call<Document>('playlist-compare',{plan_id:doc.plan_id}))}>Core 내용 비교</button>
      {doc.server!==undefined&&<>
        <div className="row"><div><strong>내 편집본</strong><DefinitionView value={draft} title={title} shown={compareShown}/></div>
          <div><strong>Core 현재 목록</strong>{doc.server?<><p>버전 {doc.server.version}</p><DefinitionView value={doc.server} title={title} shown={compareShown}/></>:<p>삭제됐거나 접근할 수 없습니다.</p>}</div></div>
        {Math.max(draft.entries.length,doc.server?.entries.length??0)>compareShown&&<button onClick={()=>setCompareShown(v=>v+100)}>비교 100곡 더 보기</button>}<p className="small">{smart?'규칙·정렬·최대 곡 수를 비교합니다.':`비교 목록은 ${compareShown}곡까지 표시합니다.`} ‘내 편집본 적용’은 Core 목록 전체를 현재 편집본으로 바꿉니다.</p>
        {doc.server?.kind===(smart?'SMART':'STATIC')&&<div className="row">{(['server','local'] as const).map(choice=><button key={choice} disabled={busy||dirty} onClick={()=>{
          ask(choice==='server'?'내 편집본을 버리고 Core의 현재 목록을 사용할까요?':'Core의 현재 목록을 내 편집본으로 바꿀까요?',()=>void run(()=>call<Document>('playlist-resolve',{plan_id:doc.plan_id,version:doc.version,choice,server_version:doc.server!.version})));
        }}>{choice==='server'?'Core 값 사용':'내 편집본 적용'}</button>)}</div>}
        <button disabled={busy||dirty} onClick={()=>{ask('이 기기의 미전송 편집을 취소할까요? Core 목록은 변경하지 않습니다.',()=>void run(()=>call<Document>('playlist-discard',{plan_id:doc.plan_id,version:doc.version})));}}>미전송 편집 취소</button>
      </>}
    </div>}
    {!smart&&<><ol className="offline-edit-entries">{draft.entries.slice(0,shown).map((id,i)=><li key={i} className="row"><span className="grow">{i+1}. {title(id)}</span>
      <button disabled={i===0||busy} aria-label={`${i+1}번 곡 위로`} onClick={()=>move(i,i-1)}><ArrowUp size={16}/></button>
      <button disabled={i===draft.entries.length-1||busy} aria-label={`${i+1}번 곡 아래로`} onClick={()=>move(i,i+1)}><ArrowDown size={16}/></button>
      <button disabled={busy} aria-label={`${i+1}번 곡 제거`} onClick={()=>setDraft(v=>({...v,entries:v.entries.filter((_,n)=>n!==i)}))}><Trash2 size={16}/></button></li>)}</ol>
    {draft.entries.length>shown&&<button onClick={()=>setShown(v=>v+100)}>100곡 더 보기 ({shown}/{draft.entries.length})</button>}
    <h3>저장곡 추가</h3><input aria-label="추가할 저장곡 검색" placeholder="곡·아티스트 검색" value={query} onChange={e=>{setQuery(e.target.value);setOffset(0);}}/>
    {candidates.map(t=><div className="row" key={t.id}><span className="grow">{display(t.metadata.title)} · {display(t.metadata.artist)}</span><button disabled={busy||draft.entries.length>=5000} aria-label={`${display(t.metadata.title)} 목록에 추가`} onClick={()=>setDraft(v=>({...v,entries:[...v.entries,t.id]}))}><Plus size={16}/></button></div>)}
    <div className="row"><button disabled={offset===0} onClick={()=>setOffset(v=>Math.max(0,v-100))}>이전 100곡</button><button disabled={candidates.length<100} onClick={()=>setOffset(v=>v+100)}>다음 100곡</button></div></>}
    </fieldset>
  </section>;
}
