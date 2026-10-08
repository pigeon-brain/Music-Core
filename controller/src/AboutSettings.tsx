import {useEffect,useRef,useState,type ElementType} from 'react';
import {Disc3,BookOpen,History,Shield,FileText,ChevronRight,ArrowLeft,Copy,Archive,Star} from 'lucide-react';
import {NativeEndpoint} from './playback/NativeEndpoint';
import {playerConnection,connectionRequest} from './connectionBridge';
import {nativeRequest} from './playback/NativeEndpoint';
import license from '../../LICENSE?raw';
import notices from '../public/assets/third-party-notices.txt?raw';
import idbNotice from '../public/THIRD_PARTY_NOTICES.txt?raw';
import links from './projectLinks.json';
import DisplaySettingsBackup from './DisplaySettingsBackup';
import {sourceChoices} from './sourceCatalog';
type Section='backup'|'help'|'changes'|'privacy'|'licenses';
const sections:{id:Section;label:string;description:string;icon:ElementType}[]=[
  {id:'backup',label:'백업 및 복원',description:'화면·재생 설정을 파일로 저장하거나 불러오기',icon:Archive},
  {id:'help',label:'도움말',description:'연결·재생·가사·오프라인 사용',icon:BookOpen},
  {id:'changes',label:'변경 사항',description:'이번 버전에서 달라진 기능',icon:History},
  {id:'privacy',label:'데이터와 개인정보',description:'이 기기와 서버에 저장되는 정보',icon:Shield},
  {id:'licenses',label:'오픈 소스 라이선스',description:'Music Core와 사용 라이브러리',icon:FileText},
];
function publicUrl(value:unknown){try{const u=new URL(String(value));return u.protocol==='https:'&&!u.username&&!u.password?u.href:null;}catch{return null;}}
export default function AboutSettings({pageSize}:{pageSize:number}){
  const heading=useRef<HTMLHeadingElement>(null);
  const [section,setSection]=useState<Section|null>(null),[notice,setNotice]=useState(''),[report,setReport]=useState(false);
  const platform=NativeEndpoint.present()?'Android 앱':window.MusicCoreHost?'데스크톱 앱':'웹 플레이어';
  const provider=sourceChoices.find(s=>s.id===(playerConnection?.kind||'core'))?.name||'음악 소스';
  const summary=`Music Core\n공통 화면 버전: ${__MUSIC_CORE_VERSION__}\n실행 환경: ${platform}\n음악 소스: ${provider}`;
  const external=[['공식 문서',links.documentation],['커뮤니티',links.community],['소스 코드',links.source]].flatMap(([label,url])=>{const href=publicUrl(url);return href?[{label,href}]:[];});
  function choose(value:Section|null){setSection(value);setNotice('');}
  useEffect(()=>{if(section)heading.current?.focus();},[section]);
  async function openLink(url:string){try{if(NativeEndpoint.present())await nativeRequest('open-external',{url});else if(window.MusicCoreHost)await connectionRequest('open-external',{url});else window.open(url,'_blank','noopener,noreferrer');}catch{setNotice('링크를 열지 못했습니다. 브라우저에서 주소를 확인하세요.');}}
  async function copy(){try{if(!navigator.clipboard?.writeText)throw Error('clipboard unavailable');await navigator.clipboard.writeText(summary);setNotice('환경 정보를 복사했습니다.');}catch{setReport(true);setNotice('아래 환경 정보를 선택해 복사하세요.');}}
  return <section className="settings-card about-settings">
    {section?<><button className="about-back" onClick={()=>choose(null)}><ArrowLeft size={17}/>정보</button><h2 ref={heading} tabIndex={-1}>{sections.find(s=>s.id===section)!.label}</h2>
      {section==='backup'&&<DisplaySettingsBackup pageSize={pageSize}/>}
      {section==='help'&&<div className="about-document">
        <details open><summary>음악 연결</summary><p>설정 → 저장소에서 서버를 추가하고 선택합니다. 설치형 앱은 Music Core·OpenSubsonic 서버에 연결할 수 있습니다. 웹에서는 사용할 Core의 주소를 엽니다.</p></details>
        <details><summary>Windows 작업표시줄</summary><p>앱 실행 중 작업표시줄 아이콘에 마우스를 올리면 미리보기가 나옵니다. 아래 버튼으로 이전 곡·재생/일시정지·다음 곡·정지를 제어합니다.</p></details><details><summary>재생목록과 큐</summary><p>하단 재생목록 버튼에서 현재 큐를 열고 곡을 끌어 순서를 바꿉니다. 앨범·아티스트 이름을 누르면 해당 목록으로 이동합니다.</p></details>
        <details><summary>가사와 재생 설정</summary><p>시간이 있는 가사를 누르면 해당 시점으로 이동합니다. 현재 가사는 검은색이며 ‘싱크’에서 0.1초씩 보정합니다. 하단 슬라이더 버튼에서 배속과 수면 타이머를 설정합니다.</p></details>
        <details><summary>오프라인과 캐시</summary><p>설정 → 오프라인에서 보관한 음악과 임시 캐시를 관리합니다. 오프라인 보관은 직접 연결 또는 지원되는 설치형 앱에서 사용합니다. 임시 캐시는 오프라인 보관과 별도입니다.</p></details>
        <details><summary>기록 가져오기</summary><p>Core 연결 시 설정 → 기록 가져오기를 사용합니다. 서비스별 들은 횟수는 합산하고 같은 가져오기 결과를 반복 합산하지 않습니다. 좋아요는 합집합으로 반영합니다.</p></details>
        <details><summary>재생 설정</summary><p>설정 → 재생에서 이전 버튼 다시 시작·홈 믹스 곡 수·화면 유지를 바꿉니다. 화면 유지는 이 기기의 음악 재생 중에만 적용되며 일시정지와 앱 숨김 때 해제됩니다.</p></details><details><summary>화면·재생 설정 옮기기</summary><p>설정 → 정보 → 백업 및 복원에서 파일을 저장하고 다른 기기에서 불러옵니다. 적용 전 내용을 확인할 수 있습니다. 로그인·서버 연결·음악 파일의 백업과는 별도입니다.</p></details>
      </div>}
      {section==='changes'&&<div className="about-document"><h3>0.3.94 · 원본 커버</h3><ul><li>커버 확대 시 원본 이미지를 요청하고 닫으면 이미지 자원을 해제합니다.</li><li>원본 커버는 별도의 메모리·디스크 캐시에 보관하지 않습니다.</li></ul><h3>0.3.93 · 재생 화면</h3><ul><li>긴 제목·참여자 이름의 넘침 수정.</li><li>기본형·커버 집중형·가사·정보형의 세 아이콘으로 보기 전환.</li><li>커버와 곡 목록 배치 개선, 아티스트 소개와 참여 역할 구분.</li></ul><h3>0.3.77 · 스크롤과 화면 정렬</h3><ul><li>스크롤 유무에 따른 본문·오른쪽 패널 위치 변화 제거.</li><li>마우스가 가장자리에 가까워지면 스크롤바 표시.</li></ul><h3>0.3.76 · 플레이어 메모리</h3><ul><li>Windows 화면 합성·로컬 음원 전달의 메모리 사용량 축소.</li><li>로컬 파일·다운로드 곡의 재생 위치 이동 수정.</li><li>Android 오디오 버퍼 크기 조정.</li></ul><h3>0.3.74 · 플레이어 최적화</h3><ul><li>재생 위치 갱신과 음악 목록 렌더링 분리.</li><li>재생목록 재시도 기록·커버 캐시 메모리 축소.</li><li>Android 큐 전송·타임라인 재사용과 화면 꺼짐 처리 개선.</li></ul><h3>0.3.73 · 서버·로컬 Core 최적화</h3><ul><li>앨범 통계 조회 범위 축소.</li><li>커버 예열의 메모리 보관 제거와 이미지 변환 작업 메모리 반환.</li><li>대량 스캔의 태그 임시 보관량 제한.</li></ul><h3>0.3.72 · 출력 창 배치</h3><ul><li>재생목록 패널과 출력 창의 동시 겹침 방지.</li><li>확장 재생 창의 출력 선택을 재생바 오른쪽으로 이동.</li><li>Windows 출력 신호 경로를 짧게 표시하고 단계별 상세 설명 유지.</li></ul><h3>0.3.71 · 정보와 미디어 소스 관리</h3><ul><li>정보 화면에 백업 및 복원·앱 평가 버튼.</li><li>기기·권한에서 서버 연결·Core 재생 세션·출력 플레이어 확인과 제어.</li></ul><h3>0.3.70 · 재생 큐와 추가 작업</h3><ul><li>큐·재생목록 편집을 한 단계 되돌리기.</li><li>추가 작업 목록·이퀄라이저·곡 정보 및 파일 공유.</li></ul><h3>0.3.69 · 재생 설정</h3><ul><li>이전 버튼 다시 시작·믹스 곡 수·재생 중 화면 유지.</li><li>외부 서버 직접 연결에서도 건너뛸 때 일시정지 유지.</li><li>화면·재생 설정 백업과 분리된 초기화.</li></ul><h3>0.3.68 · 앨범 커버</h3><ul><li>앨범 화면의 커버를 누르면 재생 화면과 같은 사진 확대 창이 열립니다.</li></ul><h3>0.3.67 · Windows 작업표시줄</h3><ul><li>아이콘에 마우스를 올리면 커버·곡 정보·진행 시간이 표시됩니다.</li><li>미리보기에서 이전·재생/일시정지·다음·정지를 제어합니다.</li></ul><h3>0.3.66 · 설정</h3><ul><li>로고·버전·도움말·변경 사항·라이선스를 정보 화면에 모았습니다.</li><li>오프라인·캐시 관리에 설정 탭에서 바로 접근할 수 있습니다.</li><li>화면 설정을 파일로 백업하고 미리 확인한 뒤 복원할 수 있습니다.</li></ul><h3>0.3.65 · 가사와 재생</h3><ul><li>가사 클릭으로 시점 이동, 현재 가사 강조, 곡별 싱크 보정.</li><li>화면 크기에 맞는 전체 가사·5문단 미리보기.</li><li>0.5~2배속과 수면 타이머·현재 곡 마무리.</li></ul></div>}
      {section==='privacy'&&<div className="about-document"><h3>이 기기</h3><p>화면 설정과 곡별 가사 보정은 이 앱·브라우저에 저장됩니다. 설치형 앱의 서버 주소와 로그인 정보는 기기의 연결 저장소에서 관리합니다. 직접 연결·오프라인의 곡 목록과 사용자 기록도 기기에 저장될 수 있습니다.</p><h3>연결한 서버</h3><p>음원·목록·커버·가사를 연결한 서버에 요청합니다. Core 공유 재생의 큐와 청취 기록은 Core 서버가 관리합니다. 직접 연결에서는 지원되는 기록 변경을 해당 서버에 보냅니다.</p><h3>사용자가 내보내는 파일</h3><p>설정 백업은 표시 개수·메뉴 접기·앨범 보기·이전 버튼·믹스 곡 수·화면 유지만 포함합니다. 아래 환경 정보에는 서버 주소·계정·비밀번호·토큰·기기 식별자가 포함되지 않습니다.</p></div>}
      {section==='licenses'&&<div className="about-document"><p>Music Core · GNU GPL v3</p><details><summary>Music Core 라이선스 전문</summary><pre>{license}</pre></details><details><summary>Controller 라이브러리</summary><pre>{notices+'\n\n'+idbNotice}</pre></details></div>}
    </>:<><header className="about-brand"><span className="about-logo"><Disc3 size={62} strokeWidth={1.5}/></span><div><h2>Music Core</h2><p>{platform} · 공통 화면 {__MUSIC_CORE_VERSION__}</p></div></header><div className="about-links">{sections.map(item=><button className="settings-link" key={item.id} onClick={()=>choose(item.id)}><item.icon size={21}/><span><strong>{item.label}</strong><small>{item.description}</small></span><ChevronRight size={18}/></button>)}
      <button className="settings-link" onClick={()=>window.dispatchEvent(new Event('music-core-check-update'))}><History size={21}/><span><strong>업데이트 확인</strong><small>새 버전 확인 · 설치는 선택</small></span><ChevronRight size={18}/></button>
      <button className="settings-link" onClick={()=>setNotice('앱 평가 링크는 스토어 공개 후 연결됩니다.')}><Star size={21}/><span><strong>이 애플리케이션 평가</strong></span><ChevronRight size={18}/></button>
      {external.map(item=><a className="settings-link" key={item.label} href={item.href} target="_blank" rel="noopener noreferrer" onClick={e=>{e.preventDefault();void openLink(item.href);}}><BookOpen size={21}/><span><strong>{item.label}</strong></span><ChevronRight size={18}/></a>)}
    </div><div className="about-support"><h3>환경 정보</h3><p>문제를 설명할 때 버전과 실행 환경을 함께 전달할 수 있습니다.</p><div className="row"><button onClick={()=>void copy()}><Copy size={16}/>환경 정보 복사</button><button onClick={()=>setReport(v=>!v)}>{report?'접기':'내용 보기'}</button></div>{report&&<textarea aria-label="환경 정보" readOnly value={summary} onFocus={e=>e.target.select()} rows={4}/>}<p role="status">{notice}</p></div></>}
  </section>;
}
