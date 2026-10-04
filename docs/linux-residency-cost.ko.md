# Linux 재생 메모리 비용 분해

2026-10-04, 최종 **0.3.90 배포 파일**을 Ubuntu 24.04 / WSLg / llvmpipe에서 실행했다. 같은 1250×850 창, 독립 파일 재생, 960px 커버, 원본 96kHz/24bit FLAC 조건이다. CDP를 분리하고 idle·재생에서 `/proc` full smaps를 각각 한 번 읽었다. 소스 수정의 개선율이나 새 CPU 벤치마크가 아니다.

## 한 시점의 실제 관측

단위 MiB. 각 프로세스의 메모리를 합했다. 순차 수집에 약 0.164초가 걸리므로 모든 페이지를 동시에 고정한 관측은 아니다.

| 상태 | USS | RSS | PSS | Private Clean | Private Dirty |
| --- | ---: | ---: | ---: | ---: | ---: |
| idle | 230.38 | 669.96 | 355.95 | 136.93 | 93.45 |
| 재생 | 258.72 | 773.12 | 391.37 | 138.87 | 119.86 |

전후 재생 위치는 69.023870→84.252083초, 실제 경과는 15.228초였다. 차이는 0.000213초이며 paused=false/error=null이었다. 임시 null sink의 PCM은 RMS 0.017680 / peak 0.026032로 비무음이었다. 출력 협상은 float32le / 2채널 / 44.1kHz다. 물리 GPU·DAC 및 실제 96kHz DAC 출력은 미검증이다.

| 재생 프로세스 역할 | USS | RSS | PSS |
| --- | ---: | ---: | ---: |
| main | 69.65 | 175.79 | 100.54 |
| renderer | 73.43 | 164.36 | 103.02 |
| GPU | 88.41 | 155.73 | 109.29 |
| network | 13.21 | 80.22 | 26.51 |
| audio | 12.71 | 72.32 | 23.89 |
| zygote 합계 | 1.30 | 124.71 | 28.13 |

## 코드 페이지와 앱 보유 메모리

- GPU의 그래픽 라이브러리 resident 합계는 **72.54MiB**로 GPU USS의 약 82%였다. LLVM 57.56MiB는 Private Clean 50.96 + Dirty 6.60이었다. gallium 9.96MiB, lavapipe 2.73MiB도 포함된다. 이 합계는 idle·재생에서 같았다. 큰 커버나 JS 객체 누수만으로 이 비용을 설명할 수 없다.
- 전체 MusicCore 실행파일 매핑 합계는 **RSS 464.43 / PSS 178.07 / USS 75.59MiB**였다. 공유 페이지가 여러 프로세스의 RSS에 반복 산입된다. RSS 합계가 실제 독점 물리 메모리와 같다는 뜻은 아니다.
- RSS−PSS 381.75MiB도 앱 내부 중복 물리 페이지의 정확한 크기가 아니다. PSS는 앱 밖의 공유 프로세스까지 고려해 나눈다. USS·RSS·PSS를 각각 유지해 보고한다.
- main의 PartitionAlloc 이름 매핑은 13.96MiB, V8 이름 매핑은 8.54MiB였다. renderer는 각각 25.16 / 11.02MiB다. 이 범주는 제품 객체 외의 런타임 데이터도 포함하며, 이름 없는 매핑도 별도로 있다. Private Dirty 119.86MiB 전체를 안전하게 회수할 수 있다고 가정하지 않는다.

기존 최종 40표본의 전체 중앙값은 files USS257.11/RSS769.08, local USS348.50/RSS862.38MiB였다. **GPU 외 USS 중앙값도 files 168.10MiB**였다. GPU 비용만으로 USS150 목표 미달을 설명하거나 앱 자체의 보유 경로 조사를 끝낼 수 없다. 기본 GPU 정책·샌드박스·오디오 버퍼를 바꾸거나 GC/trim을 적용하지 않았다.

## 수집과 검증 경계

`/proc/PID` 디렉터리 FD를 열고 PID 시작 tick·UID·실행파일·소유 nonce를 확인했다. renderer NoNewPrivs=1 / Seccomp=2를 확인하고, 수집 전후 프로세스 구성과 identity가 바뀌면 성공 결과를 쓰지 않는다. 커널 관측의 의미와 race 경계는 [기존 Linux 분석](linux-memory-audit.ko.md) 및 Linux `v6.18`의 [task_mmu.c](https://github.com/torvalds/linux/blob/v6.18/fs/proc/task_mmu.c), [proc 문서](https://github.com/torvalds/linux/blob/v6.18/Documentation/filesystems/proc.rst)를 읽어 비교했다. 해당 커널 소스를 실제 WSL 바이너리와 동일하다고 주장하지 않는다.

원시 smaps·전후 시계·PCM·분해 JSON 및 SHA-256은 Git에서 제외한 로컬 `output`에 보존한다. 테스트 프로세스 전부 종료, 자체 null sink 해제, 자체 프로필·fixture 삭제를 확인했다. 사용자 앱·음악·출력 설정을 변경하지 않았다. Core 시작 비용은 [별도 조사](core-memory-cost-audit.ko.md), 최신 전체 성능 수치는 [성능 비교](performance.ko.md)의 해당 버전 표를 기준으로 한다.
