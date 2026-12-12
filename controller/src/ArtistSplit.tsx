import {useState,useEffect,useRef} from 'react';
import {Split, X} from 'lucide-react';
import ListPagination from './ListPagination';
import ArtistDialog from './ArtistDialog';
import {CoreApiError} from './api/client';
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
      :separator&&(name.startsWith(separator,i)||(separator==='&'&&char==='＆'))?separator:undefined;
    if(match){parts.push(name.slice(start,i));i+=match.length-1;start=i+1;}
  }
  if(stack.length)return name.trim()?[name.trim()]:[];
  parts.push(name.slice(start));
  if(separator==='auto'&&parts.some(value=>!value.trim()))return name.trim()?[name.trim()]:[];
  return [...new Set(parts.map(v=>v.trim()).filter(Boolean))];
}
type SplitSource = {tracks: number; names: string[]; revision: string};
type Credit = {name: string; role: string; musicbrainz_id?: string | null};
type SplitPreview = {
  total: number;
  page_size: number;
  preview_revision: string;
  items: {id: string; title?: string; manual: boolean; before: Credit[]; after: Credit[]}[];
};
const roleLabels: Record<string, string> = {
  primary: '주 아티스트', featured: '피처링', album: '앨범 아티스트', composer: '작곡',
  lyricist: '작사', remixer: '리믹스', conductor: '지휘',
};
export function SplitCredits({label, credits}: {label: string; credits: Credit[]}) {
  return <div><strong>{label}</strong><ul>{credits.map((credit, index) =>
    <li key={index}>{roleLabels[credit.role] || credit.role} · {credit.name}
      {credit.musicbrainz_id && <small>MusicBrainz ID {credit.musicbrainz_id}</small>}
    </li>)}</ul></div>;
}
export default function ArtistSplit({api,artist,done}:{api:Api;artist:ArtistRef;done:(artists:ArtistRef[])=>void}) {
  const [open,setOpen]=useState(false),[source,setSource]=useState<SplitSource|null>(null),[names,setNames]=useState(''),[separator,setSeparator]=useState('auto');
  const [preview, setPreview] = useState<SplitPreview | null>(null);
  const [offset, setOffset] = useState(0);
  const endpoint = `/browse/artists/${encodeURIComponent(artist.id || '')}`;
  const splitNames = names.split('\n').map(value => value.trim()).filter(Boolean);
  const validNames = splitNames.length >= 2 && splitNames.length <= 30 &&
    new Set(splitNames).size === splitNames.length;
  const [busy,setBusy]=useState(false),[error,setError]=useState('');
  const trigger=useRef<HTMLButtonElement>(null),request=useRef<AbortController|null>(null),generation=useRef(0),saving=useRef(false);
  useEffect(()=>{generation.current++;request.current?.abort();saving.current=false;setOpen(false);setBusy(false);setError('');setSource(null);setPreview(null);return()=>{generation.current++;request.current?.abort();};},[api,artist.id]);
  function close(){if(saving.current)return;generation.current++;request.current?.abort();setOpen(false);setBusy(false);}
  async function loadSource(){
    request.current?.abort();const abort=new AbortController();request.current=abort;const current=++generation.current;
    setBusy(true);setError('');setSource(null);setPreview(null);setOffset(0);
    try{const value=await api<SplitSource>(`${endpoint}/split`,'GET',undefined,{signal:abort.signal});if(current===generation.current&&!abort.signal.aborted)setSource(value);}
    catch(e){if(current===generation.current&&!abort.signal.aborted)setError(e instanceof Error?e.message:String(e));}
    finally{if(current===generation.current&&!abort.signal.aborted)setBusy(false);}
  }
  function show(){
    setOpen(true);setSeparator('auto');setNames(suggestArtistSplit(artist.name).join('\n'));
    void loadSource();
  }
  function handleEditError(error: unknown) {
    setPreview(null);
    if (error instanceof CoreApiError && error.status === 409) {
      setSource(null);
      setError('분리 대상이나 참여자 정보가 변경됐습니다. 입력한 이름은 유지됩니다. 대상 곡을 다시 불러오고 변경안을 확인하세요.');
    } else {
      setError(error instanceof Error ? error.message : String(error));
    }
  }
  async function review(nextOffset: number) {
    if (!source || busy || !validNames) return;
    request.current?.abort();
    const abort = new AbortController();
    request.current = abort;
    const current = ++generation.current;
    setBusy(true);
    setError('');
    try {
      const value = await api<SplitPreview>(`${endpoint}/split-preview?offset=${nextOffset}`, 'POST', {
        expected_revision: source.revision,
        names: splitNames,
        ...(preview ? {preview_revision: preview.preview_revision} : {}),
      }, {signal: abort.signal});
      if (current === generation.current && !abort.signal.aborted) {
        setPreview(value);
        setOffset(nextOffset);
      }
    } catch (e) {
      if (current === generation.current && !abort.signal.aborted) {
        handleEditError(e);
      }
    } finally {
      if (current === generation.current && !abort.signal.aborted) setBusy(false);
    }
  }
  async function save(){
    if(!source||!preview||busy||saving.current)return;
    request.current?.abort();const abort=new AbortController();request.current=abort;const current=++generation.current;saving.current=true;setBusy(true);setError('');
    try{const result=await api<{artists:ArtistRef[]}>(`${endpoint}/split`,'POST',{expected_revision:source.revision,preview_revision:preview.preview_revision,names:splitNames}, {signal:abort.signal});if(current===generation.current&&!abort.signal.aborted){setOpen(false);done(result.artists);}}
    catch(e){if(current===generation.current&&!abort.signal.aborted)handleEditError(e);}
    finally{if(current===generation.current&&!abort.signal.aborted){saving.current=false;setBusy(false);}}
  }
  return <><button ref={trigger} onClick={show}><Split size={17}/>아티스트 분리</button>{open&&<ArtistDialog className="artist-split-modal" titleId="artist-split-title" opener={trigger} saving={saving.current} close={close}>
    <header className="row"><h2 id="artist-split-title">아티스트 분리</h2><button aria-label="닫기" disabled={saving.current} onClick={close}><X size={20}/></button></header>
    <p className="artist-split-original" title={artist.name}>{artist.name}</p>{source&&<p>분리 대상 {source.tracks.toLocaleString()}곡</p>}
    <label>구분자<select aria-label="구분자" value={separator} disabled={busy} onChange={e=>{setPreview(null);if(source)setError('');setSeparator(e.target.value);setNames(suggestArtistSplit(artist.name,e.target.value).join('\n'));}}><option value="auto">일본어 쉼표 、 · 세미콜론 · feat.</option><option value=";">세미콜론 ;</option><option value=",">쉼표 ,</option><option value="、">일본어 쉼표 、</option><option value="，">전각 쉼표 ，</option><option value="&">앰퍼샌드 &amp; · ＆</option><option value="/">슬래시 /</option></select></label>
    <label>분리할 이름 <span className="small muted">한 줄에 한 명</span><textarea rows={6} value={names} disabled={busy} onChange={e=>{setPreview(null);if(source)setError('');setNames(e.target.value);}}/></label>
    <p className="small muted">괄호 안 표기는 함께 유지됩니다. 곡·앨범 아티스트의 역할은 유지되며 원본 파일은 수정하지 않습니다.</p>
    {error&&<p className="notice error" role="alert">{error}</p>}
    {busy && (saving.current ? <p role="status" tabIndex={-1} data-save-status>아티스트 분리를 적용하는 중…</p> : <p role="status">처리 중…</p>)}
    <div className="row">
      <button disabled={saving.current} onClick={close}>취소</button>
      {!source && !busy && <button onClick={() => void loadSource()}>대상 곡 다시 불러오기</button>}
      <button disabled={busy || !source || !validNames} onClick={() => void review(0)}>변경 미리보기</button>
      <button className="primary" disabled={busy || !preview} onClick={() => void save()}>분리 적용</button>
    </div>
    {preview && <section className="artist-split-preview" aria-label="곡별 분리 미리보기">
      <h3>곡별 분리 미리보기</h3>
      <p className="small muted">분리 적용 시 대상 {preview.total.toLocaleString()}곡의 참여자 정보가 수동 지정됩니다.</p>
      <p className="small muted">다시 스캔해도 이 지정은 유지됩니다. 분리 전 수동 지정을 한 번에 복원하는 기능은 없으므로 기존 수동 지정이 포함된 곡을 먼저 확인하세요.</p>
      {preview.items.map(item => <article key={item.id}>
        <h4>{item.title || '제목 없음'}</h4>
        {item.manual && <p className="small muted">기존 수동 지정 포함</p>}
        <SplitCredits label="변경 전" credits={item.before}/>
        <SplitCredits label="변경 후" credits={item.after}/>
      </article>)}
      <ListPagination offset={offset} total={preview.total} size={preview.page_size}
        disabled={busy} change={page => void review(page)} label="분리 미리보기 페이지"/>
    </section>}

  </ArtistDialog>}</>;
}
