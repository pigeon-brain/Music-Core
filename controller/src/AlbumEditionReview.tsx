import {useEffect,useRef,useState} from 'react';
import {ArrowRight,Check,RefreshCw} from 'lucide-react';
import type {Api} from './playback/types';
import './albumEditionReview.css';

type Edition={musicbrainz_release_id:string;track_count:number;asset_count:number};
type Preview={release_id:string;status:'ready'|'blocked'|'not_mixed';block_reasons:string[];preview_revision:string|null;
 total:number;track_count:number;page_size:number;groups:Edition[];
 items:{asset_id:string;track_id:string;title:string;disc_number:number|null;track_number:number|null;availability:string;musicbrainz_release_id:string|null;reason:string}[];
 impact:{album_preference_rows:number;artwork_state_rows:number;artwork_override_rows:number}};
const explanations:Record<string,string>={
 remote_release:'외부 음악 저장소의 앨범은 원본 서비스에서 연결을 수정하세요.',
 library_unavailable:'음악 폴더에 다시 연결한 뒤 확인하세요.',
 cross_library_membership:'서로 다른 음악 폴더의 파일이 연결돼 있어 자동으로 판을 나눌 수 없습니다.',
 redirected_release:'이전에 병합된 앨범의 연결 기록이 있습니다. 연결 기록을 먼저 확인해야 합니다.',
 unindexed_track:'아직 색인되지 않은 곡이 있습니다. 스캔을 마친 뒤 다시 확인하세요.',
 unresolved_release_id:'발매 ID가 없거나 여러 개 적힌 파일이 있습니다. 파일별 근거를 확인하세요.',
 conflicting_track_release_ids:'같은 곡에 연결된 파일들의 발매 ID가 서로 다릅니다.',
};
type Props={api:Api;assetId:string;changed:()=>void;busyChanged:(value:boolean)=>void};
export default function AlbumEditionReview({api,assetId,changed,busyChanged}:Props){
 const [plan,setPlan]=useState<Preview|null>(null),[offset,setOffset]=useState(0),[keep,setKeep]=useState(''),[ack,setAck]=useState(false);
 const [busy,setBusy]=useState<'load'|'apply'|null>(null),[error,setError]=useState('');
 const epoch=useRef(0),request=useRef<AbortController|null>(null),writing=useRef(false);
 const path=`/assets/${encodeURIComponent(assetId)}`;
 async function load(next=0,revision?:string){
  if(writing.current)return;
  request.current?.abort();const abort=new AbortController();request.current=abort;const generation=++epoch.current;
  setBusy('load');setError('');
  if(!revision){setPlan(null);setKeep('');setAck(false);}
  try{
   const query=new URLSearchParams({offset:String(next)});if(revision)query.set('preview_revision',revision);
   const value=await api<Preview>(`${path}/album-edition-preview?${query}`,'GET',undefined,{signal:abort.signal});
   if(epoch.current!==generation||abort.signal.aborted)return;
   setPlan(value);setOffset(next);
  }catch(e){if(epoch.current===generation&&!abort.signal.aborted){setPlan(null);setKeep('');setAck(false);setError((e as {status?:number}).status===409?'앨범 연결이나 설정이 바뀌었습니다. 다시 확인한 뒤 적용하세요.':e instanceof Error?e.message:'앨범 연결을 확인하지 못했습니다.');}}
  finally{if(epoch.current===generation&&!abort.signal.aborted)setBusy(null);}
 }
 useEffect(()=>{writing.current=false;busyChanged(false);void load();return()=>{epoch.current++;request.current?.abort();busyChanged(false);};},[api,assetId]);
 async function apply(){
  if(busy||writing.current||!plan?.preview_revision||plan.status!=='ready'||!ack||!plan.groups.some(group=>group.musicbrainz_release_id===keep))return;
  writing.current=true;setBusy('apply');busyChanged(true);setError('');const generation=epoch.current;
  try{
   await api(`${path}/album-edition-apply`,'POST',{preview_revision:plan.preview_revision,keep_musicbrainz_release_id:keep,acknowledge_shared_state:true});
   if(generation===epoch.current)changed();
  }catch(e){if(generation===epoch.current){setPlan(null);setKeep('');setAck(false);setError((e as {status?:number}).status===409?'앨범 연결이나 설정이 바뀌었습니다. 다시 확인한 뒤 적용하세요.':e instanceof Error?e.message:'앨범 연결을 적용하지 못했습니다.');}}
  finally{if(generation===epoch.current){writing.current=false;setBusy(null);busyChanged(false);}}
 }
 const moving=plan?.groups.filter(group=>group.musicbrainz_release_id!==keep).reduce((total,group)=>total+group.track_count,0)||0;
 return <section className="edition-review" aria-labelledby="edition-review-title" aria-busy={busy!==null}>
  <header><div><h3 id="edition-review-title">앨범 연결 확인</h3><p>같은 제목으로 묶인 파일의 발매 ID를 비교합니다.</p></div><button disabled={busy!==null} onClick={()=>void load()} aria-label="앨범 연결 다시 확인"><RefreshCw size={16}/></button></header>
  {error&&<div className="notice error" role="alert"><p>{error}</p><button disabled={busy!==null} onClick={()=>void load()}>다시 확인</button></div>}
  {busy==='load'&&<p role="status">발매판과 연결 정보를 확인하는 중…</p>}
  {plan&&<>
   <p className="edition-summary">현재 앨범 <strong>{plan.track_count.toLocaleString()}곡</strong> · 음원 파일 {plan.total.toLocaleString()}개</p>
   {plan.status==='not_mixed'&&<p className="edition-status" role="status"><Check size={18}/>서로 다른 발매 ID로 섞인 앨범이 아닙니다.</p>}
   {plan.status==='blocked'&&<div className="edition-blocked"><h4>먼저 확인할 정보가 있습니다</h4><ul>{plan.block_reasons.map(reason=><li key={reason}>{explanations[reason]||'현재 연결 근거로는 발매판을 확정할 수 없습니다.'}</li>)}</ul></div>}
   {plan.status==='ready'&&<>
    <h4>기존 앨범 설정을 유지할 발매판</h4>
    <p className="small muted">직접 선택한 판에 기존 앨범 ID와 모든 사용자의 앨범 설정을 남깁니다. 나머지 판은 별도 앨범으로 나눕니다.</p>
    <fieldset className="edition-choices" disabled={busy!==null}><legend className="sr-only">기존 앨범으로 남길 판 선택</legend>{plan.groups.map((group,index)=><label key={group.musicbrainz_release_id} className={keep===group.musicbrainz_release_id?'selected':''}>
     <span><input type="radio" name="keep-edition" value={group.musicbrainz_release_id} checked={keep===group.musicbrainz_release_id} onChange={()=>{setKeep(group.musicbrainz_release_id);setAck(false);}}/><strong>발매판 {index+1}</strong><small>{group.track_count}곡 · {group.asset_count}파일</small></span>
     <code>{group.musicbrainz_release_id}</code>
    </label>)}</fieldset>
    <div className="edition-impact"><h4>적용하면 달라지는 내용</h4>
     <p>{keep?<><strong>{moving.toLocaleString()}곡</strong><ArrowRight size={14} aria-hidden="true"/>{plan.groups.length-1}개의 별도 앨범</>:'먼저 기존 앨범으로 남길 발매판을 선택하세요.'}</p>
     <ul><li>앨범 평점·좋아요 등 설정 {plan.impact.album_preference_rows}건, 커버 표시 설정 {plan.impact.artwork_state_rows}건, 직접 지정한 커버 {plan.impact.artwork_override_rows}건은 선택한 판에 남습니다.</li><li>곡의 좋아요·청취 기록, 저장된 재생목록과 큐의 곡은 유지됩니다. 원본 파일과 태그는 변경하지 않습니다.</li></ul>
     <p className="small muted">다른 사용자에게도 적용되는 앨범 연결 변경입니다. 적용 전 상태로 자동 되돌리는 기능은 아직 없습니다.</p>
    </div>
   </>}
   <details className="edition-evidence" open={plan.status==='blocked'||plan.status==='ready'}><summary>파일별 연결 근거 · {plan.total.toLocaleString()}파일</summary>
    <ul>{plan.items.map(item=><li key={item.asset_id}><strong>{item.title||'제목 없음'}</strong><span>{item.disc_number?`CD ${item.disc_number} · `:''}{item.track_number?`${item.track_number}번 · `:''}{item.availability==='available'?'가용으로 기록':'파일 연결 확인 필요'}</span>
     {plan.status==='ready'&&keep&&<span className={item.musicbrainz_release_id===keep?'edition-stays':'edition-moves'}>{item.musicbrainz_release_id===keep?'기존 앨범에 유지':'별도 앨범으로 이동'}</span>}
     <code>{item.musicbrainz_release_id||(item.reason==='ambiguous_release_id'?'서로 다른 발매 ID가 함께 기록됨':'발매 ID 없음')}</code></li>)}</ul>
    <div className="edition-pages"><button disabled={busy!==null||offset===0} onClick={()=>void load(Math.max(0,offset-plan.page_size),plan.preview_revision||undefined)}>이전 파일</button><span>{plan.items.length?offset+1:0}–{offset+plan.items.length} / {plan.total}</span><button disabled={busy!==null||offset+plan.page_size>=plan.total} onClick={()=>void load(offset+plan.page_size,plan.preview_revision||undefined)}>다음 파일</button></div>
   </details>
   {plan.status==='ready'&&<footer><label className="edition-ack"><input type="checkbox" checked={ack} disabled={busy!==null||!keep} onChange={e=>setAck(e.target.checked)}/>기존 설정을 남길 판과 이동할 곡을 확인했습니다.</label><button className="primary" disabled={busy!==null||!keep||!ack} onClick={()=>void apply()}>{busy==='apply'?'앨범을 분리하는 중…':'확인한 발매판으로 분리'}</button></footer>}
  </>}
 </section>;
}
