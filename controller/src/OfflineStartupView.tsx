import type {ReactNode} from 'react';
import {Disc3, Download, RefreshCw, Settings} from 'lucide-react';
import './offlineStartup.css';

export default function OfflineStartupView({settings, busy, error, message, direct, openOffline, openSettings, reconnect, children}: {
  settings: boolean; busy: boolean; error: string; message: string; direct?: boolean;
  openOffline: () => void; openSettings: () => void; reconnect: () => void; children: ReactNode;
}) {
  return <>
    <header className="offline-startup-header">
      <div className="brand"><Disc3 size={23}/> <span>MUSIC CORE</span></div>
      <nav aria-label="오프라인 탐색">
        <button aria-current={!settings?'page':undefined} onClick={openOffline}><Download size={18}/>저장된 음악</button>
        <button aria-current={settings?'page':undefined} onClick={openSettings}><Settings size={18}/>설정·저장소</button>
      </nav>
    </header>
    <div className="offline-startup-connection">
      <p role="status">{direct?'음악 소스':'Core'}에 연결되지 않았습니다. 이 기기에 저장한 음악을 재생할 수 있습니다.</p>
      <button disabled={busy} onClick={reconnect}><RefreshCw size={16} className={busy?'spin':undefined}/>{busy?'연결 중…':'다시 연결'}</button>
    </div>
    {error&&<p className="error" role="alert">{error}</p>}
    {message&&<p className="notice" role="status">{message}</p>}
    {settings&&<h1>설정</h1>}
    {children}
  </>;
}
