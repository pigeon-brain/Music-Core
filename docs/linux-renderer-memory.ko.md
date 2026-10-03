# Linux renderer·GPU 메모리 분해 / 0.3.87

## 확인한 실행 조건

2026-10-04에 Ubuntu 24.04 / WSL2 / WSLg에서 배포된 Linux x86_64 0.3.87 아카이브를 별도 임시 폴더에 풀었다. Chromium renderer 샌드박스·공통 Controller·네이티브 파일 프로토콜·기본 앱 GPU 정책을 유지했다. 사용자 프로필·음악을 사용하지 않았고, 기존에 확인한 SHA-256과 같은 180초 96kHz·24bit·2채널 생성 FLAC을 사용했다. 기본 출력은 변경하지 않고 테스트 앱의 오디오 스트림 하나만 자체 임시 PulseAudio null sink에 연결했다.

**기본 정책과 실제 하드웨어 가속은 다른 정보다.** 이 실행에서 Chromium `SystemInfo.getInfo`는 ANGLE/Mesa `llvmpipe (LLVM 20.1.2)`를 보고했고, `gpu_compositing`, `rasterization`, `video_decode`가 `disabled_software`였다. 따라서 아래 수치는 기본 앱 정책으로 실행한 WSLg의 소프트웨어 대체 경로다. 네이티브 Linux 데스크톱 GPU의 하드웨어 가속 비용으로 일반화할 수 없다. 이전 0.3.86 검사 당시 이 드라이버 정보를 저장하지 않았으므로 당시 실효 가속 상태를 새 측정으로 확정하지 않는다.

## tracing 없는 실제 실행 스냅샷

| 상태 | RSS 합계 MiB | USS MiB | PSS MiB |
|---|---:|---:|---:|
| 재생 전 기본 화면 | 657.96 | 221.49 | 346.86 |
| FLAC 실제 재생 | 769.64 | 257.65 | 391.12 |

이는 `/proc/<pid>/smaps`를 읽은 한 시점의 값이며 30초 중앙값 또는 새 CPU 측정이 아니다. 재생 전후 위치는 146.765→160.746초, 실제 경과는 13.983초였고 양쪽 모두 paused=false·error=null이었다. 자체 null sink의 1초 PCM은 RMS 0.01768·peak 0.02606이었다. 비무음 디코딩과 재생 진행은 확인했으며 실제 DAC 출력은 확인하지 않았다. WSLg host·PulseAudio 서버는 앱 합계에서 제외했다. RSS 합계의 공유 페이지 중복을 고려해 PSS도 함께 기록했다.

| 재생 프로세스 | RSS MiB | USS MiB | PSS MiB |
|---|---:|---:|---:|
| main | 168.31 | 65.11 | 95.20 |
| renderer | 180.34 | 87.16 | 118.38 |
| GPU | 150.76 | 79.67 | 102.37 |
| network | 74.48 | 11.76 | 23.95 |
| audio | 70.76 | 12.71 | 23.30 |

별도 zygote 세 개의 USS 합계는 약 1.25MiB였다. 이 실행에 tracing 프로세스는 없었다. 진단을 위해 이전에 시작했던 tracing 실행은 앱을 다시 시작해 분리했으며 목표 수치에 섞지 않았다. RSS 600MiB·USS 150MiB 목표를 달성했다고 보고하지 않는다. 0.3.86의 중앙값과 이번 스냅샷을 버전 개선율로 계산하지 않는다.

## GPU 80MiB의 실제 구성

재생 GPU USS 79.67MiB 중 그래픽 라이브러리의 unique resident 페이지가 약 63.56MiB였다. 가장 큰 매핑은 다음과 같다.

| 매핑 | Private_Clean MiB | Private_Dirty MiB | RSS MiB |
|---|---:|---:|---:|
| libLLVM.so.20.1 | 42.13 | 6.60 | 48.73 |
| libgallium Mesa | 8.81 | 1.15 | 9.96 |
| libvulkan_lvp.so | 2.13 | 0.61 | 2.73 |
| `[anon:partition_alloc]` | 0 | 10.85 | 11.29 |

