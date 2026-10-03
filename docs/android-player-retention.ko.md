# Android 재생 큐 저장·종료 후 참조 보유 검토

2026-10-04. Android 네이티브 어댑터의 반복 직렬화와 종료 후 객체 보유를 수정했다. 실제 휴대폰 RSS/PSS/USS를 측정하지 않았으며 아래 검사 수치를 메모리 절감량이나 Windows 재생 메모리 목표 달성으로 해석하지 않는다.

## 실제 고정 소스와 적용 차이

- Media3 1.10.1, Apache-2.0, 커밋 `5fb306449733dd71595700c1227ad6087578c559`의 [ExoPlayerImpl.java](https://github.com/androidx/media/blob/5fb306449733dd71595700c1227ad6087578c559/libraries/exoplayer/src/main/java/androidx/media3/exoplayer/ExoPlayerImpl.java)를 읽었다. 한 곡 전환에서 position discontinuity와 media item transition 콜백을 차례로 큐에 넣는다. 기존 오프라인 어댑터는 두 콜백에서 동일 커버의 IO/디코딩을 취소하고 다시 시작했다. 현재 곡의 진행 중 작업 하나를 공유하도록 바꿨다. 이미 끝난 작업은 재시도할 수 있어 나중에 저장된 커버를 다시 읽는 계약을 유지한다.
- 같은 커밋의 [CacheBitmapLoader.java](https://github.com/androidx/media/blob/5fb306449733dd71595700c1227ad6087578c559/libraries/session/src/main/java/androidx/media3/session/CacheBitmapLoader.java)를 읽었다. 마지막 이미지 요청 하나를 보관하고, 메타데이터에 커버가 없는 경우 이전 요청을 즉시 비우지 않는다. 따라서 어댑터의 artworkData 참조가 0개가 된 것을 앱 전체 native Bitmap 0개로 표현하지 않는다. 기본 Media3 캐시·공유 Bitmap 경로와 세션 종료를 사용한다.
- Finamp, GPL-3.0, 커밋 `970c8168593f8dd7d5293a778973b883988dbcbe`의 [queue_service.dart](https://github.com/jmshrv/finamp/blob/970c8168593f8dd7d5293a778973b883988dbcbe/lib/services/queue_service.dart)를 읽었다. 인덱스 변경·큐 재구성과 위치 저장을 구분하고 주기적으로 Hive 큐를 저장한다. Music Core는 공통 Controller가 큐를 소유하고 Android SQLite에 즉시 기록하므로 저장 지연 정책을 옮기지 않았다. 큐가 바뀔 때만 큰 본문을 저장하고 이동·위치·모드와 큐 외 최신 제어 필드는 작은 별도 레코드로 즉시 저장한다. GPL 소스는 복사하지 않았다.
- OkHttp 4.12.0의 응답 close/전체 배열 경로 검토와 이전 응답 사본 제거는 [기존 Android 할당 검토](android-memory-allocations.ko.md)에 기록했다. 이번 변경은 네트워크 오디오 버퍼나 OkHttp 스트림 정책을 바꾸지 않는다. 참고 소스는 HTTPS로 읽었으며 소스 복사본을 보관하지 않았다.

## 수정한 보유 경로

1. `DirectJournal`의 v1 DB를 v2로 올릴 때 큐·이력·미전송 이벤트를 보존한다. 큐 revision·연결·네이티브 음질 설정이 같으면 기존 큐 본문을 재직렬화하지 않는다. 현재 항목·실제 위치·반복 모드·transport/seek revision과 version/playback_id/report 같은 큐 외 필드는 최신 값을 저장한다. durable 행이 없으면 전체 본문 저장으로 복구한다. 셔플은 공통 큐 revision을 바꾸므로 새 전체 순서를 저장한다. 재시작은 기존 계약대로 일시 정지 상태다.
2. 오프라인 커버 작업은 곡 전환 콜백 두 개에서 같은 진행 중 작업을 사용한다. 어댑터 playlist는 현재 곡의 JPEG 하나만 보유하며 기존 512px·256KiB 제한을 유지한다. ExoPlayer의 오디오 항목에는 JPEG를 넣지 않는다.
3. 오프라인 `close()`는 최종 이력·위치를 먼저 큐에 넣고, listener·커버 작업·rows·playlist·history 참조를 해제한다. 대기 중 저장 작업은 필요한 값을 이미 캡처한다. 파일 pin은 저장 작업 다음의 ordered close에서 해제된다. 종료된 어댑터의 재사용은 pin을 획득하기 전에 거절하고 새 어댑터가 같은 decoder로 복원한다.
4. Core 출력이 종료되면 서버 소유의 큐 JSON 참조도 비운다. 새 claim이나 명령은 서버의 권위 있는 최신 snapshot을 읽는다. 서비스 종료는 빈 playlist를 listener가 연결된 동안 refresh해 PlayerTimeline/SimpleBasePlayer 캐시도 비운 뒤 session·decoder를 해제한다.
5. 최대 네 질의·질의당 5,000개인 오프라인 검색 캐시는 요청이 다시 오지 않아도 기존 30초 기한 뒤 참조를 비운다. 가장 먼저 만료될 시각까지 대기하는 작업 하나를 사용한다. 원래 페이지 요청 시 만료 검사도 유지한다. 이 작업은 장치를 깨우거나 주기적으로 검색하지 않는다.

## 실제 경계 검사

- `DirectJournalTest` 4개: 실제 SQLite에 5,000항목을 저장한 뒤 제어 변경 200회에서 원본 body가 같고 전체 snapshot 직렬화가 1회인 것을 확인했다. DB close/reopen 후 위치·현재 항목·revision·version/playback_id/report 값이 최신이고, 큐 변경과 누락된 durable 행은 전체 저장으로 복구된다. v1 큐·이력·미전송 이벤트의 마이그레이션과 중복 이력 방지도 검사했다.
- `OfflinePlayerRetentionTest` 1개: Robolectric API 34의 실제 ExoPlayer·ClockedAudioTrack·native Bitmap 경로를 사용했다. 5,000곡 큐에서 여러 인덱스를 전환해 paired 콜백이 같은 작업을 사용하는 것, artworkData가 항상 현재 곡 1개이며 JPEG 크기·디코딩 dimensions가 기존 상한 안인 것을 확인했다. 실제 PCM 재생 위치가 진행한다. ordered writer를 latch로 대기시킨 동안 close해 그래프를 먼저 비우고, 저장 완료 후 pin 해제·5,000곡/인덱스 4999 복원·음원 바이트 불변성을 확인했다. 새 어댑터는 같은 decoder로 복원했다.
- `CorePlayerRetentionTest` 2개: 실제 MediaLibraryService/Media3 경로에서 5,000항목 claim → stop → 큐 없는 새 claim의 전체 snapshot 재조회 → destroy를 검사했다. 상태·큐·playlist·PlayerTimeline·SimpleBasePlayer·session 참조 경계를 확인했다. 네 질의의 20,000 결과 위치가 조용한 상태에서도 만료되고 새 질의·만료 후 재사용이 동작한다.
- 직접 영향 받는 기존 계약: Core 스트림 복구 13개, prepared/gapless 재생 10개, Core 브라우저 6개가 통과했다. 이전 실행에서 실제 오프라인 재생 3개도 통과했다. 새·수정 검사 7개를 최종 재실행했고 Core 종료 순서를 보강한 뒤 해당 lifecycle 2개만 다시 검사했다. 총 **39개 서로 다른 관련 검사**를 실행했다.

Gradle 9.6.1·JDK 21, 저장소의 한글 경로용 `-Dorg.gradle.jvmargs=-Xmx2048m -Dfile.encoding=COMPAT` 옵션을 사용했다. 앱 Kotlin 소스가 컴파일됐다. 검사 보고서는 Android build의 `test-results/testDebugUnitTest`에 있으며 실행마다 선택된 검사 보고서가 갱신된다. 기존 검사를 변경과 무관하게 반복하지 않았다.

## 남은 실제 기기 범위

사용자 휴대폰 검증은 보류되어 있다. SDK/adb는 있지만 장치·AVD 목록은 비어 있었고 장치 연결·새 AVD 생성·앱 설치를 하지 않았다. native Bitmap 검사와 실제 ExoPlayer JVM 경로는 휴대폰 RSS/PSS/USS, MediaSession Binder 전달, DAC·절전·장시간 재생의 측정을 대신하지 않는다. 오디오 buffer target·로드 시간·원본/변환 음질·gapless 준비·백그라운드 실행·사용자 음원과 커버 파일을 보존했고 강제 GC/trim은 추가하지 않았다.
