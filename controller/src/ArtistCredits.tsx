import {useEffect, useLayoutEffect, useRef, useState} from 'react';
import {CoreApiError} from './api/client';
import type {Api} from './playback/types';
import type {ArtistRef} from './ArtistBrowser';
import {suggestArtistSplit} from './ArtistSplit';
import {artistBadge, artistRefKey, musicBrainzSource, trackArtistCredits, type TrackCredit} from './trackArtistCredits';
import type {ArtistRole} from './types';

type Credit = TrackCredit & {musicbrainz_id: string|null; source?:string};
type Credits = {version: number; manual: boolean; artist_credits: Credit[]; artist_credit_issues: string[];
  artist_display?:string[]; album_artist_display?:string[]; artist_evidence?: {source_urls?:string[]}};
const roles = {primary: '곡 아티스트', featured: '피처링', album: '앨범 아티스트', composer: '작곡가', lyricist:'작사가', remixer:'리믹서', conductor:'지휘자'};
const sourceLabels: Record<string,string> = {
  artist_tag:'파일 태그', artists_tag:'파일 태그', featured_tag:'파일 태그', composer_tag:'파일 태그',
  split_tag:'태그 이름 자동 분리', identified_name:'이름으로 자동 연결', manual:'수동 지정', musicbrainz:'MusicBrainz',
};

function CreditLinks({credits,open,artistRoleEnabled}:{credits:(TrackCredit & {source?:string})[];open:(artist:ArtistRef,role?:ArtistRole)=>void;artistRoleEnabled:boolean}) {
  if (!credits.length) return <p>등록된 아티스트 없음</p>;
  return <div className="credit-links">{credits.map((credit,index) => {
    const badge=artistBadge(credit,credits);
    const role=artistRoleEnabled&&credit.id ? credit.role : undefined;
    const label=[credit.name,badge,role&&roles[role]].filter(Boolean).join(' · ');
    const source=credit.source&&Object.hasOwn(sourceLabels,credit.source)?sourceLabels[credit.source]:null;
    return <div key={`${artistRefKey(credit)}:${credit.role}:${index}`}><span className="muted">{roles[credit.role]}</span>{' '}
      <button aria-label={label} onClick={() => open(credit,role)}>{credit.name}{badge&&<small className="artist-identity">{badge}</small>}</button>
      {source&&<small className="credit-source muted">{source}</small>}
    </div>;
  })}</div>;
}

type ArtistCreditsProps = {
  api: Api; assetId: string; admin: boolean; open: (artist: ArtistRef, role?:ArtistRole) => void; changed: () => void;
  metadata?:Record<string,unknown>; artistRoleEnabled?:boolean;
};

export default function ArtistCredits(props: ArtistCreditsProps) {
  const {api, assetId, metadata, admin} = props;
  const metadataOnly = !!metadata;
  const [scope, setScope] = useState({api, assetId, metadataOnly, admin, generation: 0});
  if (scope.api !== api || scope.assetId !== assetId || scope.metadataOnly !== metadataOnly || scope.admin !== admin) {
    setScope({api, assetId, metadataOnly, admin, generation: scope.generation + 1});
    return null;
  }
  if (metadata) return <section className="artist-credits"><h3>참여 아티스트</h3>
    <CreditLinks credits={trackArtistCredits(metadata)} open={props.open} artistRoleEnabled={!!props.artistRoleEnabled}/>
  </section>;
  return <ArtistCreditsEditor key={scope.generation} {...props}/>;
}

