# OS 출력 조회와 Bluetooth 권한

## 현재 제공 범위

Android **0.3.27-dev / versionCode 29**, Windows/Linux x64 포터블 앱 **0.3.27**. 공통 React Controller와 Core를 사용하며 OS별 코드는 권한·출력 조회 어댑터다. 데스크톱 재생은 Electron의 Chromium 오디오 경로를 사용한다. WASAPI 독점 재생, 직접 ALSA 디코더, DSP, 멀티룸은 포함하지 않는다.

## Android 사용법

1. 기존 앱 위에 `output/android/MusicCore-0.3.27-dev.apk`를 설치한다. 앱 데이터는 유지한다.
2. **서버 관리 → 전송 품질 → Bluetooth 정보 접근**에서 **근처 기기 허용**을 누른다. Android 12 이상은 시스템 권한 창에서 허용한다. 거절했던 경우 **앱 권한 설정 열기**를 사용한다.
3. Android에 이미 페어링된 기기를 선택하고 **조회용 기기 등록**을 누른다. 시스템 Companion Device 화면에서 등록을 승인한다.
4. 그 기기로 곡을 재생한다. **전송·출력 정보**에서 실제 AudioTrack 출력과 코덱 구성 또는 조회 불가 사유를 확인한다.

**조회 등록 해제**는 Music Core의 Companion 연결만 해제한다. Bluetooth 페어링은 유지한다. 권한/등록을 거절해도 기존 재생 기능은 사용할 수 있다. 기기 주소는 앱 내부 조회·등록에만 사용하며 Core로 보내지 않는다.

`BLUETOOTH_CONNECT`와 Companion 등록은 사용자 승인으로 진행한다. `getCodecStatus`는 일반 공개 SDK가 아니므로 OS가 허용하는 경우에만 보통의 reflection 호출로 조회한다. 숨김 API 제한 해제, 루트, 시스템 전용 권한 부여는 사용하지 않는다. 실제 AudioTrack의 주소와 연결된 A2DP 기기가 일치해야 조회하며, LE Audio·통화 SCO 등은 이 조회 대상이 아니다. 삼성/Android 버전별 성공 여부는 실기기 검증이 남아 있다.

성공하면 코덱 이름과 단일 값으로 확인된 샘플레이트·비트 깊이를 표시한다. 코덱의 가능 값 목록을 현재 설정으로 표시하지 않는다. **무선 링크의 실제 kbps는 측정하지 않는다.** 따라서 Bluetooth 256 kbps는 계속 사용자가 바꿀 수 있는 전송 기본값이다.

## Windows 사용법

`output/MusicCore-0.3.27-windows-x64.zip` 전체를 풀고 `MusicCore.exe`를 실행한다. exe만 따로 이동하지 않는다. .NET 설치는 필요 없다. Tailscale이 연결된 상태에서 기본 Core 주소를 연다.

**이 기기에서 재생**으로 출력을 가져온 다음 전송 품질 화면을 확인한다.

- 현재 앱 프로세스의 WASAPI 세션과 연결된 실제 출력 장치를 찾는다. 일시정지 세션도 구분한다.
- **OS 출력 설정**은 Windows 장치의 사용자 설정 형식이다. **OS 믹서**의 float 형식과 별도로 표시한다.
- 재생 세션이 없으면 기본 장치를 표시하되 **앱의 재생 경로 확인 전**이라고 표시한다. 이 상태의 형식은 자동 변환 한도로 사용하지 않는다.
- 출력 세션이 여러 장치에 걸치거나 장치를 찾지 못하면 단일 경로로 확정하지 않는다.
- Windows에서는 Bluetooth/USB 종류와 Bluetooth 코덱은 아직 판별하지 않는다. 제품명만으로 추정하지 않는다.

### Windows에서 장치가 없다고 나오는 경우

현재 로그인 세션이 원격 데스크톱에서 끊긴 상태면 원격 오디오가 사라질 수 있다. 원격 연결을 유지하고 클라이언트의 소리 재생 설정을 확인한다. 메인 PC에서 직접 사용할 때는 그 로그인 세션에서 앱을 실행한다. 관리자 권한 부여나 드라이버 재설치를 먼저 시도하지 않는다.

앱은 세션 연결 끊김·조회 권한 거부·기본 출력 없음·기타 API 오류를 구분한다. 원격 장치는 Windows의 RemoteNetworkDevice 속성으로 식별하고 수신 기기의 실제 DAC 설정과 구분한다. **출력 기기 선택** 팝업에도 Core의 실제 MP3/원본 전송과 OS 출력 설정을 표시한다.

앱 시작 시 Controller HTML을 서버에 다시 확인한다. **Music Core → 다시 불러오기**도 캐시를 무시하고 갱신한다. 로그인/전송 설정 저장소는 지우지 않는다. 음원·커버·해시 파일 캐시는 유지한다.

진단이 필요하면 배포 폴더의 `resources/app/native/OutputProbe.exe --diagnostic`을 실행한다. 이 옵션은 세션 상태·프로토콜·고유 장치 수·API 실패 단계/HRESULT를 표시한다. 앱 PID들을 쉼표로 함께 넘기면 일치하는 오디오 세션과 순간 피크를 추가한다. 해당 진단 정보는 Core에 업로드하지 않는다.

## Linux 사용법

