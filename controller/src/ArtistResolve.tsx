import {useEffect,useRef,useState} from 'react';
import {ExternalLink,Search,X} from 'lucide-react';
import type {Api} from './playback/types';
import type {ArtistRef} from './ArtistBrowser';
import './artistResolve.css';

type Credit={name:string;role:string;musicbrainz_id?:string;source?:string};
type Proposal={asset_id:string;title:string;expected_version:number;credits:Credit[];before:Credit[];evidence:{source_urls?:string[];credit_scope?:string;local_title?:string;local_album?:string;source_title?:string;source_album?:string;title_matches?:boolean;album_matches?:boolean}};
type Preview={token:string;artist_id:string;proposals:Proposal[];unresolved:number|unknown[];tracks:number};
const count=(value:number|unknown[])=>Array.isArray(value)?value.length:value;
const errorMessage=(error:unknown)=>error instanceof Error?error.message:String(error);
export function musicBrainzSource(url:string){
  try{const parsed=new URL(url);return parsed.protocol==='https:'&&parsed.hostname==='musicbrainz.org'&&!parsed.username&&!parsed.password&&!parsed.port?parsed.href:null;}catch{return null;}
}
function names(credits:Credit[],role:string){return credits.filter(value=>value.role===role).map(value=>value.name).join(' · ')||'없음';}
const roleLabels:Record<string,string>={primary:'곡 아티스트',album:'앨범 아티스트',featured:'피처링',composer:'작곡',lyricist:'작사',remixer:'리믹스',conductor:'지휘'};
function afterCredits(proposal:Proposal){
  const changedRoles=new Set(proposal.credits.map(credit=>credit.role));
  return [...proposal.before.filter(credit=>!changedRoles.has(credit.role)),...proposal.credits];
}
function sourceLabel(url:string){
  const kind=new URL(url).pathname.split('/')[1];
  return {release:'발매',recording:'녹음',work:'작품',artist:'아티스트'}[kind]||'출처';
}
export function musicBrainzReleaseId(value:string){
  const uuid='[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}',text=value.trim();
  const match=new RegExp(`^(?:(${uuid})|https://musicbrainz\\.org/release/(${uuid}))$`).exec(text);
  return match?(match[1]||match[2]).toLowerCase():null;
}

