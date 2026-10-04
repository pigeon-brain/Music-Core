# Android 저장곡 상태의 반복 메타데이터 직렬화

2026-10-04. 재생 중 `CorePlaybackService`의 500ms 상태 갱신에서 변하지 않는 현재 곡 JSON의 반복 순회를 줄였다. 갱신 주기·필드·WebView 응답 계약은 유지했다. 휴대폰 RSS/PSS/USS·CPU 절감률은 측정하지 않았다.

## 실제 경로와 upstream

기존 서비스는 watchdog에서 `offline.tick()` 후 `offline.snapshot().toString()`을 500ms마다 호출했다. `snapshot()`은 동적인 위치·모드·오류뿐 아니라 같은 현재 track JSONObject도 넣으므로, 화면이 열려 있지 않아도 전체 현재 곡 메타데이터의 key/value 순회와 escaping이 매번 반복됐다. 시작·명령 완료 때도 같은 경로를 사용했다.

Android 14 libcore, Apache-2.0, 고정 커밋 `4ce63484144d6e245ad55e7a0027ea075cbd804c`의 실제 [JSONObject](https://android.googlesource.com/platform/libcore/+/4ce63484144d6e245ad55e7a0027ea075cbd804c/json/src/main/java/org/json/JSONObject.java)와 [JSONStringer](https://android.googlesource.com/platform/libcore/+/4ce63484144d6e245ad55e7a0027ea075cbd804c/json/src/main/java/org/json/JSONStringer.java)를 읽었다. `JSONObject.toString()`은 새 JSONStringer로 `writeTo`하고, `JSONStringer.value(JSONObject)`는 중첩 객체의 `writeTo`를 다시 호출한다. 같은 JSONObject 참조를 넣어도 인코딩 결과를 공유하지 않는다. 자체 escaping 구현은 추가하지 않았다.

Android WebView bridge는 별도 PlaybackBridge.kt가 아니라 MainActivity의 `offline` 분기에 있다. IO 작업에서 immutable `offlineState` String을 JSONObject로 파싱한 뒤 store 상태와 결합하고, 응답에서 전체 JSON을 다시 직렬화한다. 이 요청별 파싱·직렬화와 final 상태 String 복사는 그대로 남는다. Controller와 bridge 스키마는 변경하지 않았다.

Media3 1.10.1, Apache-2.0, 커밋 `5fb306449733dd71595700c1227ad6087578c559`의 [SimpleBasePlayer 실제 metadata 이벤트 비교](https://github.com/androidx/media/blob/5fb306449733dd71595700c1227ad6087578c559/libraries/common/src/main/java/androidx/media3/common/SimpleBasePlayer.java#L3517-L3526)도 읽었다. 같은 currentMetadata에는 새 metadata 이벤트를 내지 않고 위치는 PositionSupplier에서 읽는 기존 구조를 유지한다. MediaSession의 Bundle/Binder 비용까지 이번 JSON 최적화로 제거했다고 표현하지 않는다.

## 변경과 보유 상한

`OfflinePlayback.snapshotJson()`은 어댑터 시작 시 고정된 saved queue의 **현재 occurrence 하나**만 표준 JSONObject.toString()으로 인코딩해 보관한다. 다른 track 객체로 이동하면 이전 인코딩을 교체한다. pause·seek·repeat·shuffle·position·error·count 등 동적인 필드는 매 호출 새로 읽고 표준 JSONObject로 인코딩한다. 두 조각은 JSON object 경계에서 결합한다. raw track 문자열은 이 메서드 안에서 표준 JSON 인코더가 만든 값만 사용한다.

cache는 전체 큐나 여러 곡 문자열을 보관하지 않는다. 현재 곡의 인코딩 String 하나가 추가로 남으므로 무조건 메모리 점유가 줄었다고 주장하지 않는다. close 때 track 참조와 문자열을 비운다. `snapshot()`의 기존 JSONObject 계약도 유지한다. 현재 어댑터의 rows는 재생 중 변경되지 않는 saved queue라는 기존 계약을 이용하며, 향후 rows를 직접 수정하는 기능을 추가하면 인코딩의 무효화도 함께 변경해야 한다.

## 실제 회귀 검사

`OfflineSnapshotSerializationTest.cachedTrackKeepsFreshState` 1개를 실제 Core 서비스·ExoPlayer·Robolectric API 34·ClockedAudioTrack 경로에서 실행했다. 현재 track이 최초 게시되기 전에 인코딩 계수 값을 넣고 서비스의 실제 500ms timer를 구동했다.

- 최초 게시와 추가 100회 background 갱신에서 metadata 인코딩 계수 호출이 수정 전 **101회**, 수정 후 **1회**였다. 기준 소스는 이 호출 수 assertion에서 실패했고 수정 후 통과했다.
- 실제 PCM 위치가 진행하는 동안 playing/position 값이 갱신되고 metadata는 다시 인코딩하지 않았다.
- pause·4.25초 seek·repeat all·shuffle·저장 오류를 현재 값으로 게시했다.
- 한글·emoji·따옴표·역슬래시·newline·artist 배열을 파싱하고, 기존 bridge와 같은 parse/응답 직렬화 경로에서 필드를 보존했다.
- 다른 occurrence로 이동한 뒤 원래 곡으로 돌아오면 다시 인코딩했다. close 후 cache 참조·문자열도 비웠고 음원 bytes와 file pin 정리를 확인했다.

최종 실행에서 새 직렬화 검사와 이번 cache 해제가 영향을 주는 `CoreOfflineReleaseTest`를 함께 실행해 **2개 통과**했다. 후자는 5,000곡의 종료 참조 해제·최종 이력 저장·public resumption을 검사한다. Kotlin 소스도 컴파일됐다. Gradle 9.6.1·JDK 21과 기존 한글 경로용 COMPAT 옵션을 사용했다. 이전 39개 검사와 변경하지 않은 store snapshot·gapless 검사를 반복하지 않았다. 버퍼·polling 주기·background lease/history·복구 정책은 변경하지 않았다. 사용자 휴대폰 확인은 계속 보류한다.

## 0.3.90 debug 패키지 확인

부모 작업에서 설정한 versionCode 90·versionName `0.3.90-dev`와 최종 Controller 0.3.90으로 `:app:assembleDebug -PcoreUrl= --no-daemon`을 빌드했다. JDK 21.0.8·Gradle 9.6.1·SDK/Build Tools 36.0.0, JVM `-Xmx2048m -Dfile.encoding=COMPAT`을 사용했다. APK는 `platforms/android/app/build/outputs/apk/debug/app-debug.apk`에 보존했다.

- APK 7,849,296 bytes, SHA-256 `6ece8d0af88df74e66557393d0b859d724f8162862a042195dbb5e5289973046`.
- ZIP 내부 Controller 13개 파일의 이름·bytes·SHA-256이 최종 `controller/dist`와 정확히 같다. AboutSettings의 공통 화면 버전은 0.3.90이며 Unicode-LICENSE.txt 1,995 bytes도 포함했다.
- 생성 BuildConfig의 기본 Core URL은 빈 문자열이다. 실제 APK manifest는 minSdk 26·targetSdk 36·code 90·name 0.3.90-dev이며 apksigner 검증이 통과했다.
- 집중 검사 2개 결과 XML을 확인했다. 설치·휴대폰 실측·에뮬레이터 검사·이전 39개 재실행은 하지 않았다. 검사 소유 fixture/DB는 정리됐고 이번 single-use Gradle daemon도 종료했다.

개별 asset SHA 목록과 도구·검사 결과는 무시되는 로컬 기록 `.local/android-controller-assets-90.sha256`, `.local/android-package-90.json`에 보존했다.
