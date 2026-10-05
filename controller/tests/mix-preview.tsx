// Actual product components with deterministic catalog/API/playback fixtures.
import React, {useCallback, useRef, useState} from 'react';
import {createRoot} from 'react-dom/client';
import RandomMixView from '../src/RandomMixView';
import DiscoveryView from '../src/DiscoveryView';
import {rulePredicate} from '../src/api/localRules';
import type {Api} from '../src/playback/types';
import type {PlaybackClient} from '../src/playback/usePlayback';
import type {Rule, Track} from '../src/types';
import '../src/style.css';

const track = (id: string, album: string, title: string, disc: number, number: number): Track => ({
  id, release_id: album, library_id: 'fixture', path: '', available: true, user_tags: {}, user_tags_version: 0,
  metadata: {title, album: `앨범 ${album}`, artist: [`아티스트 ${album}`], disc_number: disc, track_number: number},
});
const tracks = [
  track('a3', 'a', '다음 CD 첫 곡', 2, 1), track('a-off', 'a', '테마 (Off Vocal)', 1, 3),
  track('a2', 'a', '첫 CD 두 번째 곡', 1, 2), track('a1', 'a', '첫 CD 첫 곡', 1, 1),
  track('b2', 'b', '두 번째 앨범 두 번째 곡', 1, 2), track('b-instrument', 'b', '테마 (Instrumental)', 1, 3),
  track('b1', 'b', '두 번째 앨범 첫 곡', 1, 1), track('c-off', 'c', '전체 제외 앨범 (off vocal)', 1, 1),
];
type Recipe = {sources: {name: string;kind: string;rule?: Rule}[];count: number;rule?: Rule};
type Saved = {id: string;name: string;version: number;recipe: Recipe};
const copy = <T,>(value: T): T => structuredClone(value);

function Fixture() {
  const [view, setView] = useState<'random' | 'discovery'>('random');
  const [queue, setQueue] = useState(['previous']);
  const [shuffled, setShuffled] = useState(true);
  const [calls, setCalls] = useState<unknown[]>([]);
  const [apiCalls, setApiCalls] = useState<unknown[]>([]);
  const [revision, setRevision] = useState(0);
  const recipes = useRef<Record<string, Saved>>({});
  const api: Api = useCallback(async (path: string, method = 'GET', body?: unknown) => {
    setApiCalls(values => [...values, copy({path, method, body})]);
    const payload = body as {recipe?: Recipe;rule?: Rule;release_id?: string;asset_ids?: string[];limit?: number;count?: number;query?: string;name?: string};
    const url = new URL(path, 'http://fixture.local');
    if (url.pathname === '/mix/recipes') return copy(Object.values(recipes.current));
    if (url.pathname.startsWith('/mix/recipes/')) {
      const id = url.pathname.split('/').at(-1)!;
      if (method === 'DELETE') {delete recipes.current[id]; setRevision(value => value + 1); return {};}
      const item = {id, name: payload.name!, recipe: copy(payload.recipe!), version: (recipes.current[id]?.version || 0) + 1};
      recipes.current[id] = item; setRevision(value => value + 1); return copy(item);
    }
    if (url.pathname === '/filter-presets') return {items: [], total: 0, offset: 0};
    if (url.pathname === '/discovery/preview') {
      const recipe = payload.recipe!;
      const candidates = tracks.filter(rulePredicate(recipe.rule)).filter(t => recipe.sources.some(source => rulePredicate(source.rule)(t)));
      const selected = candidates.slice(0, recipe.count);
      return {items: selected.map(t => ({track: copy(t), reason: '조건 통과', method: 'fixture', similarity: null})),
        selected: selected.length, requested: recipe.count, shortfall: Math.max(0, recipe.count - selected.length), warnings: [],
        sources: [{name: recipe.sources[0].name, selected: selected.length, requested: recipe.count, candidates: candidates.length}]};
    }
    if (url.pathname === '/browse/albums') return {items: ['a', 'c', 'b'].slice(0, Number(url.searchParams.get('limit')) || 3).map(id => ({id, name: `앨범 ${id}`}))};
    if (url.pathname === '/catalog/query') {
      const rows = tracks.filter(t => (!payload.release_id || t.release_id === payload.release_id) && (!payload.asset_ids || payload.asset_ids.includes(t.id))
        && (!payload.query || String(t.metadata.title).includes(payload.query))).filter(rulePredicate(payload.rule));
      return {items: copy(rows.slice(0, payload.limit || 5000)), total: rows.length};
    }
    throw Error(`Unexpected fixture request: ${method} ${path}`);
  }, []) as Api;
  const playback = {
    busy: false,
    state: {id: 'fixture-session', name: '검사 세션', version: 1, shuffled, queue_count: queue.length,
      current: {asset_id: queue[0] === 'previous' ? 'a1' : queue[0]}, auto_dj: {enabled: false}},
    async replace(source: {asset_ids: string[]}) {
      setCalls(values => [...values, copy({action: 'replace', source})]); setQueue([...source.asset_ids]);
    },
    async act(action: string, values: {shuffled?: boolean;source?: {asset_ids: string[]}}) {
      setCalls(calls => [...calls, copy({action, values})]);
      if (action === 'shuffle') setShuffled(!!values.shuffled);
      if (action === 'append') setQueue(queue => [...queue, ...(values.source?.asset_ids || [])]);
    },
    async refresh() {},
  } as unknown as PlaybackClient;
  return <main style={{maxWidth: 1000, margin: '0 auto', padding: 16, minWidth: 0}}>
    <nav className="row" style={{flexWrap: 'wrap', marginBottom: 16}}>
      <button onClick={() => setView('random')}>랜덤 믹스 검사</button><button onClick={() => setView('discovery')}>발견 검사</button>
    </nav>
    <h1>{view === 'random' ? '랜덤 믹스' : '발견'}</h1>
    {view === 'random' ? <RandomMixView api={api} playback={playback} direct={false}/>
      : <DiscoveryView api={api} playback={playback} userId="fixture-user" playlists={[]} seed={null} savedPlaylist={async () => {}}/>}
    <output hidden data-testid="queue">{JSON.stringify(queue)}</output>
    <output hidden data-testid="playback-calls">{JSON.stringify(calls)}</output>
    <output hidden data-testid="api-calls">{JSON.stringify(apiCalls)}</output>
    <output hidden data-testid="recipes" data-revision={revision}>{JSON.stringify(recipes.current)}</output>
  </main>;
}
createRoot(document.getElementById('root')!).render(<Fixture/>);
