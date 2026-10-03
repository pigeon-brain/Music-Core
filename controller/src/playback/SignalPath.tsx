import {AudioLines, Bluetooth, ChevronDown, Disc3, Headphones, MonitorSpeaker, Radio, Server, SlidersHorizontal, Usb} from 'lucide-react';
import type {ReactNode} from 'react';
import type {QualityState} from './streamQuality';
import '../settings.css';
const rate=(value?:number|null)=>value?`${value/1000} kHz`:'';
const join=(...values:unknown[])=>values.filter(Boolean).join(' · ');
function Stage({icon,title,value,note,kind='known',children}:{icon:ReactNode;title:string;value:string;note?:string;kind?:string;children:ReactNode}) {
  return <li className={`signal-stage ${kind}`}><span className="signal-node" aria-hidden="true">{icon}</span>
    <details><summary><span className="signal-stage-copy"><span className="signal-stage-label">{title}</span><strong>{value}</strong>{note&&<small>{note}</small>}</span><ChevronDown size={16}/></summary>
      <div className="signal-stage-detail">{children}</div></details></li>;
}
export default function SignalPath({quality,label,connected=true,compact=false}:{quality?:QualityState;label?:string|null;connected?:boolean;compact?:boolean}) {
  const stream=quality?.stream,ctx=quality?.context,converted=!!stream?.profile;
  const status=!stream?'재생 정보 대기':converted?(stream.lossy?'손실 변환':'형식 변환'):'원본 전송';
  const tone=!stream?'unknown':converted?'converted':'original';
  const routeName:Record<string,string>={bluetooth:'Bluetooth',usb:'USB',wired:'유선',speaker:'스피커',hdmi:'HDMI',unknown:'출력 미확인'};
  const RouteIcon=ctx?.route==='bluetooth'?Bluetooth:ctx?.route==='usb'?Usb:Headphones;
  return <section className={`signal-path${compact?' signal-path-compact':''}`} aria-label="신호 경로">
    <header className="signal-header"><div><h2>신호 경로</h2><p>{label||'현재 재생 출력'}{!connected?' · 마지막 보고':''}</p></div><span className={`signal-quality ${tone}`}><i/>{status}</span></header>
    {!stream?<div className="signal-empty"><AudioLines size={32}/><p>재생 경로가 아직 없습니다.</p><small>곡을 재생하고 출력 기기를 연결하면 표시됩니다.</small></div>:<>
    <div className="signal-network" title={ctx?.network_status}><Radio size={14}/>{({metered:'종량제 연결',unmetered:'비종량제 연결',unknown:'네트워크 판정 불가'})[ctx?.network||'unknown']}{ctx?.network_status&&<small>{ctx.network_status}</small>}<span>단계를 누르면 상세 정보</span></div>
    <ol className="signal-chain">
      <Stage icon={<Disc3 size={21}/>} title="소스" value={join(stream.source.codec?.toUpperCase(),rate(stream.source.sample_rate),stream.source.bit_depth&&`${stream.source.bit_depth} bit`)||'형식 미확인'} note={stream.source.kbps?`약 ${stream.source.kbps} kbps`:undefined}>
        음악 파일에서 읽은 원본 형식입니다. 원본이 손실 압축이면 그대로 전송해도 무손실 음원이 되지 않습니다.
      </Stage>
      <Stage icon={converted?<SlidersHorizontal size={20}/>:<Server size={20}/>} title={converted?'Core · 실시간 변환':'Core · 원본 전달'} kind={converted?'converted':'known'} value={stream.profile?join(stream.profile.codec.toUpperCase(),stream.profile.kbps&&`${stream.profile.kbps} kbps`,rate(stream.profile.sample_rate),stream.profile.bit_depth&&`${stream.profile.bit_depth} bit`):'원본 파일 유지'} note={converted?(stream.lossy?'손실 압축 적용':'샘플레이트·형식 변환'):'추가 인코딩 없음'}>
        <p>{stream.reasons.join(' · ')||'원본 전송 조건에 해당합니다.'}</p><p>전송 상한: {stream.limit_kbps?`${stream.limit_kbps} kbps`:'제한 없음'}. 현재 발급된 스트림 기준입니다.</p>
      </Stage>
      <Stage icon={<AudioLines size={21}/>} title="플레이어 · 오디오 디코딩" value={join(rate(ctx?.pcm_sample_rate),ctx?.pcm_encoding)||'플레이어에서 처리'} note={ctx?.pcm_sample_rate ? 'OS로 전달하는 PCM 형식' : '이 재생 엔진은 내부 출력 형식을 제공하지 않습니다.'} kind={ctx?.pcm_sample_rate?'known':'unreported'}>
        PCM은 FLAC·MP3 같은 파일을 재생 가능한 오디오 샘플로 풀어 놓은 형식입니다. {ctx?.pcm_sample_rate ? '표시한 값은 앱 디코더가 OS에 넘긴 형식입니다.' : 'Windows·Linux 앱의 Chromium 재생 엔진과 일반 브라우저는 이 값을 공개하지 않습니다. 아래 OS 오디오 값은 시스템 출력 설정이며 디코더 출력과 구분합니다.'}
      </Stage>
      {(ctx?.os_format_source||ctx?.mix_sample_rate)&&<Stage icon={<MonitorSpeaker size={21}/>} title="OS 오디오" value={join(rate(ctx.os_sample_rate||ctx.mix_sample_rate),ctx.os_encoding||ctx.mix_encoding,ctx.os_channels&&`${ctx.os_channels}채널`)}>
        <p>장치 설정: {join(rate(ctx.os_sample_rate),ctx.os_encoding)||'미확인'}</p><p>OS 믹서: {join(rate(ctx.mix_sample_rate),ctx.mix_encoding)||'미확인'}</p><p>조회 경로: {ctx.os_format_source||'OS 출력 관찰'}</p>
      </Stage>}
      {ctx?.route==='bluetooth'&&<Stage icon={<Bluetooth size={21}/>} title="Bluetooth 전송" value={join(ctx.bluetooth_codec,rate(ctx.bluetooth_sample_rate),ctx.bluetooth_bit_depth&&`${ctx.bluetooth_bit_depth} bit`)||'코덱 구성 미확인'} kind={ctx.bluetooth_codec?'known':'unknown'} note="무선 링크 비트레이트 미측정">
        {ctx.bluetooth_status||'OS가 공개한 코덱 구성만 표시합니다.'} Core의 전송 상한과 무선 링크의 비트레이트는 다른 값입니다.
      </Stage>}
      <Stage icon={<RouteIcon size={21}/>} title="출력 기기" value={ctx?.route_verified?(ctx.device_name||routeName[ctx.route||'unknown']||'연결된 기기'):'실제 출력 미확인'} kind={ctx?.route_verified?'known':'unknown'} note={ctx?.route_verified?routeName[ctx.route||'unknown']:undefined}>
        <p>{ctx?.route_status||'OS에서 보고한 현재 출력 경로입니다.'}</p><p>장치가 보고한 최대 샘플레이트: {rate(ctx?.max_sample_rate)||'미확인'}</p>장치 지원값이 실제 DAC 출력이나 무손실 재생을 보장하지는 않습니다.
      </Stage>
    </ol>
    <p className="signal-footnote">원본 전송은 Core → 플레이어 구간 기준입니다. OS 믹서·Bluetooth·DAC 이후의 출력은 확인된 값만 표시합니다.</p>
    </>}
  </section>;
}
