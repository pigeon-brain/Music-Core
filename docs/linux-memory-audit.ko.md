# Linux 플레이어 메모리 확인 / 2026-10-04

## 측정 경계

Ubuntu 24.04 x86_64 / WSL2 / WSLg의 실제 Linux Electron 44.5.1 패키지 0.3.86을 사용했다. Windows의 프로세스 수치를 Linux 수치로 옮기지 않는다. 기본 Linux 배포물에는 Python 로컬 Core가 없으므로 이번 검사는 독립 파일 플레이어다. 사용자 음악·연결 설정을 사용하지 않고 별도 임시 프로필과 생성한 180초 96kHz·24bit·스테레오 FLAC을 사용했다.

Linux `/proc/<pid>/smaps_rollup`의 `Rss`, `Private_Clean + Private_Dirty`, `Pss`를 앱 프로세스별로 읽고 합산한다. CPU는 프로세스 user/system 시간 증가량을 실제 경과 시간으로 나눈 한 코어 기준이다. Electron main·zygote·renderer·GPU·network·audio 및 앱에 속한 crash handler를 포함한다. RSS 합계는 공유 페이지를 중복 계산하므로 USS·PSS를 함께 제시한다. WSLg compositor·PulseAudio·Windows host 사용량은 앱 합계에 포함하지 않는다. 이 호스트들의 사용량은 별도로 측정하지 않았다.

WSLg의 기본 RDP sink에서는 앱 재생 시계가 30초 측정 동안 36.992→37.040초만 진행했고 모니터 PCM은 0이었다. 이 실행의 메모리 자료는 진단용으로만 보존하며 정상 연속 재생의 CPU 또는 목표 달성 근거로 사용하지 않는다. 이후 기본 출력을 바꾸지 않고 별도 임시 PulseAudio null sink를 만들고 테스트 앱의 스트림 하나만 옮겼다. 모니터 PCM RMS 0.01768·peak 0.02600으로 비무음 디코딩과 출력 스트림을 확인했다. null sink로부터 DAC 출력이나 실제 스피커 청음을 확인했다고 주장하지 않는다. 소스는 96kHz지만 PulseAudio 스트림 협상 형식은 float32·2채널·44.1kHz였다.

## 실제 upstream 소스 대조

