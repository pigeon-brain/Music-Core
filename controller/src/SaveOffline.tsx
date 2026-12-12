import {useState} from 'react';
import {Download} from 'lucide-react';
import type {OfflineSource} from './api/playerStore';
import {isDirectConnection,playerConnection} from './connectionBridge';
import {rollingCacheAvailable,supportsRollingCache} from './api/rollingCache';
import {nativeRequest, NativeEndpoint} from './playback/NativeEndpoint';
import type {Api} from './playback/types';

type Props = {
  name: string;
  source: OfflineSource;
  done: () => void;
  api?: Api;
  label?: string;
};

export default function SaveOffline({name, source, done, api, label = '오프라인 보관'}: Props) {
  const [busy, setBusy] = useState<'save'|'rolling-save'|null>(null);
  const [error, setError] = useState('');
  const usePlayerApi = isDirectConnection() || !!window.MusicCoreHost;
  const rolling = !!api && (isDirectConnection()?supportsRollingCache(playerConnection?.kind):!!window.MusicCoreHost&&rollingCacheAvailable()) &&
    ('asset_ids' in source || 'playlist_id' in source);
  if (!NativeEndpoint.present() && !usePlayerApi) return null;

  function save(action:'save'|'rolling-save') {
    setBusy(action);
    setError('');
    const request = {action, name, source};
    const pending = usePlayerApi && api
      ? api('/player/offline', 'POST', request)
      : nativeRequest('offline', {...request, automatic: !('asset_ids' in source)});
    void pending.then(done).catch(e => setError(e.message)).finally(() => setBusy(null));
  }

  const disabled=!!busy||('asset_ids' in source&&!source.asset_ids.length);
  return <span className="offline-save">
    <button disabled={disabled} onClick={()=>save('save')}>
      <Download size={16}/>{busy==='save' ? '등록 중…' : label}
    </button>
    {rolling&&<button disabled={disabled} onClick={()=>save('rolling-save')}>
      {busy==='rolling-save'?'등록 중…':'순환 보관'}
    </button>}
    {error && <small role="alert">{error}</small>}
  </span>;
}