function ArtistCreditsEditor({api, assetId, admin, open, changed, artistRoleEnabled=false}: ArtistCreditsProps) {
  const [data, setData] = useState<Credits|null>(null), [draft, setDraft] = useState<Credit[]|null>(null);
  const [error, setError] = useState(''), [busy, setBusy] = useState(false);
  const [review, setReview] = useState<'loading'|'ready'|'failed'|null>(null);
  const lifetime = useRef<AbortController|null>(null);
  const pending = useRef(false);
  const path = `/assets/${assetId}/artists`;
  useLayoutEffect(() => {
    const owner = new AbortController();
    lifetime.current = owner;
    return () => owner.abort();
  }, []);
  useEffect(() => {
    const signal = lifetime.current!.signal;
    void api<Credits>(path, 'GET', undefined, {signal})
      .then(value => {if (!signal.aborted) setData(value);})
      .catch(e => {if (!signal.aborted) setError(e instanceof Error ? e.message : String(e));});
  }, [api, path]);

  async function loadConflict(signal: AbortSignal) {
    setReview('loading');
    try {
      const value = await api<Credits>(path, 'GET', undefined, {signal});
      if (!signal.aborted) {
        setData(value);
        setReview('ready');
      }
    } catch {
      if (!signal.aborted) setReview('failed');
    }
  }

  async function mutate(operation: 'credits'|'evidence', credits: Credit[]|null = null) {
    const signal = lifetime.current?.signal;
    if (!admin || !data || !signal || signal.aborted || pending.current || review) return;
    pending.current = true;
    setBusy(true);
    setError('');
    try {
      const value = operation === 'credits'
        ? await api<Credits>(path, 'PUT', {expected_version: data.version,
          credits: credits?.map(({name, role, musicbrainz_id}) => ({name, role, musicbrainz_id: musicbrainz_id?.trim() || null})) ?? null})
        : await api<Credits>(`/assets/${assetId}/artist-evidence`, 'DELETE', {expected_version: data.version});
      if (signal.aborted) return;
      setData(value);
      if (operation === 'credits') setDraft(null);
      changed();
    } catch(e) {
      if (signal.aborted) return;
      if (e instanceof CoreApiError && e.status === 409) {
        setError('다른 화면 또는 재스캔에서 참여 아티스트가 바뀌었습니다. 최신 참여자를 확인한 뒤 다시 시도하세요.');
        await loadConflict(signal);
      } else {
        setError(e instanceof Error ? e.message : String(e));
      }
    } finally {
      pending.current = false;
      if (!signal.aborted) setBusy(false);
    }
  }
  const field = (index: number, change: Partial<Credit>) => setDraft(rows => rows!.map((r, i) => i === index ? {...r, ...change} : r));
  const writeBlocked = busy || review !== null;
  const originals=[['곡 아티스트',data?.artist_display],['앨범 아티스트',data?.album_artist_display]] as const;
  const hasOriginals=originals.some(([,names])=>names?.length);
  const evidenceUrls=new Set<string>();
  for(const source of data?.artist_evidence?.source_urls||[]){
    const url=musicBrainzSource(source);
    if(url)evidenceUrls.add(url);
  }
  return <section className="artist-credits"><h3>참여 아티스트</h3>
    {error && <p className="notice error" role="alert">{error}</p>}
    {review === 'loading' && <p role="status">최신 참여자를 불러오는 중…</p>}
    {review === 'failed' && <button onClick={() => {
      const signal = lifetime.current?.signal;
      if (signal && !signal.aborted) void loadConflict(signal);
    }}>최신 참여자 다시 불러오기</button>}
    {!data && !error && <p>불러오는 중…</p>}
    {data && <>
      {review === 'ready' && <h4>현재 저장된 참여자</h4>}
      <CreditLinks credits={data.artist_credits} open={open} artistRoleEnabled={artistRoleEnabled}/>
      {review === 'ready' && <div className="notice"><p>아래에 작성 중인 초안을 그대로 보관했습니다. 현재 저장된 참여자와 비교하고 필요한 내용을 반영하세요.</p><button onClick={() => {setReview(null);setError('');}}>최신 참여자 확인 완료</button></div>}
      {(hasOriginals||evidenceUrls.size>0)&&<details className="credit-evidence">
        <summary>원본 태그와 연결 근거</summary>
        {hasOriginals&&<dl>{originals.map(([label,names])=>names?.length?<div key={label}><dt>{label}</dt><dd>{names.join(' · ')}</dd></div>:null)}</dl>}
        {evidenceUrls.size>0&&<ul>{[...evidenceUrls].map((url,i)=><li key={url}>
          <a href={url} target="_blank" rel="noopener noreferrer">MusicBrainz 근거 {i+1}</a>
        </li>)}</ul>}
      </details>}
      {data.artist_credit_issues.length > 0 && <p className="small">태그에 빈 칸이 있거나 이름과 ID가 맞지 않아 MusicBrainz 연결을 보류했습니다.</p>}
      {admin && draft === null && <button disabled={writeBlocked} onClick={() => setDraft(data.artist_credits.map(c => ({...c})))}>참여자 수정</button>}
      {draft !== null && <div>
        {review && <h4>작성 중인 초안</h4>}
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
          <button className="primary" disabled={writeBlocked} onClick={() => void mutate('credits', draft)}>참여자 저장</button>
          <button disabled={busy} onClick={() => setDraft(null)}>취소</button></div>
      </div>}
      {admin && data.manual && <button disabled={writeBlocked} onClick={() => {if (confirm('수동으로 지정한 참여자를 지우고 자동 해석으로 돌아갈까요?')) void mutate('credits');}}>자동 해석으로 되돌리기</button>}
      {admin&&data.artist_evidence&&<button disabled={writeBlocked} onClick={()=>{if(confirm('온라인 근거로 적용한 정보를 지울까요? 원본 태그와 수동 수정은 보존됩니다.'))void mutate('evidence');}}>온라인 정보 적용 취소</button>}
      <p className="small muted">{data.manual ? 'Core에서 지정한 참여자' : data.artist_evidence ? '녹음·발매 정보에서 확인한 참여자' : '파일 태그에서 읽은 참여자'}</p>
      {admin && data.manual && <p className="small muted">수동 지정은 다시 스캔해도 유지됩니다. 자동 해석으로 되돌리기는 이전 수동 편집을 복원하는 기능이 아닙니다.</p>}
    </>}
  </section>;
}
