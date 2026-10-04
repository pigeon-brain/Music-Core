# Android 재생 중 큐 보유 경계 분석

2026-10-04. `0.3.90` 이후 재생 중 객체 보유 후보를 먼저 읽기 전용으로 검토했고, 승인 뒤 Core 네이티브 큐 보유만 축소했다. 초기 읽기 전용 분석에서는 사용자 DB·앱·휴대폰을 변경하지 않았고 Android 검사·APK 빌드를 실행하지 않았다. 실제 휴대폰 USS/RSS, Robolectric heap 또는 Java 객체 크기를 측정하지 않았다. 아래 보유 표는 수정 전의 분석이며, 실제 적용과 새 집중 검사는 마지막 절에 구분한다.

## 소스에서 확인한 보유

| 모드 | 재생 중 유지하는 큐 | 중복·공유의 실제 의미 |
|---|---|---|
| Core 연결 | `CorePlaybackService.state.queue`, `queue`, `playlist`, `CorePlayer.PlayerTimeline` | `state.queue`와 `queue`는 **같은 JSONArray 참조**다. 두 raw 큐 사본으로 계산할 수 없다. `playlist`는 전체 곡의 MediaItemData·MediaItem·표시 metadata를 별도로 만든다. SimpleBasePlayer의 immutable playlist와 timeline은 같은 MediaItemData를 참조한다. Core decoder에는 현재곡 및 승인된 다음곡만 들어간다. |
| 외부 서버 직접 연결 | `DirectPlaybackService.state`의 전체 JSONObject 큐, ExoPlayer 전체큐 | Controller가 보내는 전체 큐는 Kotlin에서 다시 JSON 객체로 파싱된다. ExoPlayer는 모든 항목의 MediaSource와 holder를 만든다. title/album 문자열은 JSONObject에서 MediaMetadata로 그대로 전달할 수 있으며 모든 문자열이 재복제되는 것으로 계산할 수 없다. artist 배열의 표시 문자열은 별도로 생성한다. |
| 저장곡 | `OfflinePlayback.rows`, `playlist`, ExoPlayer 전체큐 | rows는 전체 원문 metadata를 유지한다. MediaItemData 목록과 decoder는 동일 MediaItem을 넘겨받으므로 완전한 세 metadata 사본이라는 주장은 부정확하다. 커버의 압축 thumbnail은 어댑터 playlist의 현재곡 하나에만 넣는다. Core 서비스의 초기 playlist는 artwork 수정 이후 목록과 달라질 수 있지만, 항목 대부분은 동일 참조다. |

공통 Controller의 큐와 네이티브 JSON은 서로 다른 JS/Kotlin 객체 그래프다. `NativeEndpoint.sendDirect()`는 승인한 `queue_version`의 큐를 다시 직렬화하지 않고 `queue:null` hint를 보내며, 동시에 하나의 전송만 수행한다. Core 화면 API 응답과 서비스 자체 2초 poll도 독립된 파싱 경로다. 서비스는 같은 큐 revision에서 기존 JSONArray 및 Media3 표시 목록을 재사용한다. 종료 후 보유 해소는 이전 문서의 변경이며 이번 재생 중 분석과 구분한다.

## Core 후보의 소비자·복구 계약

Core 네이티브 큐에서 원문 metadata 대신 표시용 필드만 유지하는 후보는 다음 경계가 모두 보존되어야 한다.