- Feishin / GPL / 고정 커밋 `e62242824d8a6edcc43b5c3e83424496eaad3ca4`, [`src/main/features/core/player/index.ts`](https://github.com/jeffvli/feishin/blob/e62242824d8a6edcc43b5c3e83424496eaad3ca4/src/main/features/core/player/index.ts): 82~102행의 기본 mpv 인수, 146행 이후 `audio_only`, `auto_restart`, 218~265행의 종료를 직접 읽었다. 기본 선행 playlist 읽기, 네트워크 제한과 재연결, 정상 종료 3초 후 SIGTERM 및 IPC 소켓 정리를 구분한다. 별도 디코더와 종료 계약을 참고할 수 있지만 mpv 추가가 Electron GPU 메모리 비용을 제거한다고 볼 수 없다. GPL 코드를 편입하지 않았다.
- Chromium / BSD / 고정 커밋 `504acb739ebc52a8056ea15c7de444851c1e808f`, [`media/base/demuxer_memory_limit.h`](https://github.com/chromium/chromium/blob/504acb739ebc52a8056ea15c7de444851c1e808f/media/base/demuxer_memory_limit.h), [`demuxer_memory_limit_default.cc`](https://github.com/chromium/chromium/blob/504acb739ebc52a8056ea15c7de444851c1e808f/media/base/demuxer_memory_limit_default.cc): 오디오 demuxer 기본 상한 12MiB를 확인했다. 이것은 앱 전체 RSS 또는 압축된 전송 데이터 캐시의 상한이 아니다.
- 같은 Chromium 커밋의 [`third_party/blink/renderer/platform/media/multi_buffer_data_source.cc`](https://github.com/chromium/chromium/blob/504acb739ebc52a8056ea15c7de444851c1e808f/third_party/blink/renderer/platform/media/multi_buffer_data_source.cc): 32~51행의 preload 2~50MiB와 전방 pin 기본 25MiB, 323~327행의 재생 후 AUTO 전환, 731~784행의 bitrate·이전 다운로드·pin 영역을 고려하는 실제 계산을 읽었다. 따라서 HTML `preload=metadata`만 바꿔 이미 재생 중인 데이터 메모리가 크게 줄었다고 해석하지 않는다. 이 고정 커밋을 현재 Electron 바이너리의 모든 세부 동작과 동일하다고 주장하지 않는다.

## 자체 코드에서 확인한 점

- `platforms/desktop/main.cjs`는 Windows에서만 기본 하드웨어 합성을 끈다. Linux는 기본 GPU 정책을 유지하며 실제 가속 여부는 드라이버 확인이 필요하다. Windows의 GPU 절감 결과를 Linux에 자동 적용할 수 없다. 샌드박스·contextIsolation·단일 공통 Controller는 유지된다.
- `player-protocol.cjs`의 로컬 재생은 `registerFileProtocol` 네이티브 파일 loader를 사용한다. 메인 Node에서 음원 전체를 arrayBuffer/Buffer로 복사하는 경로는 아니다. 원격 재생은 Chromium `net.fetch`의 취소 가능한 응답을 전달한다. 이 기존 경로를 별도 Node 파일 스트림으로 되돌리면 메인 메모리가 증가할 위험이 있다. deprecated 파일 프로토콜의 향후 Electron 업데이트 회귀 검사는 별도 필요하다.
- 연결 전환은 기존 창을 이동하며 `legacy-storage.cjs`의 일회성 숨김 창은 `finally`에서 destroy된다. 현재 소스에서 상시 추가 Controller 창을 찾지 못했다.
- `ArtworkThumbnails`는 원본 nativeImage를 캐시에 보관하지 않고 JPEG 결과를 최대 32개·4MiB로 제한한다. 원본 디코딩과 resize의 임시 픽셀 할당은 그 4MiB 한도에 포함되지 않는다. 실제 큰 커버에서 발생하는 피크와 allocator 잔류는 별도 실측이 필요하다.
- `MetadataReader`는 parser를 worker 하나로 제한하고 마지막 작업 1초 후 worker를 종료한다. 초기 스캔·커버 요청 직후의 수치와 정상 재생 수치를 구분해야 한다.
- Linux 출력 정보 조회는 15초 캐시와 진행 중 요청 공유가 있고, `pw-dump` 실패 시 `pactl`로 되돌아간다. 운영 환경에서 실패 재시도에 CPU 비용이 있는지는 실환경 측정이 필요하다. 이번 null sink 출력 검사를 실제 DAC 지원 완료로 표현하지 않는다.

## 결과와 적용 판단

| 실행 조건 | RSS 합계 MiB | USS MiB | PSS MiB | 한 코어 CPU % |
|---|---:|---:|---:|---:|
| 기본 앱 GPU 정책, 임시 null sink, 30초 | 627.06 | 243.31 | 350.09 | 3.92 |
| `--disable-gpu`, 임시 null sink, 첫 30초 | 739.99 | 223.82 | 355.21 | 3.99 |
| `--disable-gpu`, 전후 시계 기록, 반복 30초 | 749.42 | 229.02 | 361.29 | 2.82 |

첫 비교에서 소프트웨어 합성은 USS 약 19.49MiB(8.0%)를 줄였으나 RSS 합계는 112.92MiB 늘었다. 메모리 공유·프로세스 구성·워밍업 및 Linux GPU 구현의 비용이 있으므로 Windows 결과와 같은 폭의 개선을 주장하지 않는다. 기본 합성의 마지막 snapshot에서 main USS 약 53.68MiB·renderer 약 84.69MiB·GPU 약 79.90MiB였다. 소프트웨어 합성의 GPU도 약 52.65MiB를 사용했다. `mpv`를 넣거나 오디오 preload만 바꾸는 것으로 이 비용이 없어질 근거는 없다.

기본 앱 GPU 정책 실행은 비무음 PCM과 이후 163.54초까지 진행한 재생 위치를 확인했으나 측정 호출 직전·직후 시계를 함께 저장하지 않았다. 첫 소프트웨어 실행도 동일 fixture와 출력 연결을 확인했으나 뒤의 UI 검사 시점에는 곡이 이미 끝났으므로, 별도 전후 시각을 남긴 반복 측정으로 연속 재생 조건을 보완했다. 반복 측정은 전후 기록을 포함한 80.221초 동안 재생 위치 30.000→112.793초 진행, 양쪽 모두 paused=false·error=null, 비무음 PCM을 확인했다. 샘플 자체는 그 구간 안의 30초다. 소프트웨어 합성 반복의 main USS 62.00MiB·renderer 87.02MiB·GPU 52.68MiB·audio 12.64MiB·network 11.82MiB를 확인했다. 위 비교는 동일 워밍업 시간을 엄밀히 맞춘 성능 차이의 확정값으로 사용하지 않는다.

탐색 75초·일시정지·재개 후 오류 없음과 소프트웨어 합성의 실제 화면을 확인했다. 스크롤 입력도 전달했지만 한 곡 fixture이므로 대규모 목록 스크롤의 성능을 검증한 것은 아니다. 네이티브 Wayland·다른 GPU/드라이버·Linux 실제 DAC·다른 배포판·원격 서버 재생·로컬 Core 포함 실행은 미검증이다.

현재 근거로 Linux 기본 합성을 바꾸지 않는다. RSS 600MiB·USS 150MiB 목표가 달성됐다고 보고하지 않는다. 강제 working-set trim·강제 GC·샌드박스 해제·전역 오디오 기본값 변경을 적용하지 않았다.

원시 측정·전후 재생 시계·PCM·화면 확인 자료는 업로드 대상과 분리한 로컬 `output`에 보존한다. 테스트 앱·추출 디렉터리·임시 프로필·음원 복사본을 제거했고, 테스트용 null sink 모듈도 해제했다. 기존 사용자 음악·프로필과 기본 오디오 출력은 변경하지 않았다.

추가 0.3.87의 실제 driver·allocator 분해는 [Linux renderer 보고서](linux-renderer-memory.ko.md)에 기록했다. 이전 driver 상태를 소급 확정하지 않는다.
