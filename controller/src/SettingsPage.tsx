import {isDirectConnection} from './connectionBridge';
import RemoteSources from './RemoteSources';
import StateImport from './StateImport';
import SourcePlaylists from './SourcePlaylists';
import Connections from './Connections';
import {useDisplayPreferences} from './displayPreferences';
import AlbumViewButtons from './AlbumViewButtons';
import {lazy,Suspense,useState, type ReactNode} from 'react';
import {SlidersHorizontal, Headphones, LayoutList, Download, Server, Info} from 'lucide-react';
import DisplaySettingsBackup from './DisplaySettingsBackup';
import PlaybackSettings from './PlaybackSettings';
import MediaSourceManagement from './MediaSourceManagement';
import type {PlaybackClient} from './playback/usePlayback';
import StreamSettings from './playback/StreamSettings';
import SignalPath from './playback/SignalPath';
import BluetoothAccess from './playback/BluetoothAccess';
import {NativeEndpoint} from './playback/NativeEndpoint';
import type {Api, PlaybackState} from './playback/types';
import './settings.css';
import {PAGE_SIZES} from './ListPagination';
const AboutSettings=lazy(()=>import('./AboutSettings'));
const tabs=[{id:'general',label:'일반',icon:LayoutList},{id:'playback',label:'재생',icon:Headphones},{id:'storage',label:'저장소',icon:Server},{id:'quality',label:'전송 품질',icon:SlidersHorizontal},{id:'offline',label:'오프라인',icon:Download},{id:'devices',label:'기기·권한',icon:Headphones},{id:'import',label:'기록 가져오기',icon:Download},{id:'about',label:'정보',icon:Info}] as const;
type Tab=typeof tabs[number]['id'];
export default function SettingsPage({api,playback,profileId,userId,output,online,admin=false,pageSize,resize,openOffline,libraryContent,initialTab}:{api:Api;playback:PlaybackClient;profileId:string;userId:string;output?:PlaybackState['output'];online:boolean;admin?:boolean;pageSize:number;resize:(n:number)=>void;openOffline:()=>void;libraryContent?:ReactNode;initialTab?:Tab}) {
  const direct=isDirectConnection();
  const available=tabs.filter(t=>(!direct||t.id!=='import')&&(t.id!=='offline'||NativeEndpoint.present()||!!window.MusicCoreHost||direct));
  const display = useDisplayPreferences();
  const [tab,setTab]=useState<Tab>(()=>{if(initialTab&&available.some(t=>t.id===initialTab))return initialTab;try{const value=sessionStorage.getItem('music-core.settings-tab');return available.some(t=>t.id===value)?value as Tab:'general';}catch{return 'general';}});
  const select=(value:Tab)=>{setTab(value);try{sessionStorage.setItem('music-core.settings-tab',value);}catch{}};
  return <div className="settings-page">
    <div className="settings-tabs" role="tablist" aria-label="설정 분류">{available.map((item,index)=><button key={item.id} type="button" role="tab" id={`settings-tab-${item.id}`} aria-selected={tab===item.id} aria-controls={`settings-panel-${item.id}`} tabIndex={tab===item.id?0:-1} onClick={()=>select(item.id)} onKeyDown={e=>{
      let next=index;if(e.key==='ArrowRight')next=(index+1)%available.length;else if(e.key==='ArrowLeft')next=(index+available.length-1)%available.length;else if(e.key==='Home')next=0;else if(e.key==='End')next=available.length-1;else return;
      e.preventDefault();select(available[next].id);document.getElementById(`settings-tab-${available[next].id}`)?.focus();
    }}><item.icon size={18}/>{item.label}</button>)}</div>
    <div role="tabpanel" id="settings-panel-import" aria-labelledby="settings-tab-import" hidden={tab!=='import'}>{tab==='import'&&!direct&&(online?<StateImport key={userId} api={api}/>:<p>Core에 연결한 뒤 기록을 가져올 수 있습니다.</p>)}</div>
    <div role="tabpanel" id="settings-panel-storage" aria-labelledby="settings-tab-storage" hidden={tab!=='storage'}>{tab==='storage'&&<><Connections libraryContent={online&&!direct?libraryContent:undefined} scopeApi={direct?api:undefined}/>{online&&!direct&&admin&&<RemoteSources api={api}/>} {online&&!direct&&<SourcePlaylists key={`playlists:${userId}`} api={api} admin={admin}/>}
    </>}</div>
    <div role="tabpanel" id="settings-panel-quality" aria-labelledby="settings-tab-quality" hidden={tab!=='quality'}>
      {tab==='quality'&&(online||direct?<StreamSettings key={`${userId}:${profileId}`} api={api} profileId={profileId} userId={userId}/>:<p className="settings-notice">전송 품질 설정은 Core에 연결한 뒤 사용할 수 있습니다.</p>)}
    </div>
    <div role="tabpanel" id="settings-panel-devices" aria-labelledby="settings-tab-devices" hidden={tab!=='devices'}>
      {tab==='devices'&&<MediaSourceManagement api={api} client={playback} online={online} admin={admin}/>}
      <div className="device-settings-layout"><section className="settings-card">{tab==='devices'&&<BluetoothAccess/>}</section><SignalPath quality={output?.quality} label={output?.label} connected={online&&!!output?.connected}/></div>
    </div>
    <div role="tabpanel" id="settings-panel-general" aria-labelledby="settings-tab-general" hidden={tab!=='general'}>
      <section className="settings-card"><div className="settings-section-title"><h2>목록 표시</h2><span>이 앱·브라우저에 적용</span></div>
        <div className="setting-row"><LayoutList size={20}/><div><strong>한 페이지에 표시할 항목</strong><p>곡·앨범·아티스트·재생목록에 즉시 적용</p></div><select aria-label="한 페이지에 표시할 항목" value={pageSize} onChange={e=>resize(Number(e.target.value))}>{PAGE_SIZES.map(n=><option key={n} value={n}>{n}개</option>)}</select></div>
        <div className="setting-row"><LayoutList size={20}/><div><strong>왼쪽 메뉴 접기</strong><p>아이콘만 표시해 음악 영역을 넓힙니다.</p></div><input aria-label="왼쪽 메뉴 접기" type="checkbox" checked={display.collapsed} onChange={e=>display.collapse(e.target.checked)}/></div>
        <div className="setting-row album-view-setting"><LayoutList size={20}/><div><strong>앨범 보기 방식</strong><p>앨범 화면에서도 바꿀 수 있습니다.</p></div><AlbumViewButtons label="기본 앨범 보기 방식" value={display.view} onChange={display.setView}/></div>
      </section>
      {tab==='general'&&<DisplaySettingsBackup pageSize={pageSize}/>}
    </div>
    <div role="tabpanel" id="settings-panel-playback" aria-labelledby="settings-tab-playback" hidden={tab!=='playback'}>{tab==='playback'&&<PlaybackSettings/>}</div>
    <div role="tabpanel" id="settings-panel-offline" aria-labelledby="settings-tab-offline" hidden={tab!=='offline'}>{tab==='offline'&&<section className="settings-card"><h2>오프라인·캐시 관리</h2><p className="settings-intro">보관한 음악·다운로드·저장 용량·다음 곡 미리 받기를 관리합니다.</p><button onClick={openOffline}><Download size={18}/>보관 및 캐시 관리 열기</button></section>}</div>
    <div role="tabpanel" id="settings-panel-about" aria-labelledby="settings-tab-about" hidden={tab!=='about'}>{tab==='about'&&<Suspense fallback={<p role="status">정보를 여는 중…</p>}><AboutSettings pageSize={pageSize}/></Suspense>}</div>
  </div>;
}
