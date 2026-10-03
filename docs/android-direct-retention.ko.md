# Android 직접 서버 재생 종료 참조 검토

2026-10-04. 기존 [Android 재생 큐 검토](android-player-retention.ko.md) 이후 직접 서버의 `DirectPlaybackService` 종료 경로를 추가로 확인했다. 휴대폰 메모리는 측정하지 않았다.

## 고정 소스와 변경 이유

Media3 1.10.1, Apache-2.0, 커밋 `5fb306449733dd71595700c1227ad6087578c559`의 [ExoPlayerImpl.java](https://github.com/androidx/media/blob/5fb306449733dd71595700c1227ad6087578c559/libraries/exoplayer/src/main/java/androidx/media3/exoplayer/ExoPlayerImpl.java#L1060-L1118)를 실제 읽었다. `release()`는 내부 재생 스레드·listener·잠금 등을 해제하지만 `playbackInfo.timeline`과 `mediaSourceHolderSnapshots`의 전체 항목을 비우지 않는다. 따라서 해제된 player를 서비스가 보유하면 큐 그래프가 남을 수 있다. 직접 서비스 역시 `state`의 전체 JSON을 종료 후 유지했다. 공개 코드는 HTTPS로 읽었으며 다운로드나 제품 소스 편입은 하지 않았다.

직접 서비스는 마지막 이력과 실제 위치를 SQLite에 먼저 저장하고, 현재 JSON·이력 참조를 비운 뒤 `clearMediaItems()`와 `release()`를 실행한다. 세션 참조도 비운다. 서비스의 연결 해제도 같은 큐 비우기 경로를 사용한다. 큐 비우기가 발생시키는 Media3 전환 콜백은 저장을 하지 않도록 하여, 마지막 위치가 빈 현재 항목으로 덮이지 않게 했다. 실제 큐는 DB에 전체 보존되며 새 서비스가 같은 계정의 큐를 복원한다. 기존 오디오 버퍼·gapless·재시도·네트워크 인증·백그라운드 실행 정책은 수정하지 않았다.

## 실제 검사 범위

`DirectPlayerRetentionTest` 1개를 Gradle 9.6.1·JDK 21·Robolectric API 34에서 통과했다. 한글 경로에 기존 `-Dorg.gradle.jvmargs=-Xmx2048m -Dfile.encoding=COMPAT` 옵션을 적용했다.

- 실제 `DirectPlaybackService`·MediaSession·ExoPlayer와 로컬 WAV를 사용했다. `ClockedAudioTrack`으로 PCM 재생 위치가 진행하고 이력의 실제 들은 시간이 증가하는 것을 확인했다.
- 5,000곡 큐의 마지막 곡에서 seek·반복 모드를 변경한 뒤 연결을 해제했다. 기존 코드에서는 저장된 현재 항목이 `entry-4999` 대신 빈 문자열로 바뀌어 새 검사에 실패했다. 수정 후 큐 5,000개·위치 3.75초·반복 one·이력 event ID와 들은 시간이 유지됐다.
- 같은 실행 서비스에서 동일 revision 큐를 다시 연결한 뒤 위치를 4.25초로 옮기고 종료했다. 종료된 서비스 객체를 계속 보유한 상태에서도 자체 `state`·listen·session은 null이며, 실제 ExoPlayer의 공개 큐와 `mediaSourceHolderSnapshots` 모두 항목 0개다.
- 새 서비스를 생성했을 때 5,000곡·인덱스 4999·4.25초·반복 one·같은 이력이 일시 정지 상태로 복원됐다. WAV 원본 바이트도 같다. 따라서 큐 참조 제거를 큐 축소나 복구 데이터 삭제로 구현하지 않았다.

검사 보고서는 `platforms/android/app/build/test-results/testDebugUnitTest/TEST-org.musiccore.android.DirectPlayerRetentionTest.xml`에 있다. 변경과 무관한 기존 통과 검사는 반복하지 않았다. 테스트 파일·DB는 검사 종료 때 지우며 외부 분석 소스나 별도 실행 프로세스를 남기지 않았다. APK 빌드·설치·배포와 휴대폰 RSS/PSS/USS·Binder·DAC·절전 검증은 수행하지 않았다. 위 항목 수를 실제 메모리 절감량으로 환산하지 않는다.
