// Isolated UI fixture: no live Core requests, audio playback or production build entry.
const uid = (i: number) => `00000000-0000-4000-8000-${String(i).padStart(12, '0')}`;
const tracks = Array.from({length: 5000}, (_, i) => ({id: uid(i + 1), available: true,
  metadata: {title: `검증 곡 ${i + 1}`, artist: ['검증 아티스트'], album: '검증 앨범', codec: 'flac', duration: 180, track_number: i + 1},
  user_tags: {}, user_tags_version: 1}));
let playlist = {id: uid(9001), name: '5000곡 검증 목록', kind: 'STATIC', version: 1,
  entries: tracks.map(t => t.id), sort_by: 'title', limit: 5000};
playlist.entries[100] = tracks[41].id; // Same asset at two different positions.
const queue = playlist.entries.map((id, i) => ({id: uid(10000 + i), asset_id: id,
  track: tracks.find(t => t.id === id)!, origin: {kind: 'static'}}));
let state = {id: uid(9002), name: '검증 세션', version: 1, transport_revision: 1, seek_revision: 1,
  playback_id: 'fixture', queue, queue_count: 5000, current_entry_id: queue[4123].id, current: queue[4123],
  desired_state: 'paused', observed_state: 'paused', desired_position: 0, position: 0, repeat_mode: 'off', shuffled: false,
  output: {id: null, connected: false, generation: 0}, server_time: 1};
const report = document.createElement('pre');
report.id = 'fixture-report';
report.style.cssText = 'position:fixed;right:0;top:0;z-index:100;background:#fff;border:1px solid #777;padding:8px;font-size:11px;max-width:380px;white-space:pre-wrap;pointer-events:none';
document.body.append(report);
let lastCommand: unknown = null, reads = 0;
const update = () => {
  report.textContent = JSON.stringify({fixture: true, rows: document.querySelectorAll('tbody tr').length,
    queueRows: document.querySelectorAll('.queue-entries > li').length, listReads: reads,
    lastCommand}, null, 2);
};
new MutationObserver(() => {
  requestAnimationFrame(update);
}).observe(document.getElementById('root')!, {childList: true, subtree: true});
window.fetch = async (input, init) => {
  const path = new URL(String(input), location.origin).pathname.replace(/^\/api/, '');
  const body = init?.body ? JSON.parse(String(init.body)) : {};
  const json = (data: unknown, status = 200) => new Response(JSON.stringify(data), {status, headers: {'Content-Type': 'application/json'}});
  if (path.endsWith('/artwork')) return new Response(null, {status: 204});
  if (path === '/status') return json({user_id: 'fixture', admin: false, file_count: 5000, library_count: 1, navidrome_configured: false, auth_mode: 'local'});
  if (path === '/libraries') return json([]);
  if (path === '/playlists') return json([playlist]);
  if (path === `/playlists/${playlist.id}/items`) { reads++; return json({items: playlist.entries.map(id => tracks.find(t => t.id === id)), total: playlist.entries.length}); }
  if (path === `/playlists/${playlist.id}` && init?.method === 'PUT') {
    lastCommand = {kind: 'playlist-edit', count: body.entries.length, at99: body.entries[99], at100: body.entries[100], last: body.entries.at(-1)};
    playlist = {...playlist, ...body, version: playlist.version + 1}; update(); return json(playlist);
  }
  if (path === '/browse/albums') return json({items: [{id: uid(9003),title: '5000곡 검증 앨범',artists: ['검증 아티스트'],count: 5000,cover_id: tracks[0].id}], total: 1});
  if (path === '/catalog/query') return json({items: tracks.slice(body.offset || 0, (body.offset || 0) + body.limit), total: 5000});
  if (path === '/playback/sessions') return json([{id: state.id, name: state.name}]);
  if (path.endsWith('/commands')) {
    lastCommand = {...body, command_id: undefined, expected_version: undefined};
    if (body.source?.asset_ids) lastCommand = {...body, source: {asset_count: body.source.asset_ids.length}};
    if (body.action === 'move') {
      const from = state.queue.findIndex(e => e.id === body.entry_id);
      const next = [...state.queue]; const [entry] = next.splice(from, 1);
      next.splice(body.before_entry_id ? next.findIndex(e => e.id === body.before_entry_id) : next.length, 0, entry);
      state = {...state, queue: next};
    }
    if (body.action === 'remove') state = {...state, queue: state.queue.filter(e => e.id !== body.entry_id)};
    state = {...state, version: state.version + 1, queue_count: state.queue.length, server_time: state.server_time + 1};
    update(); return json({session: state});
  }
  if (path.endsWith('/output/claim')) return json({detail: '화면 검증: 음원 출력은 연결하지 않습니다.'}, 409);
  if (path === '/playback/current' || path === `/playback/sessions/${state.id}`) return json(state);
  if (path.endsWith('/preferences')) return json({favorite: false, rating: 0, version: 1, overrides: {}});
  if (path.endsWith('/lyrics')) return json({text: '', lines: []});
  return json({detail: `Fixture에 없는 요청: ${path}`}, 404);
};
await import('../src/main');
export {};
