// Exercise real common screens with late responses that deliberately ignore abort.
await import('./large-list-preview');
document.getElementById('fixture-report')?.remove();
const baseFetch = window.fetch;
let aborted = 0, started = 0, delivered = 0;
const pending: ((failure: boolean) => void)[] = [];
const panel = document.createElement('aside');
panel.style.cssText = 'position:fixed;right:0;top:0;z-index:100;background:white;border:1px solid #777;padding:10px;font:12px sans-serif';
panel.innerHTML = '<strong>분리된 조회 검증</strong><pre id="query-report"></pre><button id="late-success">이전 조회 성공 응답</button><button id="late-error">이전 조회 실패 응답</button>';
document.body.append(panel);
const update = () => { document.getElementById('query-report')!.textContent = JSON.stringify({started,aborted,delivered,pending:pending.length}); };
const finish = (failure: boolean) => { for (const resolve of pending.splice(0)) resolve(failure); update(); };
document.getElementById('late-success')!.onclick = () => finish(false);
document.getElementById('late-error')!.onclick = () => finish(true);
const track = {id:'00000000-0000-4000-8000-000000000001',available:true,metadata:{title:'새 검색 결과',artist:['검증 아티스트'],album:'검증 앨범',duration:180},user_tags:{},user_tags_version:1};
const result = (path: string, stale = false) => ({total:1,items:path==='/api/browse/artists' ? [{name:stale?'과거 아티스트':'새 아티스트',albums:1,tracks:1}]
  : path==='/api/browse/albums' ? [{id:'00000000-0000-4000-8000-000000009003',title:stale?'과거 앨범':'새 앨범',artists:['검증'],count:1}]
  : [{...track,metadata:{...track.metadata,title:stale?'과거 검색 결과':'새 검색 결과'}}]});
window.fetch = async (input, init) => {
  const url = new URL(String(input), location.origin);
  const body = init?.body ? JSON.parse(String(init.body)) : {};
  const query = url.pathname==='/api/catalog/query' ? body.query : url.searchParams.get('query');
  if (query === '느린조회') {
    started++;
    init?.signal?.addEventListener('abort',()=>{aborted++;update();},{once:true});
    return new Promise(resolve => {pending.push(failure=>{delivered++;resolve(Response.json(failure?{detail:'이전 요청 오류'}:result(url.pathname,true),{status:failure?503:200}));});update();});
  }
  if (query === '새검색') return Response.json(result(url.pathname));
  if (query === '실패') return Response.json({detail:'현재 요청 오류'},{status:503});
  if (url.pathname==='/api/browse/artists') return Response.json(result(url.pathname));
  return baseFetch(input,init);
};
update();
export {};
