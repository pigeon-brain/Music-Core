import {useState,useEffect,useRef} from 'react';
import {Split, X} from 'lucide-react';
import type {Api} from './playback/types';
import type {ArtistRef} from './ArtistBrowser';
import './artistSplit.css';

export function suggestArtistSplit(name:string, separator='auto') {
  const parts=separator==='auto'?name.split(/;\s+|\s+&\s+|,\s+|\s+(?:with|feat\.?|ft\.?|featuring)\s+/i):name.split(separator);
  return [...new Set(parts.map(v=>v.trim()).filter(Boolean))];
}
type Preview={tracks:number;names:string[];revision:string};
export default function ArtistSplit({api,artist,done}:{api:Api;artist:ArtistRef;done:(artists:ArtistRef[])=>void}) {
  const [open,setOpen]=useState(false),[preview,setPreview]=useState<Preview|null>(null),[names,setNames]=useState(''),[separator,setSeparator]=useState('auto');
  const [busy,setBusy]=useState(false),[error,setError]=useState('');
  const dialog=useRef<HTMLElement>(null);
  useEffect(()=>{
    if(!open)return;
    const previous=document.activeElement as HTMLElement|null;
    dialog.current?.querySelector<HTMLButtonElement>('button')?.focus();
    const key=(e:KeyboardEvent)=>{
      if(e.key==='Escape'&&!busy){e.preventDefault();setOpen(false);}
      if(e.key==='Tab'){
        const nodes=Array.from(dialog.current?.querySelectorAll<HTMLElement>('button:not(:disabled),select:not(:disabled),textarea:not(:disabled)')||[]);
        const first=nodes[0],last=nodes.at(-1);
        if(e.shiftKey&&document.activeElement===first){e.preventDefault();last?.focus();}
        else if(!e.shiftKey&&document.activeElement===last){e.preventDefault();first?.focus();}
      }
    };
    document.addEventListener('keydown',key);return()=>{document.removeEventListener('keydown',key);previous?.focus();};
  },[open,busy]);
  async function show(){
    setOpen(true);setBusy(true);setError('');setPreview(null);setSeparator('auto');setNames(suggestArtistSplit(artist.name).join('\n'));
    try{setPreview(await api<Preview>(`/browse/artists/${artist.id}/split`));}catch(e){setError(e instanceof Error?e.message:String(e));}finally{setBusy(false);}
  }
  async function save(){
    if(!preview)return;
    setBusy(true);setError('');
    try{const result=await api<{artists:ArtistRef[]}>(`/browse/artists/${artist.id}/split`,'POST',{expected_revision:preview.revision,names:names.split('\n').map(v=>v.trim()).filter(Boolean)});setOpen(false);done(result.artists);}
    catch(e){setError(e instanceof Error?e.message:String(e));}finally{setBusy(false);}
  }
  return <><button onClick={()=>void show()}><Split size={17}/>아티스트 분리</button>{open&&<div className="artist-split-backdrop" onClick={()=>{if(!busy)setOpen(false);}}><section ref={dialog} className="artist-split-modal" role="dialog" aria-modal="true" aria-labelledby="artist-split-title" onClick={e=>e.stopPropagation()}>
    <header className="row"><h2 id="artist-split-title">아티스트 분리</h2><button aria-label="닫기" disabled={busy} onClick={()=>setOpen(false)}><X size={20}/></button></header>
    <p>{artist.name}</p>{preview&&<p>이 아티스트가 등록된 {preview.tracks}곡에 적용합니다.</p>}
    <label>구분자<select value={separator} disabled={busy} onChange={e=>{setSeparator(e.target.value);setNames(suggestArtistSplit(artist.name,e.target.value).join('\n'));}}><option value="auto">쉼표 · 세미콜론 · &amp; · with · feat.</option><option value=";">세미콜론 ;</option><option value=",">쉼표 ,</option><option value="&">&amp;</option><option value="/">슬래시 /</option></select></label>
    <label>분리할 이름 <span className="small muted">한 줄에 한 명</span><textarea rows={6} value={names} disabled={busy} onChange={e=>setNames(e.target.value)}/></label>
    <p className="small muted">곡·앨범 아티스트의 역할은 유지됩니다. 원본 파일은 수정하지 않습니다.</p>
    {error&&<p className="notice error" role="alert">{error}</p>}
    <div className="row"><button disabled={busy} onClick={()=>setOpen(false)}>취소</button><button className="primary" disabled={busy||!preview||names.split('\n').filter(v=>v.trim()).length<2} onClick={()=>void save()}>{busy?'처리 중…':'분리 적용'}</button></div>
  </section></div>}</>;
}
