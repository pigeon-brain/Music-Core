import {useState,useEffect,useRef} from 'react';
import {Split, X} from 'lucide-react';
import type {Api} from './playback/types';
import type {ArtistRef} from './ArtistBrowser';
import './artistSplit.css';

export function suggestArtistSplit(name:string, separator='auto') {
  const pairs:Record<string,string>={'(':')','（':'）','[':']','［':'］','{':'}','｛':'｝','「':'」','『':'』','【':'】','〈':'〉','《':'》'};
  const closes=new Set(Object.values(pairs)),stack:string[]=[],parts:string[]=[];
  let start=0;
  for(let i=0;i<name.length;i++){
    const char=name[i];
    if(pairs[char]){stack.push(pairs[char]);continue;}
    if(closes.has(char)){if(stack.pop()!==char)return name.trim()?[name.trim()]:[];continue;}
    if(stack.length)continue;
    const match=separator==='auto'?/^(?:、|[;；]\s+|\s+(?:(?:feat|ft)\.\s*|(?:feat|ft|featuring)\s+))/i.exec(name.slice(i))?.[0]
      :separator&&name.startsWith(separator,i)?separator:undefined;
    if(match){parts.push(name.slice(start,i));i+=match.length-1;start=i+1;}
  }
  if(stack.length)return name.trim()?[name.trim()]:[];
  parts.push(name.slice(start));
  if(separator==='auto'&&parts.some(value=>!value.trim()))return name.trim()?[name.trim()]:[];
  return [...new Set(parts.map(v=>v.trim()).filter(Boolean))];
}
type Preview={tracks:number;names:string[];revision:string};
export default function ArtistSplit({api,artist,done}:{api:Api;artist:ArtistRef;done:(artists:ArtistRef[])=>void}) {
  const [open,setOpen]=useState(false),[preview,setPreview]=useState<Preview|null>(null),[names,setNames]=useState(''),[separator,setSeparator]=useState('auto');
  const [busy,setBusy]=useState(false),[error,setError]=useState('');
  const dialog=useRef<HTMLElement>(null),request=useRef<AbortController|null>(null),generation=useRef(0),saving=useRef(false);
  useEffect(()=>{generation.current++;request.current?.abort();saving.current=false;setOpen(false);setBusy(false);setError('');setPreview(null);return()=>{generation.current++;request.current?.abort();};},[api,artist.id]);
  function close(){if(saving.current)return;generation.current++;request.current?.abort();setOpen(false);setBusy(false);}
  useEffect(()=>{
    if(!open)return;
    const previous=document.activeElement as HTMLElement|null;
    dialog.current?.querySelector<HTMLButtonElement>('button')?.focus();
    const key=(e:KeyboardEvent)=>{
      if(e.key==='Escape'&&!saving.current){e.preventDefault();close();}
      if(e.key==='Tab'){
        const nodes=Array.from(dialog.current?.querySelectorAll<HTMLElement>('button:not(:disabled),select:not(:disabled),textarea:not(:disabled)')||[]);
        const first=nodes[0],last=nodes.at(-1);
        if(e.shiftKey&&document.activeElement===first){e.preventDefault();last?.focus();}
        else if(!e.shiftKey&&document.activeElement===last){e.preventDefault();first?.focus();}
      }
    };
    document.addEventListener('keydown',key);return()=>{document.removeEventListener('keydown',key);previous?.focus();};
  },[open]);
  async function show(){
    request.current?.abort();const abort=new AbortController();request.current=abort;const current=++generation.current;
    setOpen(true);setBusy(true);setError('');setPreview(null);setSeparator('auto');setNames(suggestArtistSplit(artist.name).join('\n'));
    try{const value=await api<Preview>(`/browse/artists/${encodeURIComponent(artist.id||'')}/split`,'GET',undefined,{signal:abort.signal});if(current===generation.current&&!abort.signal.aborted)setPreview(value);}
    catch(e){if(current===generation.current&&!abort.signal.aborted)setError(e instanceof Error?e.message:String(e));}
    finally{if(current===generation.current&&!abort.signal.aborted)setBusy(false);}
  }
  async function save(){
    if(!preview)return;
    request.current?.abort();const abort=new AbortController();request.current=abort;const current=++generation.current;saving.current=true;setBusy(true);setError('');
    try{const result=await api<{artists:ArtistRef[]}>(`/browse/artists/${encodeURIComponent(artist.id||'')}/split`,'POST',{expected_revision:preview.revision,names:names.split('\n').map(v=>v.trim()).filter(Boolean)}, {signal:abort.signal});if(current===generation.current&&!abort.signal.aborted){setOpen(false);done(result.artists);}}
    catch(e){if(current===generation.current&&!abort.signal.aborted)setError(e instanceof Error?e.message:String(e));}
    finally{if(current===generation.current&&!abort.signal.aborted){saving.current=false;setBusy(false);}}
  }
  return <><button onClick={()=>void show()}><Split size={17}/>아티스트 분리</button>{open&&<div className="artist-split-backdrop" onClick={close}><section ref={dialog} className="artist-split-modal" role="dialog" aria-modal="true" aria-labelledby="artist-split-title" onClick={e=>e.stopPropagation()}>
    <header className="row"><h2 id="artist-split-title">아티스트 분리</h2><button aria-label="닫기" disabled={saving.current} onClick={close}><X size={20}/></button></header>
    <p className="artist-split-original" title={artist.name}>{artist.name}</p>{preview&&<p>이 아티스트가 등록된 {preview.tracks}곡에 적용합니다.</p>}
    <label>구분자<select aria-label="구분자" value={separator} disabled={busy} onChange={e=>{setSeparator(e.target.value);setNames(suggestArtistSplit(artist.name,e.target.value).join('\n'));}}><option value="auto">일본어 쉼표 、 · 세미콜론 · feat.</option><option value=";">세미콜론 ;</option><option value=",">쉼표 ,</option><option value="、">일본어 쉼표 、</option><option value="，">전각 쉼표 ，</option><option value="&">&amp;</option><option value="/">슬래시 /</option></select></label>
    <label>분리할 이름 <span className="small muted">한 줄에 한 명</span><textarea rows={6} value={names} disabled={busy} onChange={e=>setNames(e.target.value)}/></label>
    <p className="small muted">괄호 안 표기는 함께 유지됩니다. 곡·앨범 아티스트의 역할은 유지되며 원본 파일은 수정하지 않습니다.</p>
    {error&&<p className="notice error" role="alert">{error}</p>}
    <div className="row"><button disabled={saving.current} onClick={close}>취소</button><button className="primary" disabled={busy||!preview||new Set(names.split('\n').map(v=>v.trim()).filter(Boolean)).size<2} onClick={()=>void save()}>{busy?'처리 중…':'분리 적용'}</button></div>
  </section></div>}</>;
}
