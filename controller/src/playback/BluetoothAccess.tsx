import {useEffect,useState} from 'react';
import {nativeRequest} from './NativeEndpoint';
type Status={permission:boolean;devices:Array<{address:string;name:string;registered:boolean}>;message:string};
export default function BluetoothAccess(){
  const native=!!window.MusicCoreNativeBridge;
  const [supported,setSupported]=useState<boolean|null>(null),[state,setState]=useState<Status|null>(null),[selected,setSelected]=useState(''),[busy,setBusy]=useState(false),[error,setError]=useState(''),[attempt,setAttempt]=useState(0);
  useEffect(()=>{
    if(!native)return;
    let stopped=false,timer:ReturnType<typeof setTimeout>;
    let loading=false;
    setError('');setSupported(null);
    const update=async()=>{if(stopped||loading)return;loading=true;clearTimeout(timer);try{const value=await nativeRequest<Status>('bluetooth-status');if(!stopped){setState(value);setError('');}}catch{if(!stopped)setError('기기 권한 정보를 읽지 못했습니다. 다시 확인하세요.');}finally{loading=false;if(!stopped)timer=setTimeout(update,4000);}};
    const focus=()=>{if(document.visibilityState!=='hidden')void update();};
    void nativeRequest<{bluetooth_details?:boolean}>('capabilities').then(c=>{
      if(stopped)return;
      setSupported(!!c.bluetooth_details);
      if(c.bluetooth_details){void update();window.addEventListener('focus',focus);document.addEventListener('visibilitychange',focus);}
    }).catch(()=>{if(!stopped)setError('기기 설정 연결에 실패했습니다. 다시 확인하세요.');});
    return ()=>{stopped=true;clearTimeout(timer);window.removeEventListener('focus',focus);document.removeEventListener('visibilitychange',focus);};
  },[native,attempt]);
  const act=async(action:string)=>{setBusy(true);setError('');try{await nativeRequest(action,selected?{address:selected}:undefined);setState(await nativeRequest<Status>('bluetooth-status'));}catch(e){setError(e instanceof Error?e.message:'요청 실패');}finally{setBusy(false);}};
  const choice=state?.devices.find(d=>d.address===selected);
  return <section className="bluetooth-access" aria-label="기기 권한"><h2>기기 권한</h2>
    {!native ? <p className="small muted">기기 권한 관리는 Android 앱에서 사용할 수 있습니다. 브라우저·데스크톱 앱의 출력 장치는 OS 설정에서 변경하세요.</p> : <>
    <p className="small">근처 기기: <strong>{state ? state.permission ? '허용됨' : '허용 안 됨' : error ? '확인 실패' : supported===false ? '이 앱 버전에서 지원하지 않음' : '확인 중…'}</strong></p>
    <div className="row"><button disabled={busy} onClick={()=>void act('bluetooth-settings')}>앱 권한 설정 열기</button>
      <button disabled={busy} onClick={()=>void act('bluetooth-system-settings')}>Bluetooth 설정 열기</button></div>
    {supported===false&&<p className="small">최신 Music Core APK로 업데이트하면 기기 조회와 등록을 사용할 수 있습니다.</p>}
    {error&&<div className="row"><p role="alert" className="small">{error}</p><button disabled={busy} onClick={()=>setAttempt(value=>value+1)}>권한 다시 확인</button></div>}
    {supported&&<>
    <h3>Bluetooth 정보 접근</h3>
    <p className="small muted">권한을 허용하고 조회할 기기를 등록하세요. OS가 허용하는 코덱 구성을 읽습니다. 등록해도 조회를 지원하지 않는 OS가 있으며, 실제 무선 비트레이트는 측정하지 않습니다.</p>
    {state&&!state.permission&&<div className="row"><button disabled={busy} onClick={()=>void act('bluetooth-permission')}>근처 기기 허용</button></div>}
    {state?.permission&&<>
      <label>페어링된 기기<select value={selected} onChange={e=>setSelected(e.target.value)}><option value="">기기 선택</option>{state.devices.map(d=><option key={d.address} value={d.address}>{d.name} · {d.address.slice(-5)}{d.registered?' · 등록됨':''}</option>)}</select></label>
      {!state.devices.length&&<p className="small">Android Bluetooth 설정에서 먼저 기기를 페어링하세요.</p>}
      <div className="row"><button disabled={busy||!choice||choice.registered} onClick={()=>void act('bluetooth-associate')}>조회용 기기 등록</button><button disabled={busy||!choice?.registered} onClick={()=>void act('bluetooth-forget')}>조회 등록 해제</button></div>
    </>}
    <p role="status" className="small">{state?.message}</p>
    </>}
    </>}
  </section>;
}