USS는 해당 프로세스만 사용하는 깨끗한 파일 페이지도 포함한다. 이 값 전체를 앱이 보유한 커버 픽셀·JS 객체·해제되지 않은 GPU texture로 해석하지 않는다. 깨끗한 파일 페이지는 커널이 회수할 수 있지만 강제로 회수해 표시 수치만 줄이는 방식을 최적화로 사용하지 않았다. 더 무거운 메모리 진단 실행에서는 그래픽 라이브러리 USS가 72.39MiB였다. 진단 호출 자체도 추가 코드 페이지를 resident로 만들 수 있어 원시 진단값과 정상 실행값을 구분한다.

main은 V8 이름 매핑 USS 9.39MiB·PartitionAlloc 약 13.22MiB, renderer는 V8 이름 매핑 USS 18.59MiB·PartitionAlloc 약 30.31MiB였다. 이름이 붙은 V8 매핑에는 sandbox 영역·pointer table·코드·다른 할당이 포함될 수 있으므로 JS heap만으로 간주하지 않는다. main의 실행 파일 매핑도 Private_Clean 21.40MiB·Private_Dirty 7.04MiB였으며 renderer는 각각 30.57MiB·0.29MiB였다. 모든 USS를 브라우저 heap으로 설명할 수 없다.

## 강제 GC 없는 allocator 진단

별도의 기본 정책 실행에서 CDP memory-infra dump를 `deterministic:false`로 요청했다. tracing service가 약 23MiB USS를 추가했으므로 아래는 원인 분해 자료이며 정상 앱 목표 수치가 아니다. 각 provider는 계층·공유 ownership이 겹치므로 아래 행을 서로 더하지 않는다.

| 재생 중 provider | 보고한 할당 MiB |
|---|---:|
| renderer V8/main/heap | 6.48 |
| main V8/utility/heap | 8.00 |
| media/webmediaplayer 전체 | 8.25 |
| media data_source | 7.38 |
| media demuxer | 0.70 |
| media audio | 0.18 |
| GPU shared_images | 7.50 |
| renderer cc | 8.07 |
| renderer Skia resource cache | 0.20 |

이 한 곡에서는 디코더·전송 버퍼와 JS heap이 100MiB의 절감 가능량을 설명하지 않는다. `max-old-space-size`·강제 GC·JIT 해제·오디오 버퍼 축소로 목표를 달성할 수 있다고 추정하지 않는다. 실제 큰 라이브러리의 offscreen image 보유는 별도 자료로 확인해야 한다.

## 고정 upstream 실제 소스 대조