| 경로 | 현재 소비 | 후보에서 필요한 보존 |
|---|---|---|
| `CorePlaybackService.metadata()`와 `apply()` | track.id, title, artist 배열/문자열, album, duration으로 큐 표시·커버 URI·길이를 구성 | 각 occurrence의 entry.id 및 asset_id, track.id와 네 필드를 같은 순서로 유지. artist는 배열/문자열 형식을 유지한다. |
| `CorePlayer.getState()` / MediaSession | 별도 `playlist`의 전체 5,000곡, MediaItemData UID, 현재 index, 반복·셔플·위치 및 decoder 상태 | 큐 전체 탐색·비현재곡 제목·커버 URI·중복 항목 선택을 보존한다. 현재 구현도 rating/favorite/user_tags를 Media3 metadata에 넣지 않는다. |
| `CorePlayer.handleSeek()` | 선택 index의 queue entry.id | asset ID가 같은 중복곡도 occurrence ID로 선택한다. |
| `MainActivity` API bridge | 별도 `api.exchange()` 응답 원문을 `respond(result)`로 공통 화면에 반환. POST command는 그 응답의 session을 `controllerCommand()` → 내부 apply에도 전달 | 원문을 수정하면 공통 화면의 비현재곡 정보가 줄어든다. 네이티브 전용 snapshot shell 및 metadata 객체를 생성해야 하며 내부 apply 결과를 bridge 응답으로 반환하지 않는다. Main immediate coroutine은 respond보다 먼저 실행될 수 있다. |
| Controller 재연결 | hello는 client/session ID만 반환. 공통 화면의 큐는 Core HTTP와 자체 mergeState/queueHint로 복원 | 서비스의 작은 큐를 외부 반환하면 안 된다. Controller의 전체 metadata는 계속 서버에서 받는다. |
| queue hint / 레거시 서버 | 같은 session/queue_version에서는 큐 생략 가능. queue_version 없는 서버는 version 변경 시 Media3 목록을 재구성 | 작은 큐에도 재구성에 필요한 metadata가 있어야 한다. 새 큐 또는 revision 불일치는 서버 전체 큐를 다시 받는다. |
| `ensureState()` / HTTP 409 / claim | apply 외에 초기 snapshot 및 충돌 snapshot을 state/queue에 직접 대입한다. claim 직전 updated를 임시로 state에 넣기도 한다. | apply 하나만 줄이면 우회경로에서 전체 metadata를 다시 보유한다. 모든 지속 state 보유 경계를 검토하고, 실패 뒤 서버 재조회 및 새 claim을 보존한다. |
| lease/실패 복구 | 준비 전환과 report는 current·transport·seek·playback ID·output generation을 사용. 재인증/404/임대 만료는 stopOutput, 다음 claim은 서버 원문 재조회 | current 및 준비된 다음곡의 원문은 그대로 유지할 수 있다. idempotent request/command ID, generation fence, watchdog, 실제 위치·음질·변환·재시도를 변경하지 않는다. |
| 시스템 재개 / 오프라인 전환 | `OfflineResumption.describe/available`은 `OfflineStore.resumeSummary/savedPlayback`을 읽는다. 라이브러리 탐색은 `CoreMediaLibrary`/`OfflineMediaLibrary` 별도 조회. startOffline은 stopOutput 뒤 저장 큐를 읽는다. | Core live 작은 큐를 SQLite 저장곡 원문·library browse·resumption에 전달하지 않는다. 오프라인 파일 검증·셔플·중복 순서·history 원문을 보존한다. |

범위는 **Core 네이티브 보유에만 한정**한다. 현재 Core view의 metadata는 `asset.tags` 및 아티스트 값이며, scanner의 기본 normalized tags는 23개다. raw_tags·가사 원문·이미지 바이트가 기본 Core queue에 포함된다는 근거는 찾지 못했다. 따라서 대용량 가사·커버 사본 제거 또는 USS 150MiB 달성을 이 변경의 효과로 주장할 수 없다.

## 직접 연결·저장곡 후보를 보류한 이유

- Direct의 `DirectJournal.queue()`는 전체 JSON과 최신 transport·seek·position·mode를 결합해 서비스/Controller 재시작에 사용한다. MainActivity의 비활성 `direct-status`는 SQLite 전체 큐를 saved로 반환하며, `directApi`는 전체 metadata로 공통 큐를 복원한다. 원문 metadata를 journal에서 줄이면 별점·좋아요·사용자 태그·출처 정보가 빠질 수 있다.
- Direct는 큐 revision이 같아도 `native_limit_kbps`가 바뀌면 `changed=true`로 전체 Media3 큐와 journal 본문을 다시 쓴다. 이후 incoming queue가 null이면 이전 native state 큐가 이 rewrite의 원본이다. native state만 축소하고 그대로 rewrite하면 durable 원문도 줄어든다. 원문 보존 및 별도 읽기 계약 없이 적용하지 않는다.
- Offline의 `snapshot/snapshotJson`은 선택된 rows의 원문 track을 공통 화면에 반환한다. 앞으로 선택할 비현재곡의 전체 정보도 필요하다. rows를 축소하면 현재곡 전환 후 metadata가 빠진다. `OfflineStore`는 곡 원문을 playback_items SQLite에 저장하고 시스템 재개/파일검증/청취 복구에 사용한다. 현재의 단일 thumbnail 및 고정곡 JSON 인코딩 재사용을 유지한다.
- Direct/Offline의 ExoPlayer 전체큐를 작은 창으로 줄이려면 arbitrary select, 반복, shuffle order, MediaSession 큐 탐색, 자동 전환 및 복구의 별도 정책이 필요하다. 현재 확인한 근거로 새 큐 정책을 추가하지 않는다.

