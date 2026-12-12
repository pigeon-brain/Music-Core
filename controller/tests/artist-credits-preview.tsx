import {useState} from 'react';
import {createRoot} from 'react-dom/client';
import ArtistCredits from '../src/ArtistCredits';
import {CoreApiError} from '../src/api/client';
import type {Api} from '../src/playback/types';

const draftVersion = 7;
function credits(name: string, version: number) {
  return {
    version, manual: true, artist_credits: [{name, role: 'primary', musicbrainz_id: null}],
    artist_credit_issues: [], artist_evidence: {source_urls: []},
  };
}
type Call = {path: string; method: string; body: unknown; source: number; signal?: AbortSignal};
type Pending = {resolve: (name: string, version: number) => void; fail: () => void};
const fixture = {
  calls: [] as Call[], changes: 0, deferRead: false, deferWrite: false, conflict: false,
  pendingRead: null as Pending|null, pendingWrite: null as Pending|null, latest: credits('Same asset original', draftVersion),
};
declare global { interface Window {artistCreditsFixture: typeof fixture} }
window.artistCreditsFixture = fixture;

function pending(key: 'pendingRead'|'pendingWrite') {
  return new Promise((resolve, reject) => {
    fixture[key] = {
      resolve: (name, version) => {fixture[key] = null; resolve(credits(name, version));},
      fail: () => {fixture[key] = null; reject(new Error('Synthetic read failed'));},
    };
  });
}
function mockApi(source: number): Api {
  return (async (path, method = 'GET', body, options) => {
    fixture.calls.push({path, method, body, source, signal: options?.signal});
    if (method === 'GET') {
      if (fixture.deferRead) return pending('pendingRead');
      if (source === 1) return credits('Other connection artist', draftVersion);
      return path.includes('/two/') ? credits('Second asset artist', draftVersion) : fixture.latest;
    }
    if (fixture.conflict) {
      fixture.conflict = false;
      throw new CoreApiError('Synthetic conflict', 409);
    }
    if (fixture.deferWrite) return pending('pendingWrite');
    const request = body as {expected_version: number; credits?: {name: string}[]};
    return credits(request.credits?.[0].name ?? 'Evidence cleared', request.expected_version + 1);
  }) as Api;
}
const sources = [mockApi(0), mockApi(1)];

function Fixture() {
  const [asset, setAsset] = useState('one');
  const [source, setSource] = useState(0);
  return <main>
    <button onClick={() => setAsset(asset === 'one' ? 'two' : 'one')}>다른 곡</button>
    <button onClick={() => setSource(1)}>다른 연결</button>
    <ArtistCredits api={sources[source]} assetId={asset} admin open={() => {}}
      changed={() => {fixture.changes++;}}/>
  </main>;
}
createRoot(document.getElementById('preview')!).render(<Fixture/>);