`output/MusicCore-0.3.27-linux-x64.tar.gz`를 풀고 데스크톱 사용자 세션에서 `./MusicCore`를 실행한다. root 실행이나 `--no-sandbox` 옵션을 사용하지 않는다. GUI와 Chromium 실행 라이브러리, 사용자 PipeWire 서비스 및 `pw-dump`가 필요하다. 배포판에 따라 PipeWire 도구 패키지가 다르며 `command -v pw-dump`로 확인할 수 있다.

- 앱 PID의 오디오 스트림부터 활성/일시정지 Link를 따라 실제 Sink를 찾는다. 기본 Sink 이름만으로 현재 출력을 확정하지 않는다.
- **OS 출력 설정**에는 장치의 협상된 Format을 표시한다. 일반 그래프의 처리 주파수를 장치 형식으로 바꾸어 표시하지 않는다.
- PipeWire가 제공하면 USB/Bluetooth 종류와 Bluetooth 코덱 이름을 표시한다. 무선 링크 kbps는 측정하지 않는다.
- PipeWire/PID/연결이 확인되지 않으면 사유를 표시하고 출력 형식 자동 제한을 적용하지 않는다. PulseAudio만 사용하는 환경의 조회 어댑터는 아직 없다.

## 전송 정책 연결

**자동** 모드에서 실제 앱 출력 경로가 확인되면 장치 지원 한도와 OS 출력 설정 중 낮은 샘플레이트를 적용한다. 샘플레이트만 낮추는 경우 FLAC으로 리샘플링하고, 네트워크/사용자 kbps 상한을 넘으면 MP3로 변환한다. 리샘플링도 원본 PCM을 변경한다. 사용자는 **항상 원본**이나 **상한 직접 지정**으로 자동 제한을 덮어쓸 수 있다.

조회는 약 4초 단위로 합치고 동시에 같은 네이티브 프로세스를 중복 실행하지 않는다. 실행 제한은 6초이며 실패하면 이전 장치 값을 새 측정값처럼 유지하지 않는다. 링크/PCM 표시값만 바뀌었을 때 곡을 계속 다시 여는 현상은 방지한다. 데스크톱 네트워크 자동 감지가 안 되면 기존 종량제 기본값 192 kbps를 적용하며, 유선/Wi-Fi PC는 **항상 비종량제로 사용**을 직접 선택할 수 있다.

## 검증 범위

- 0.3.27 수정: Windows 오류 분류 **6개**, Controller 전송/출력 관련 **9개** 통과. 공통 출력 팝업과 HTML 재검증을 추가했다.
- 0.3.26 기준: Core 전송·준비 전환 **26개**, Controller **40개**, Android 관련 **33개**, Linux 경로 판정 **3개** 통과. TypeScript/Vite, APK, Windows/Linux x64 패키지 빌드 완료.
- 운영 DB 복원본/실제 FFmpeg 및 배포 후 API 검증: 출력 메타데이터 왕복, 원본 SHA-256·Range 바이트 일치, 24bit PCM 보존 및 48kHz 리샘플 출력 확인. 기존 사용자 데이터 보존, 스키마 `d397a0e50861` 유지.
- Windows 원격 세션이 연결된 동안 동일 조회기에서 원격 오디오 44.1kHz/16bit/2채널과 믹서 32bit float를 읽었다. 연결이 끊기면 WTS state 4, 기본 장치 HRESULT 0x80070490, 장치 0개와 Windows 입력 도구의 GetCursorPos 접근 거부가 재현됐다. Electron 앱 테스트로 창 로딩·Tailscale 자동 인증·출력 전환·재생/일시정지·재생 위치 진행·새 출력 안내를 확인했다. 단절 후의 디코더 시간 진행을 실제 스피커 출력으로 간주하지 않는다. 이후 연결된 원격 세션에서 앱 PID에 일치하는 활성 WASAPI 세션, 양수 피크 0.961/1.000/0.994, 44.1kHz/16bit/2채널·float32 믹서의 앱 표시, UI 재생/일시정지를 확인했다. 수신 기기 물리 DAC 형식은 이 검증 범위에 포함하지 않는다. 근거: `output/windows-output-live.json`, `windows-output-active.png`.
- Android 새 APK 설치/권한 창/CDM/버즈 코덱과 Linux 실제 재생 환경 검사는 아직 하지 않았다. 실제 장치가 제공하는 값과 최종 아날로그 출력 음질은 파일 해시 검사와 별개다.

## 구현·배포 위치

- Android: `platforms/android/.../BluetoothDetails.kt`, `MainActivity.kt`, `PlaybackRoute.kt`.
- 공통 화면: `controller/src/playback/BluetoothAccess.tsx`, `streamQuality.ts`, `StreamSettings.tsx`.
- 데스크톱: `platforms/desktop/main.cjs`, `preload.cjs`, `outputs.cjs`, `native/windows/Program.cs`.
- Core: `core/stream_quality.py`, 운영 계약 검증: `deploy/verify-stream-quality.py`.
- 서버 복구점: `/path/to/music-core-backup`. 코드/설정 복구 시 기존 DB는 유지한다.
- 최신 웹/APK 배포 검증: `output/windows-output-final.json`, 데스크톱 배포물: `output/windows-output-desktop.json`, UI·세션 증거: `output/windows-output-ui.json`. 0.3.26의 최초 검증은 기존 native-output 보고서에 남긴다.