## 실제 고정 upstream 소스

Media3 1.10.1 / Apache-2.0 / `5fb306449733dd71595700c1227ad6087578c559`의 [SimpleBasePlayer.java](https://github.com/androidx/media/blob/5fb306449733dd71595700c1227ad6087578c559/libraries/common/src/main/java/androidx/media3/common/SimpleBasePlayer.java) `State.Builder.setPlaylist`(563~595행), `PlaylistTimeline`(1203~1229행) 및 [ExoPlayerImpl.java](https://github.com/androidx/media/blob/5fb306449733dd71595700c1227ad6087578c559/libraries/exoplayer/src/main/java/androidx/media3/exoplayer/ExoPlayerImpl.java) `setMediaItems`(600~608행), `createMediaSources`(2073~2078행), `setMediaSourcesInternal`(2445행 이후)을 실제 읽었다. SimpleBasePlayer는 목록의 UID 검증 후 immutable 참조 목록과 인덱스 배열/map을 만든다. ExoPlayer는 전체 입력의 MediaSource를 먼저 만들고 holder 및 masking timeline을 구성한다. 작은 표시 metadata로 완전한 OS 큐를 유지하는 방법을 검토하며, timeline API나 오디오 큐를 교체하지 않는다.

Auxio / GPL-3.0 / `c05cebc52fe2393bf3a988068e4060fd6dba408f`의 [MediaSessionHolder.kt](https://github.com/OxygenCobalt/Auxio/blob/c05cebc52fe2393bf3a988068e4060fd6dba408f/app/src/main/java/org/oxycblt/auxio/playback/service/MediaSessionHolder.kt)와 [MediaSessionInterface.kt](https://github.com/OxygenCobalt/Auxio/blob/c05cebc52fe2393bf3a988068e4060fd6dba408f/app/src/main/java/org/oxycblt/auxio/playback/service/MediaSessionInterface.kt)를 실제 읽었다. Holder의 updateQueue는 전체 곡 표시 description에 큐 index를 붙이고 current metadata/커버는 별도로 갱신한다. Interface는 큐 index가 있으면 중복 occurrence를 정확히 제거하며, index 정보가 소실됐으면 같은 곡의 첫 항목으로 fallback한다. Music Core는 서버 entry.id를 유지하여 같은 곡의 다른 occurrence를 선택한다. Auxio의 full-size bitmap 정책과 legacy session 구현·fallback을 옮기지 않으며 공개 소스는 제품에 복사하지 않았다. 참고 파일은 HTTPS 응답으로만 읽고 다운로드 사본을 남기지 않았다.

## 재사용 진단과 적용 전 확인 범위

ignored `.local/android-active-retention-audit-91.py`는 사용자 DB/음원/네트워크를 읽지 않고 관련 소스의 SHA-256·행 번호와 발명한 normalized 큐의 UTF-8 JSON 크기를 `.local/android-active-retention-audit-91.json`에 기록한다. 1/100/5,000곡의 occurrence ID·순서와 원문불변을 확인한다. 5,000곡 fixture의 원문 JSON은 4,648,331바이트이며 표시 필드 projection은 1,390,581바이트다. **이 값은 예제 직렬화 크기이며 Kotlin 객체/Media3 heap/Android USS 절감량이 아니다.** fixture는 메모리에서만 만들고 폐기한다.

## 승인 후 실제 적용·집중 검사

`CorePlaybackService`의 private `holdState()` 하나에서 새 native JSONObject shell과 표시용 큐를 만든다. 큐 entry.id/asset_id/track.id 및 title/artist/album/duration을 보유하고 artist 배열도 별도로 복사한다. current·output·transport 등 큐 외 필드는 원문 값을 유지한다. apply의 wire 큐를 변형하지 않으며, 같은 revision 힌트는 이미 보유한 작은 큐를 공유한다. revision 불일치는 기존 서버 재조회 경로를 유지하고, 레거시 version 변경에서도 작은 큐에 있는 표시 metadata로 Media3 목록을 다시 만든다. 전체 큐 응답은 revision이 같아도 표시 metadata를 새로 반영한다.

apply뿐 아니라 초기 ensureState, HTTP409 원문 재조회, lease 없는 command 성공 직후 state 보유에도 같은 함수를 적용했다. 새 shell을 공통 Controller 또는 SQLite journal에 반환하지 않는다. MainActivity/Controller/Direct/Offline/오디오·이미지 정책·의존성은 수정하지 않았다.

HTTP409에서는 기존처럼 authoritative fresh를 먼저 native state에 보유하고, lease가 있으면 fresh 원문을 apply하여 전체 큐 표시를 재구축한다. 이 드문 경로에서는 projection을 두 번 만든다. 선행 보유를 생략하면 기존 stale-version 비교 의미가 바뀌고, 작은 큐를 apply에 넘기면 동일 queue_version의 전체 metadata 갱신을 새 큐로 인식하지 않아 표시 재구축이 빠질 수 있다. 새 force-rebuild 정책을 추가하지 않고 충돌·lease fence·표시 계약을 유지하기 위해 두 단계를 보존했다.

새 `CoreNativeQueueTest` 3개는 실제 Robolectric CorePlaybackService·CorePlayer·Media3 timeline을 사용한다. 서버는 계정·서버 정보를 포함하지 않는 별도 fixture이고 티켓은 superseded ID를 반환하므로 네트워크 음원/휴대폰 출력 검사가 아니다.

- 5,000곡의 전체 OS 큐 표시·현재 index·제목/아티스트/앨범/길이/비현재곡 커버 URI·반복/셔플을 확인한다. 같은 asset ID의 두 occurrence UID가 구분되고 OS 선택이 올바른 entry ID의 Core select 명령으로 전송된다. native queue에는 불필요한 원문 metadata/출처가 남지 않으며 현재 1곡의 전체 metadata와 입력 원문은 보존된다.
- queue null 힌트가 입력 응답 원문을 바꾸지 않고, 새 큐·같은 queue_version의 전체 metadata 갱신·레거시 version/힌트가 올바른 표시를 유지한다. caller가 이전 입력의 title/artist 배열을 수정해도 재사용되는 native 큐 표시가 바뀌지 않는다. 불일치 revision 힌트는 서버 전체 큐를 다시 조회한다.
- lease 없는 bootstrap과 HTTP409 뒤 native state 보유를 확인한다. lost reply의 동일 request/command ID 재시도, 새 큐를 받은 뒤 claim이 거절된 경우에도 작은 state를 보유하며 서버 fixture의 전체 원문을 보존한다.

수정 전 새 검사에서 실제 unused metadata 보유 및 입력 힌트의 원문 변경을 재현했다. bootstrap 검사의 callback assertion을 호출자 snapshot 검사로 옮겨 coroutine의 uncaught assertion에 따른 timeout을 제거한 뒤, bootstrap 보유의 정확한 assertion 실패도 다시 확인했다. 이후 제품 수정 후 **새 집중 3개 전부 통과**했다. Windows 기존 JDK21.0.11·Gradle9.6.1·SDK36·Robolectric API34를 재사용했으며 `-Dorg.gradle.jvmargs=-Xmx2048m -Dfile.encoding=COMPAT` 및 기존 ANDROID_HOME 경로로 실행했다. 처음 offline dependency resolution/SDK 경로 실패는 인프라 실패이며 제품 baseline 실패로 세지 않는다.

ignored `.local/android-native-queue-baseline-91.xml`, `android-native-queue-bootstrap-baseline-91.xml`, `android-native-queue-after-91.xml`을 보존했다. `.local/android-active-retention-source-before-91.json`은 수정 전 소스 fingerprint다. 기존 준비전환·임대만료·중단 후 새 claim·오프라인 전환/재개/SQLite metadata 검사의 통합 실행과 APK 빌드는 부모 작업에서 변경 영향 범위로 수행한다. 새 집중 검사 통과는 공통 화면 실제 재연결, 휴대폰 음질·백그라운드 실행·USS/RSS 측정의 증거로 표현하지 않는다.

부모의 최종 통합 검사에서는 새 3개와 CoreStreamRecovery 13개, 중단 후 새 claim·오프라인 decoder 해제·시스템 재개 각각 1개를 실행해 **총 19개, 실패/오류/skip 0개**를 확인했다. quiet search·Direct 및 전체 Android 검사는 변경 영향이 없어 반복하지 않았다. 결과는 Git에서 제외된 `.local/android-native-queue-final91.json`에 보존한다. 소스 검증과 실제 배포·휴대폰 측정은 계속 구분한다.

## 0.3.91 패키지

Android 0.3.91-dev APK를 빌드하고 versionCode91·동일 개발 서명·빈 기본 Core URL을 manifest와 DEX에서 확인했다. 공통 Controller13파일은 Windows·Linux·Core와 같은 원본을 사용한다. 이 패키지 검증은 위19개 검사와 별개이며, 휴대폰 설치·음질·백그라운드·USS/RSS·CPU 실측은 계속 보류다.
