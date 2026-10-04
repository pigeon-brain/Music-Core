# Android Core 서비스 종료 후 decoder 큐 참조 해제

2026-10-04. `CorePlaybackService`의 저장곡 재생 종료 경로를 보강했다. 서비스 종료 뒤 보유되는 실제 playlist 항목 수를 검사했으며, 휴대폰 RSS/PSS/USS 절감량은 측정하지 않았다.

## 고정 upstream과 기존 경로

Media3 1.10.1, Apache-2.0, 커밋 `5fb306449733dd71595700c1227ad6087578c559`의 [ExoPlayerImpl.release()](https://github.com/androidx/media/blob/5fb306449733dd71595700c1227ad6087578c559/libraries/exoplayer/src/main/java/androidx/media3/exoplayer/ExoPlayerImpl.java#L1060-L1118)를 실제 읽었다. release는 내부 decoder와 listener 등을 해제하고 playback state를 idle로 바꾸지만, `playbackInfo.timeline`과 `mediaSourceHolderSnapshots` 목록은 비우지 않는다.

기존 Core 서비스는 `OfflinePlayback.close()`로 최종 위치·이력 저장을 제출하고 어댑터의 rows/playlist/history와 서비스의 playlist를 비운 뒤 ExoPlayer를 release했다. 그러나 저장곡 모드는 decoder에 전체 큐를 넣으므로, 종료된 서비스나 decoder가 참조되는 동안 그 내부의 5,000개 항목 그래프는 계속 남았다. 이전 Core 종료 검사는 current가 없는 서버 큐를 사용해 decoder가 비어 있었으므로 이 경계를 검사하지 못했다. Direct 서비스의 별도 종료 수정은 그대로 유지한다.

## 변경

최종 offline checkpoint/position 저장을 캡처하고 서비스 상태를 비운 뒤, decoder가 아직 명령을 받을 수 있을 때 `pause()`와 `clearMediaItems()`를 실행한다. 이어 기존 순서대로 controls를 refresh하고 MediaSession·controls·decoder를 release한다. 저장곡 listener는 앞선 adapter close에서 제거되어 있으므로 clearing callback이 마지막 저장 위치를 덮어쓰지 않는다. 저장 작업은 ordered writer에서 기존에 캡처한 값을 사용한다.

서비스가 실행되는 동안의 큐·현재 항목·gapless 준비·background 정책은 변경하지 않았다. 4MiB audio target, load timing, stream recovery, 인증/lease, 원본 음원·커버도 변경하지 않았다. 영속 큐와 이력은 유지하며 새 서비스에서 복원한다.

## 실제 회귀 검사

`CoreOfflineReleaseTest` 1개를 Robolectric API 34와 실제 MediaLibraryService/Media3 ExoPlayer·ClockedAudioTrack 경로에서 실행했다.

- 동일 음원의 5,000개 큐 occurrence 중 index 4999를 재생해 PCM 위치가 진행하고 실제 listened seconds가 양수인 것을 확인했다.
- ordered journal을 latch로 대기시킨 채 4.25초로 seek하고 서비스를 destroy했다. 서비스·decoder 참조를 계속 보유한 상태에서 decoder의 public media item/window 수와 내부 holder snapshots가 **5,000 → 0**이 되는 것을 확인했다. 어댑터 playlist, service offline/session, controls timeline도 비었다.
- 저장 작업이 완료되기 전에는 파일 pin이 유지되고 완료 후 해제된다. 실제 SQLite에 5,000개 큐·index 4999·4.25초·repeat one·shuffle과 동일 history event/listened seconds가 남고 음원 bytes는 불변이다.
- 새 서비스의 public Media3 resumption 경로를 통해 전체 큐와 현재 index/위치/모드/이력을 일시 정지 상태로 복원했다. Core HTTP 요청은 없었다.

수정 전 제품 소스로 새 검사를 실행했을 때 `Released decoder must drop its complete offline playlist expected:<0> but was:<5000>`로 실패했다. 종료 순서 수정 뒤 동일 검사는 통과했고 앱 Kotlin 소스도 컴파일됐다. Gradle 9.6.1·JDK 21과 기존 한글 경로용 `-Dorg.gradle.jvmargs=-Xmx2048m -Dfile.encoding=COMPAT` 옵션을 사용했다. 변경과 무관한 기존 39개 검사는 반복하지 않았다. fixture 파일·DB·pin과 소유 Gradle 프로세스는 검사 종료 시 정리했다.

사용자 휴대폰 검증은 계속 보류되어 있다. JVM 참조 수 검사는 물리 기기의 메모리·MediaSession Binder·DAC·절전·장시간 재생 측정을 대신하지 않는다. 이 작업은 버전 변경·APK 패키징·설치를 수행하지 않았다.
