import React from 'react';
import {createRoot} from 'react-dom/client';
import AlbumEditionReview from '../src/AlbumEditionReview';
import '../src/albumProperties.css';
const ids=['11111111-1111-4111-8111-111111111111','22222222-2222-4222-8222-222222222222'];
const state={mode:'ready',calls:[] as {path:string;method:string;body:unknown}[],changed:0,busy:false};
Object.assign(window,{editionTest:state});
const api=async(path:string,method='GET',body?:unknown)=>{
 state.calls.push({path,method,body});
 if(method==='POST'){if(state.mode==='delayed')await new Promise<void>(resolve=>Object.assign(window,{finishEditionApply:resolve}));if(state.mode==='conflict')throw Object.assign(new Error('conflict'),{status:409});return {};}
 return {release_id:'album',status:state.mode==='blocked'?'blocked':'ready',block_reasons:state.mode==='blocked'?['unresolved_release_id']:[],preview_revision:'review-token',total:3,track_count:3,page_size:2,
 groups:ids.map((id,i)=>({musicbrainz_release_id:id,track_count:i?1:2,asset_count:i?1:2})),
 items:(path.includes('offset=2')?[2]:[0,1]).map(i=>({asset_id:`asset-${i}`,track_id:`track-${i}`,title:`서로 다른 발매판의 곡 ${i+1}`,disc_number:1,track_number:i+1,availability:'available',musicbrainz_release_id:ids[i===2?1:0],reason:'musicbrainz_release_id'})),
 impact:{album_preference_rows:2,artwork_state_rows:1,artwork_override_rows:1}};
};
const root=createRoot(document.getElementById('root')!);
const render=(asset='asset-0')=>root.render(<main className="album-properties" style={{margin:'20px auto'}}><AlbumEditionReview api={api as never} assetId={asset} changed={()=>{state.changed++;}} busyChanged={v=>{state.busy=v;}}/></main>);
render();Object.assign(window,{switchEditionAsset:()=>render('asset-new')});
const style=document.createElement('style');style.textContent=':root{--text:#282033;--muted:#756b82;--line:#ddd7e5;--surface:#fff;--accent:#735bd4;font-family:system-ui;background:#f4f1f8;color:var(--text)}*{box-sizing:border-box}button{padding:9px 12px;border:1px solid var(--line);background:white;border-radius:8px;color:inherit;cursor:pointer}button:disabled{opacity:.5;cursor:default}.primary{background:var(--accent);color:white}';document.head.append(style);
