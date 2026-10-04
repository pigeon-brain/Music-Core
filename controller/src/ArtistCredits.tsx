import {useEffect, useState} from 'react';
import type {Api} from './playback/types';
import type {ArtistRef} from './ArtistBrowser';
import {suggestArtistSplit} from './ArtistSplit';

type Credit = {id?: string; name: string; role: 'primary'|'featured'|'album'|'composer'|'lyricist'|'remixer'|'conductor'; musicbrainz_id: string|null};
type Credits = {version: number; manual: boolean; artist_credits: Credit[]; artist_credit_issues: string[]; artist_evidence?: {source_urls:string[]}};
const roles = {primary: '곡 아티스트', featured: '피처링', album: '앨범 아티스트', composer: '작곡가', lyricist:'작사가', remixer:'리믹서', conductor:'지휘자'};

export default function ArtistCredits({api, assetId, admin, open, changed}: {
  api: Api; assetId: string; admin: boolean; open: (artist: ArtistRef) => void; changed: () => void;
}) {
  const [data, setData] = useState<Credits|null>(null), [draft, setDraft] = useState<Credit[]|null>(null);
  const [error, setError] = useState(''), [busy, setBusy] = useState(false);
  useEffect(() => {
    const abort = new AbortController();
    void api<Credits>(`/assets/${assetId}/artists`, 'GET', undefined, {signal: abort.signal})
      .then(value => {if (!abort.signal.aborted) setData(value);})
      .catch(e => {if (!abort.signal.aborted) setError(e.message);});
    return () => abort.abort();
  }, [api, assetId]);
  async function save(credits: Credit[]|null) {
    if (!data) return;
    setBusy(true); setError('');
    try {
      const value = await api<Credits>(`/assets/${assetId}/artists`, 'PUT', {expected_version: data.version,
        credits: credits?.map(({name, role, musicbrainz_id}) => ({name, role, musicbrainz_id: musicbrainz_id?.trim() || null})) ?? null});
      setData(value); setDraft(null); changed();
    } catch(e) {setError(e instanceof Error ? e.message : String(e));}
    finally {setBusy(false);}
  }
  const field = (index: number, change: Partial<Credit>) => setDraft(rows => rows!.map((r, i) => i === index ? {...r, ...change} : r));
  async function resetEvidence() {
    if(!data)return;setBusy(true);setError('');
    try {setData(await api<Credits>(`/assets/${assetId}/artist-evidence`,'DELETE',{expected_version:data.version}));changed();}
    catch(e){setError(e instanceof Error?e.message:String(e));}finally{setBusy(false);}
  }
  return <section className="artist-credits"><h3>참여 아티스트</h3>
    {error && <p className="notice error" role="alert">{error}</p>}
    {!data && !error && <p>불러오는 중…</p>}
    {data && <>
      <div className="credit-links">{data.artist_credits.map((c, i) => <div key={`${c.role}:${i}`}>
        <span className="muted">{roles[c.role]}</span> <button onClick={() => open({id: c.id, name: c.name})}>{c.name}</button>
      </div>)}</div>
      {!data.artist_credits.length && <p>등록된 아티스트 없음</p>}
      {data.artist_credit_issues.length > 0 && <p className="small">이름과 MusicBrainz ID의 개수 또는 형식이 맞지 않아 ID 연결을 보류했습니다.</p>}
      {admin && draft === null && <button onClick={() => setDraft(data.artist_credits.map(c => ({...c})))}>참여자 수정</button>}
      {draft !== null && <div>
        <p className="small">한 행에 한 명을 입력합니다. 분리 버튼으로 묶인 이름을 나눈 뒤 확인하고 저장하세요. 원본 태그는 그대로 둡니다.</p>
        {draft.map((c, i) => <fieldset className="credit-editor" key={i} disabled={busy}><legend>참여자 {i+1}</legend>
          <input aria-label={`참여자 ${i+1} 이름`} value={c.name} onChange={e => field(i, {name: e.target.value})}/>
          <select aria-label={`참여자 ${i+1} 역할`} value={c.role} onChange={e => field(i, {role: e.target.value as Credit['role']})}>
            {Object.entries(roles).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
          </select>
          <input aria-label={`참여자 ${i+1} MusicBrainz ID`} placeholder="MusicBrainz ID (선택)" value={c.musicbrainz_id || ''} onChange={e => field(i, {musicbrainz_id: e.target.value})}/>
          <div className="row"><button disabled={suggestArtistSplit(c.name).length<2} onClick={()=>setDraft(rows=>rows!.flatMap((r,n)=>n===i?suggestArtistSplit(r.name).map(name=>({...r,name,musicbrainz_id:null})): [r]))}>이름 분리</button><button disabled={!i} onClick={() => setDraft(rows => {const next = [...rows!]; [next[i-1], next[i]] = [next[i], next[i-1]]; return next;})}>위로</button>
            <button onClick={() => setDraft(rows => rows!.filter((_, n) => n !== i))}>제거</button></div>
        </fieldset>)}
        <div className="row"><button disabled={busy || draft.length >= 100} onClick={() => setDraft([...draft, {name: '', role: 'primary', musicbrainz_id: null}])}>참여자 추가</button>
          <button className="primary" disabled={busy} onClick={() => void save(draft)}>참여자 저장</button>
          <button disabled={busy} onClick={() => setDraft(null)}>취소</button></div>
      </div>}
      {admin && data.manual && <button disabled={busy} onClick={() => {if (confirm('수동으로 지정한 참여자를 지우고 자동 해석으로 돌아갈까요?')) void save(null);}}>자동 해석으로 되돌리기</button>}
      {admin&&data.artist_evidence&&<button disabled={busy} onClick={()=>{if(confirm('온라인 근거로 적용한 정보를 지울까요? 원본 태그와 수동 수정은 보존됩니다.'))void resetEvidence();}}>온라인 정보 적용 취소</button>}
      <p className="small muted">{data.manual ? 'Core에서 지정한 참여자' : data.artist_evidence ? '녹음·발매 정보에서 확인한 참여자' : '파일 태그에서 읽은 참여자'}</p>
    </>}
  </section>;
}