export default function ArtistResolve({api,artist,done}:{api:Api;artist:ArtistRef;done:()=>void}){
  const [open,setOpen]=useState(false),[preview,setPreview]=useState<Preview|null>(null),[phase,setPhase]=useState<'idle'|'checking'|'saving'>('idle'),[error,setError]=useState('');
  const [releaseSource,setReleaseSource]=useState(''),[sourceError,setSourceError]=useState('');
  const dialog=useRef<HTMLElement>(null),request=useRef<AbortController|null>(null),generation=useRef(0),saving=useRef(false),trigger=useRef<HTMLButtonElement>(null);
  useEffect(()=>{
    generation.current++;request.current?.abort();saving.current=false;setOpen(false);setPreview(null);setPhase('idle');setError('');setReleaseSource('');setSourceError('');
    return()=>{generation.current++;request.current?.abort();};
  },[api,artist.id]);
  function close(){
    if(saving.current)return;
    generation.current++;request.current?.abort();setOpen(false);setPhase('idle');setPreview(null);setError('');setReleaseSource('');setSourceError('');
  }
  useEffect(()=>{
    if(!open)return;
    const previous=document.activeElement as HTMLElement|null;
    dialog.current?.querySelector<HTMLButtonElement>('button')?.focus();
    const key=(event:KeyboardEvent)=>{
      if(event.key==='Escape'&&!saving.current){event.preventDefault();close();}
      if(event.key==='Tab'){
        const nodes=Array.from(dialog.current?.querySelectorAll<HTMLElement>('button:not(:disabled),a[href],input:not(:disabled),details>summary')||[]).filter(element=>element.getClientRects().length>0);
        const first=nodes[0],last=nodes.at(-1);
        if(!first){event.preventDefault();dialog.current?.focus();}
        else if(event.shiftKey&&document.activeElement===first){event.preventDefault();last?.focus();}
        else if(!event.shiftKey&&document.activeElement===last){event.preventDefault();first.focus();}
      }
    };
    document.addEventListener('keydown',key);
    return()=>{document.removeEventListener('keydown',key);if(previous?.isConnected)previous.focus();else trigger.current?.focus();};
  },[open]);
  async function show(releaseId?:string){
    if(!artist.id||saving.current)return;
    request.current?.abort();const abort=new AbortController(),current=++generation.current;request.current=abort;
    setOpen(true);setPreview(null);setError('');setSourceError('');setPhase('checking');
    try{
      const result=await api<Preview>(`/browse/artists/${encodeURIComponent(artist.id)}/resolve`,'POST',releaseId?{release_id:releaseId}:{},{signal:abort.signal});
      if(current===generation.current&&!abort.signal.aborted){
        if(result.artist_id!==artist.id)throw new Error('확인 결과의 아티스트가 일치하지 않습니다. 다시 확인하세요.');
        setPreview(result);
      }
    }catch(error){if(current===generation.current&&!abort.signal.aborted)setError(errorMessage(error));}
    finally{if(current===generation.current&&!abort.signal.aborted)setPhase('idle');}
  }
  async function apply(){
    if(!preview?.token||!preview.proposals.length||phase!=='idle'||saving.current||preview.artist_id!==artist.id)return;
    request.current?.abort();const abort=new AbortController(),current=++generation.current;request.current=abort;saving.current=true;setPhase('saving');setError('');
    try{
      await api<{changed:number;unresolved:number|unknown[]}>(`/browse/artists/${encodeURIComponent(artist.id||'')}/resolve/apply`,'POST',{token:preview.token},{signal:abort.signal});
      if(current===generation.current&&!abort.signal.aborted){setOpen(false);setPreview(null);done();}
    }catch(error){if(current===generation.current&&!abort.signal.aborted)setError(errorMessage(error));}
    finally{if(current===generation.current&&!abort.signal.aborted){saving.current=false;setPhase('idle');}}
  }
  return <><button ref={trigger} disabled={!artist.id} onClick={()=>void show()} title="이름을 구분자로 나누지 않고, 일치한 MusicBrainz 녹음·발매·작품 정보에서 참여자와 역할을 확인합니다."><Search size={17}/>참여 정보 확인</button>
    {open&&<div className="artist-resolve-backdrop" onClick={close}><section ref={dialog} className="artist-resolve-modal" role="dialog" aria-modal="true" aria-labelledby="artist-resolve-title" aria-describedby="artist-resolve-description" aria-busy={phase!=='idle'} tabIndex={-1} onClick={event=>event.stopPropagation()}>
      <header><h2 id="artist-resolve-title">참여 정보 확인</h2><button aria-label="닫기" disabled={phase==='saving'} onClick={close}><X size={20}/></button></header>
      <p className="artist-resolve-name" title={artist.name}>{artist.name}</p>
      <p id="artist-resolve-description" className="small muted">일치한 MusicBrainz 녹음·발매·작품 정보의 참여자와 역할만 제안합니다. 이름의 구분자는 분리 기준으로 사용하지 않으며, 원본 파일과 수동으로 입력한 참여 정보는 유지됩니다.</p>
      {phase==='checking'&&<p role="status">곡·앨범 참여 정보를 확인하는 중… 여러 앨범은 최대 2분 정도 걸릴 수 있습니다.</p>}
      {preview&&<>
        <p role="status">{preview.tracks}곡 중 변경 제안 {preview.proposals.length}곡 · 확인하지 못한 곡 {count(preview.unresolved)}곡</p>
        {!preview.proposals.length&&<p>적용할 변경 제안이 없습니다. 참여 정보를 확인하지 못한 곡은 그대로 유지됩니다.</p>}
        <div className="artist-resolve-proposals">{preview.proposals.map(proposal=>{
          const urls=[...new Set((proposal.evidence.source_urls||[]).map(musicBrainzSource).filter((value):value is string=>!!value))];
          const after=afterCredits(proposal),presentRoles=new Set([...proposal.before,...proposal.credits].map(credit=>credit.role));
          const roles=['primary','album',...Object.keys(roleLabels).filter(role=>role!=='primary'&&role!=='album'&&presentRoles.has(role)),...[...presentRoles].filter(role=>!(role in roleLabels))];
          return <article key={proposal.asset_id} className="artist-resolve-track">
            <h3 title={proposal.title}>{proposal.title}</h3>
            {(proposal.evidence.title_matches===false||proposal.evidence.album_matches===false)&&<div className="artist-resolve-mismatch"><p className="notice">파일의 제목과 다른 발매 정보입니다. 곡 순서·길이와 참여자를 확인한 뒤 적용하세요.</p><dl><dt>발매 정보의 곡 제목</dt><dd>{proposal.evidence.source_title||'없음'}</dd><dt>발매 정보의 앨범 제목</dt><dd>{proposal.evidence.source_album||'없음'}</dd></dl></div>}
            <div className="artist-resolve-comparison">{[{label:'현재',credits:proposal.before},{label:'적용 후',credits:after}].map(column=><div key={column.label}><h4>{column.label}</h4><dl>{roles.map(role=><div key={role}><dt>{roleLabels[role]||role}</dt><dd>{names(column.credits,role)}</dd></div>)}</dl></div>)}</div>
            {!!urls.length&&<div className="artist-resolve-sources">{urls.map(url=><a key={url} href={url} target="_blank" rel="noopener noreferrer"><ExternalLink size={14}/>MusicBrainz {sourceLabel(url)} 정보</a>)}</div>}
          </article>;
        })}</div>
      </>}
      {error&&<p className="notice error" role="alert">{error}</p>}
      {(preview||error)&&<details className="artist-resolve-manual"><summary>발매 정보 직접 지정</summary><p className="small muted">MusicBrainz 발매 ID 또는 발매 페이지 URL을 입력하고 참여 정보를 다시 확인하세요.</p><form onSubmit={event=>{event.preventDefault();const id=musicBrainzReleaseId(releaseSource);if(!id){setSourceError('MusicBrainz 발매 ID 또는 https://musicbrainz.org/release/발매ID 형식의 URL을 입력하세요.');return;}void show(id);}}><label>MusicBrainz 발매 ID 또는 URL<input value={releaseSource} disabled={phase!=='idle'} onChange={event=>{setReleaseSource(event.target.value);setSourceError('');}} autoComplete="off" spellCheck={false}/></label>{sourceError&&<p className="notice error" role="alert">{sourceError}</p>}<button type="submit" disabled={phase!=='idle'||!releaseSource.trim()}>지정한 발매 정보 확인</button></form></details>}
      {phase==='saving'&&<p role="status">확인한 참여 정보를 적용하는 중…</p>}
      <footer><button disabled={phase==='saving'} onClick={close}>{phase==='checking'?'확인 취소':'취소'}</button>{error&&phase==='idle'&&!preview&&<button onClick={()=>void show()}>다시 확인</button>}<button className="primary" disabled={phase!=='idle'||!preview?.token||!preview.proposals.length} onClick={()=>void apply()}>확인한 변경 적용</button></footer>
    </section></div>}
  </>;
}