- Electron 44.5.1 / MIT / `19c601167d4ae75989938416c18ed81eb21c6020`: [`DEPS`](https://github.com/electron/electron/blob/19c601167d4ae75989938416c18ed81eb21c6020/DEPS)에서 Chromium 152.0.7977.130을 확인했다. [`electron_api_web_contents.cc`](https://github.com/electron/electron/blob/19c601167d4ae75989938416c18ed81eb21c6020/shell/browser/api/electron_api_web_contents.cc) 2111~2117·2833~2905행은 `backgroundThrottling:false`가 scheduler뿐 아니라 `disable_hidden_`으로 숨김 widget 처리도 막는 것을 보여 준다. 이미 Controller에서 숨김 UI 갱신을 줄여도 Chromium widget의 생명주기와는 다른 경계다.
- Chromium / BSD / `2c592105bbcd9490a9894df48d0fe59b2c512651`: [`tracing_handler.cc`](https://github.com/chromium/chromium/blob/2c592105bbcd9490a9894df48d0fe59b2c512651/content/browser/devtools/protocol/tracing_handler.cc) 1013~1043행은 deterministic=true만 ForceGc로 보낸다. [`v8_isolate_memory_dump_provider.cc`](https://github.com/chromium/chromium/blob/2c592105bbcd9490a9894df48d0fe59b2c512651/gin/v8_isolate_memory_dump_provider.cc) 163~178행은 ForceGc 때만 LowMemoryNotification을 호출하고 그 외에는 heap 통계를 읽는다. 이번 진단은 해당 분기를 사용하지 않았다.
- 같은 Chromium의 [`web_media_player_impl.cc`](https://github.com/chromium/chromium/blob/2c592105bbcd9490a9894df48d0fe59b2c512651/third_party/blink/renderer/platform/media/web_media_player_impl.cc) 3442~3533행은 audio·video·data source·demuxer를 나누어 보고한다. 위 실제 provider 값을 그 계약과 대조했다. [`shared_context_state.cc`](https://github.com/chromium/chromium/blob/2c592105bbcd9490a9894df48d0fe59b2c512651/gpu/command_buffer/service/shared_context_state.cc) 1063~1108행은 OS memory pressure에 따른 unlocked GPU 자원·전체 자원 정리를 구분한다. 임의 pressure 주입으로 driver 코드 매핑을 제거하는 최적화를 만들지 않았다.
- Feishin / GPL / `5c169aca8d550032c9aa6e8e2b9f624d03d42fec`: [`full-screen-player-queue.tsx`](https://github.com/jeffvli/feishin/blob/5c169aca8d550032c9aa6e8e2b9f624d03d42fec/src/renderer/features/player/components/full-screen-player-queue.tsx) 21~31·141~213행에서 선택한 모듈만 렌더하고 무거운 visualizer를 lazy import하는 실제 경계를 읽었다. 코드 편입 없이 선택 표면·무거운 자원 생명주기 원칙만 참고한다. 별도의 mpv 디코더를 쓰는 사실만으로 Mesa/LLVM 매핑이나 전체 앱 메모리가 사라진다고 추정하지 않는다.

## 안전한 후보와 보류 이유

| 후보 | 이번 자료의 판단 |
|---|---|
| offscreen 커버·비활성 패널의 DOM/이미지 자원 보유 제거 | 실제 대규모 라이브러리에서 parent의 이미지 분석과 연결할 우선 후보. 한 곡의 Skia cache 0.20MiB를 근거로 큰 절감량을 주장하지 않는다. |
| 무거운 선택 화면의 지연 import·선택 시 mount | Feishin의 실제 경계와 맞는다. 이번 JS heap은 작아 100MiB 절감 목표의 단독 해법이 아니다. 공통 Controller에서 다룬다. |
| 숨김 창의 Chromium widget 생명주기 복구 | 오디오 lease/watchdog 등 중요한 timer를 먼저 안정적으로 분리해야 한다. backgroundThrottling을 바로 켜면 Core 세션·복구·일시정지 유지에 영향이 있을 수 있어 이번에는 적용하지 않는다. 표시 중 메모리 목표를 해결하는 후보도 아니다. |
| 기존 네이티브 파일 loader 유지 | 음원 전체를 Node heap으로 중계하지 않는 기존 계약을 보존한다. 새 메모리 절감 기능으로 표현하지 않는다. |
| Linux GL 드라이버 변경·강제 소프트웨어 합성·native 디코더 교체 | 실제 driver 비용을 코드 개선으로 숨길 수 없다. 이전 소프트웨어 합성의 RSS 악화를 다시 시험하지 않았다. 시스템 전역 driver/패키지 설정을 바꾸지 않았고 mpv 도입의 절감량도 측정하지 않았다. |

이번 분석으로 Linux 목표 달성을 입증할 새 production 코드 변경은 선택하지 않았다. 실제 Linux GPU·Wayland·DAC·다른 배포판과 대규모 라이브러리 재생은 미검증이다. 원시 smaps·provider trace·전후 시계·PCM은 개인 경로가 포함될 수 있어 Git 제외가 확인된 로컬 `output`에 보존한다. 자체 앱·tracing 프로세스가 남지 않았고 임시 음악·프로필·추출본·분석 스크립트와 null sink를 제거했다. PulseAudio에는 기존 RDPSink만 남았다. 기존 사용자 음악·프로필·시스템 패키지·기본 출력은 변경하지 않았다.

## 이전 문서 표현 정정 지점

`docs/linux-memory-audit.ko.md`의 30행 표 첫 행과 36행의 “하드웨어 합성 실행”은 “기본 앱 GPU 정책 실행”으로 표현해야 한다. 19행의 “Linux는 기본 GPU 경로”에도 실제 가속 상태는 driver 확인이 필요하다는 조건을 덧붙여야 한다. 당시 수치는 그대로 보존하며, 새 0.3.87 드라이버 진단으로 이전 측정의 실효 driver를 소급 확정하지 않는다.
